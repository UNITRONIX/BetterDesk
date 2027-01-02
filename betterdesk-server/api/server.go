// Package api implements the BetterDesk HTTP REST API server.
// Provides endpoints for peer management, server health, statistics,
// detailed device status, blocklist management, and bandwidth stats.
package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/billing"
	"github.com/unitronix/betterdesk-server/cdap"
	"github.com/unitronix/betterdesk-server/clientbuild"
	"github.com/unitronix/betterdesk-server/cluster"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/crypto/peervault"
	"github.com/unitronix/betterdesk-server/db"
	eventsModule "github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/hostexec"
	"github.com/unitronix/betterdesk-server/meshcentral"
	"github.com/unitronix/betterdesk-server/metrics"
	"github.com/unitronix/betterdesk-server/panelauth"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/plugins"
	"github.com/unitronix/betterdesk-server/ratelimit"
	"github.com/unitronix/betterdesk-server/relay"
	"github.com/unitronix/betterdesk-server/routereg"
	"github.com/unitronix/betterdesk-server/security"
	"github.com/unitronix/betterdesk-server/timesync"
	"github.com/unitronix/betterdesk-server/webhooks"

	"github.com/coder/websocket"
	"golang.org/x/crypto/bcrypt"
)

// peerIDRegexp validates RustDesk peer ID format: 6-16 alphanumeric chars, hyphens, underscores.
// Mirrors the validation in signal/handler.go — must be kept in sync.
var peerIDRegexp = regexp.MustCompile(`^[A-Za-z0-9_-]{6,16}$`)

// configKeyRegexp validates config key names: 1-64 alphanumeric chars, underscores, hyphens, dots.
// Prevents arbitrary key injection into the server_config table.
var configKeyRegexp = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,64}$`)

// ldapAuthProvider is implemented by *auth.LDAPProvider and test mocks.
type ldapAuthProvider interface {
	IsEnabled() bool
	Authenticate(username, password string) (*auth.LDAPResult, error)
	UpdateConfig(cfg *auth.LDAPConfig)
	TestConnection() error
	Config() auth.LDAPConfig
}

// Server is the HTTP API server.
type Server struct {
	cfg              *config.Config
	db               db.Database
	peers            *peer.Map
	relay            *relay.Server
	blocklist        *security.Blocklist
	bwLimiter        *ratelimit.BandwidthLimiter
	auditLog         *audit.Logger
	eventBus         *eventsModule.Bus
	metrics          *metrics.Collector
	jwtManager       *auth.JWTManager
	loginLimiter     *ratelimit.IPLimiter
	heartbeatLimiter *ratelimit.IPLimiter // BD-2026-001: rate-limit heartbeat/sysinfo
	// SECURITY (audit fix M-07, 2026-04-10): rate-limit public enrollment and
	// branding endpoints to deter device-ID enumeration and config probing.
	enrollmentLimiter *ratelimit.IPLimiter
	brandingLimiter   *ratelimit.IPLimiter
	// SECURITY (audit M6, 2026-11-13): the audit write endpoints are public, so
	// they need their own budget or an unauthenticated caller can flood the
	// audit tables. 60/min per IP is far above what a real client fleet sends.
	auditWriteLimiter *ratelimit.IPLimiter
	// Short-code pairing: redeem is public and guessable, so it gets its own budget
	// separate from enrollment (a paired device must not consume the enrollment budget).
	pairingLimiter             *ratelimit.IPLimiter
	browserAgentLimiter        *ratelimit.IPLimiter
	portalLimiter              *ratelimit.IPLimiter
	updaterLimiter             *ratelimit.IPLimiter
	ticketChatLimiter          *ratelimit.IPLimiter
	vapidMu                    sync.Mutex
	keyPair                    *crypto.KeyPair // Ed25519 keypair for signing
	telemetryPrivate           [32]byte        // X25519 private key for telemetry envelopes
	telemetryPublic            [32]byte        // X25519 public key for telemetry envelopes
	telemetryReady             bool
	secureClientsMu            sync.RWMutex
	secureClientKeys           map[string][32]byte
	cdapGw                     *cdap.Gateway        // CDAP gateway (nil if CDAP disabled)
	meshGw                     *meshcentral.Gateway // MeshCentral compat (nil if disabled)
	ldapProvider               ldapAuthProvider     // LDAP auth provider (nil if not configured)
	oidcProvider               *auth.OIDCProvider   // OIDC/OAuth2 auth provider (nil if not configured)
	clientTFASessions          *tfaSessionStore
	browserSessions            *browserSessionStore
	wsTickets                  *wsTicketStore
	guestGrantRevoked          func(string) // closes live WS bridges for a revoked grant
	clusterLocalID             string       // this process's cluster instance id
	clusterOp                  *cluster.OpIdentity
	dbMigrateMu                sync.Mutex
	dbMigrateJob               *databaseMigrateJob
	runCancel                  context.CancelFunc                      // stops server-owned background loops
	consoleBranding            atomic.Pointer[consoleBrandingSnapshot] // SSR shell branding cache
	panelStore                 db.PanelSyncStore                       // device groups, folders, ACL (PostgreSQL or legacy auth.db)
	panelTicketStore           db.PanelTicketStore
	panelTicketStoreConfigured bool
	panelActivityStore         db.PanelActivityStore
	panelActivityConfigured    bool
	panelAutomationStore       db.PanelAutomationStore
	panelAutomationConfigured  bool
	panelReportsStore          db.PanelReportsStore
	panelReportsConfigured     bool
	panelTrustSecret           []byte                // HMAC key for panel-originated requests (nil = bridge off)
	panelNonces                *panelauth.NonceCache // replay window for verified panel statements
	// Per-instance Quick Support signing keys, generated on first use and stored
	// beside the server key with 0600. Never shared between instances: an agent
	// built here must trust only this server.
	instanceKeys      *instancekeys.Manager
	clientBuild       *clientbuild.Manager // hybrid client-build pipeline (nil = panel routes answer 503)
	addressBookMu     sync.Mutex           // serializes legacy AB read/modify/write operations
	timeSync          *timesync.Service
	billing           *billing.Service
	peerVault         *peervault.Vault // AES-GCM for org peer credentials (#367)
	remoteTargetVault *peervault.Vault // Dedicated AES-GCM vault for RDP/VNC credentials
	// hostMu guards the lazily built privileged host-operation runner and the
	// short updater-ownership cache, both read from panel request goroutines.
	hostMu           sync.Mutex
	hostRunnerCached hostexec.Runner
	updaterOwnerName string
	// webhooks v1: the delivery worker (nil = webhooks disabled) and an
	// optional store override used by tests.
	webhookStore   db.WebhookStore
	webhookWorker  *webhooks.Worker
	pluginRegistry *plugins.Registry
	updaterOwnerAt time.Time
	// updaterMu guards the cached result of the last panel update check and the
	// single-flight updater apply state (strangler stage H2).
	updaterMu           sync.Mutex
	updaterLastCheck    *updaterCheckResult
	updaterApplyRunning bool
	updaterApply        *updaterApplyState
	httpSrv             *http.Server
	wg                  sync.WaitGroup
	version             string
}

// SetPanelStore attaches the panel data source for RustDesk group/folder sync.
func (s *Server) SetPanelStore(p db.PanelSyncStore) {
	s.panelStore = p
}

// SetConsoleAuth attaches legacy auth.db access (SQLite deployments without consolidated DB).
func (s *Server) SetConsoleAuth(c *db.ConsoleAuthDB) {
	s.panelStore = c
}

// SetPanelTicketStore attaches the ticket writer selected for this deployment.
// Passing nil deliberately disables ticket storage rather than silently
// switching to a different database.
func (s *Server) SetPanelTicketStore(store db.PanelTicketStore) {
	s.panelTicketStore = store
	s.panelTicketStoreConfigured = true
}

// PanelTicketStore returns the ticket store selected for this deployment, or
// nil when ticket storage is disabled or unsupported.
func (s *Server) PanelTicketStore() db.PanelTicketStore {
	if s.panelTicketStoreConfigured {
		return s.panelTicketStore
	}
	if store, ok := s.db.(db.PanelTicketStore); ok {
		return store
	}
	return nil
}

// SetPanelActivityStore attaches the activity read store selected for this deployment.
func (s *Server) SetPanelActivityStore(store db.PanelActivityStore) {
	s.panelActivityStore = store
	s.panelActivityConfigured = true
}

// SetPanelAutomationStore attaches the alert-rule/history store selected for this deployment.
func (s *Server) SetPanelAutomationStore(store db.PanelAutomationStore) {
	s.panelAutomationStore = store
	s.panelAutomationConfigured = true
}

// SetPanelReportsStore attaches the saved-report store selected for this deployment.
func (s *Server) SetPanelReportsStore(store db.PanelReportsStore) {
	s.panelReportsStore = store
	s.panelReportsConfigured = true
}

// New creates a new API server.
func New(cfg *config.Config, database db.Database, peerMap *peer.Map, relaySrv *relay.Server, version string) *Server {
	activityStore, _ := database.(db.PanelActivityStore)
	automationStore, _ := database.(db.PanelAutomationStore)
	reportsStore, _ := database.(db.PanelReportsStore)
	srv := &Server{
		cfg:                  cfg,
		db:                   database,
		panelActivityStore:   activityStore,
		panelAutomationStore: automationStore,
		panelReportsStore:    reportsStore,
		peers:                peerMap,
		relay:                relaySrv,
		version:              version,
		loginLimiter:         ratelimit.NewIPLimiter(5, 5*time.Minute, 10*time.Minute),
		heartbeatLimiter:     ratelimit.NewIPLimiter(20, 60*time.Second, 5*time.Minute), // BD-2026-001: 20 req/min per IP
		enrollmentLimiter:    ratelimit.NewIPLimiter(20, 1*time.Minute, 5*time.Minute),  // M-07: 20/min per IP, 5-min block
		brandingLimiter:      ratelimit.NewIPLimiter(60, 1*time.Minute, 5*time.Minute),  // M-07: 60/min per IP
		auditWriteLimiter:    ratelimit.NewIPLimiter(60, 1*time.Minute, 5*time.Minute),  // M6: public audit writes
		// 10/min per IP: a person redeems once; a script brute-forcing 30 bits would
		// need ~10^7 minutes at this rate.
		pairingLimiter:      ratelimit.NewIPLimiter(10, 1*time.Minute, 5*time.Minute),
		browserAgentLimiter: ratelimit.NewIPLimiter(120, 1*time.Minute, 5*time.Minute),
		portalLimiter:       ratelimit.NewIPLimiter(120, 1*time.Minute, 5*time.Minute),
		// Each updater check costs up to two unauthenticated GitHub API calls
		// per operator action; keep the unforced budget modest (H1 fix batch).
		updaterLimiter:    ratelimit.NewIPLimiter(10, 1*time.Minute, 5*time.Minute),
		ticketChatLimiter: ratelimit.NewIPLimiter(30, ticketChatWindow, 5*time.Minute),
		clientTFASessions: newTFASessionStore(),
		browserSessions:   newBrowserSessionStore(panelSessionStore(database)),
		wsTickets:         newWSTicketStore(),
		secureClientKeys:  make(map[string][32]byte),
		panelNonces:       panelauth.NewNonceCache(),
	}
	if handoffs, ok := database.(db.ClusterStore); ok {
		srv.clientTFASessions.handoffs = handoffs
	}
	// Stage H2: an apply job that died mid-swap (the restart it requested
	// killed this process) leaves its journal for the next boot to finalize.
	srv.finalizeUpdaterJournal()
	return srv
}

// rateLimitPublic wraps a public (no-auth) handler with the supplied IP limiter.
// Returns HTTP 429 with a JSON body when the per-IP budget is exhausted.
// Used by audit fix M-07 (enrollment, branding endpoints).
func (s *Server) rateLimitPublic(lim *ratelimit.IPLimiter, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if lim != nil {
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			if ip == "" {
				ip = r.RemoteAddr
			}
			if !lim.Allow(ip) {
				writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
				return
			}
		}
		h(w, r)
	}
}

// metricsGuard enforces the audit fix H-03 access policy for /metrics:
//   - cfg.MetricsPublic=true       => unrestricted (legacy/dev)
//   - cfg.MetricsAllowlist non-empty => caller IP must match one entry
//   - otherwise                      => caller must present a valid bearer/api-key
func (s *Server) metricsGuard(h http.HandlerFunc) http.HandlerFunc {
	allowlist := s.cfg.GetMetricsAllowlist()
	public := s.cfg.MetricsPublic
	return func(w http.ResponseWriter, r *http.Request) {
		if public {
			h(w, r)
			return
		}
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		if ip == "" {
			ip = r.RemoteAddr
		}
		if len(allowlist) > 0 && ipInAllowlist(ip, allowlist) {
			h(w, r)
			return
		}
		// Fall back to standard auth middleware (JWT / API key).
		s.authMiddleware(h).ServeHTTP(w, r)
	}
}

// countRequests increments the served-request counter exposed as
// betterdesk_api_requests_total. It exists so /metrics can report allocation
// cost per request, which is how scripts/perf compares two builds.
func (s *Server) countRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.metrics != nil {
			s.metrics.RequestsServed.Add(1)
		}
		next.ServeHTTP(w, r)
	})
}

// ipInAllowlist reports whether ip matches any literal IP or CIDR in list.
func ipInAllowlist(ip string, list []string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, entry := range list {
		if entry == ip {
			return true
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil && cidr.Contains(parsed) {
			return true
		}
	}
	return false
}

// SetBlocklist sets the blocklist instance for the API server.
func (s *Server) SetBlocklist(bl *security.Blocklist) {
	s.blocklist = bl
}

// SetBandwidthLimiter sets the bandwidth limiter for stats reporting.
func (s *Server) SetBandwidthLimiter(bw *ratelimit.BandwidthLimiter) {
	s.bwLimiter = bw
}

// SetAuditLogger sets the audit logger for recording admin actions.
func (s *Server) SetAuditLogger(al *audit.Logger) {
	s.auditLog = al
}

// SetWebhooks attaches the delivery worker (panel endpoints + test pings).
func (s *Server) SetWebhooks(w *webhooks.Worker) {
	s.webhookWorker = w
}

// SetPluginRegistry attaches the plugin inventory served by GET /api/panel/plugins.
func (s *Server) SetPluginRegistry(r *plugins.Registry) {
	s.pluginRegistry = r
}

// SetEventBus sets the event bus for real-time WebSocket push.
func (s *Server) SetEventBus(eb *eventsModule.Bus) {
	s.eventBus = eb
}

// EventBus returns the shared event bus, or nil when real-time push is not
// configured.
func (s *Server) EventBus() *eventsModule.Bus {
	return s.eventBus
}

// SetMetrics sets the Prometheus metrics collector.
func (s *Server) SetMetrics(m *metrics.Collector) {
	s.metrics = m
}

// SetLoginLimiter replaces the console sign-in rate limiter. The default budget
// is deliberately small (5 per 5 minutes); the benchmark harness and load tests
// set a wider one so they measure the login path itself instead of the limiter.
func (s *Server) SetLoginLimiter(l *ratelimit.IPLimiter) {
	if l != nil {
		s.loginLimiter = l
	}
}

// panelSessionStore returns the browser-session store for a database, or nil
// when the engine does not implement it (older test doubles).
func panelSessionStore(database db.Database) db.PanelSessionStore {
	store, ok := database.(db.PanelSessionStore)
	if !ok {
		return nil
	}
	return store
}

// SetJWTManager sets the JWT manager for auth.
func (s *Server) SetJWTManager(jm *auth.JWTManager) {
	s.jwtManager = jm
}

// InitPeerCredentialVault configures AES-GCM sealing for org peer passwords (#367).
// Prefer dedicated ORG_PEER_VAULT_KEY; callers typically fall back to the JWT secret.
func (s *Server) InitPeerCredentialVault(secret string) error {
	v, err := peervault.New(secret)
	if err != nil {
		return err
	}
	s.peerVault = v
	return nil
}

// InitRemoteTargetCredentialVault configures the dedicated RDP/VNC credential
// vault. Unlike the legacy peer vault, this never falls back to JWT secrets.
func (s *Server) InitRemoteTargetCredentialVault(secret string) error {
	v, err := peervault.New(secret)
	if err != nil {
		return err
	}
	s.remoteTargetVault = v
	return nil
}

// SetKeyPair sets the Ed25519 keypair for the server (used for signing IdPk).
func (s *Server) SetKeyPair(kp *crypto.KeyPair) {
	s.keyPair = kp
	s.initializeTelemetryKeys()
}

// SetInstanceKeyManager installs the per-instance Quick Support signing keys.
// The manager generates and persists its own pairs on first use; nothing here is
// shared with another instance.
func (s *Server) SetInstanceKeyManager(m *instancekeys.Manager) {
	s.instanceKeys = m
}

// SetClientBuildManager attaches the hybrid client-build pipeline (Next 4.0
// package 5). Without it the panel client-build routes answer 503 and the
// client-facing /api/software surface keeps its empty-object behaviour.
func (s *Server) SetClientBuildManager(m *clientbuild.Manager) {
	s.clientBuild = m
}

// SetCDAPGateway sets the CDAP gateway for serving CDAP REST endpoints.
func (s *Server) SetCDAPGateway(gw *cdap.Gateway) {
	s.cdapGw = gw
}

// SetMeshGateway sets the MeshCentral compatibility gateway.
func (s *Server) SetMeshGateway(gw *meshcentral.Gateway) {
	s.meshGw = gw
}

// InitLDAP initializes the LDAP provider from the database configuration.
// Should be called after the database is ready, before Start().
func (s *Server) InitLDAP() {
	cfg := s.loadLDAPConfigFromDB()
	s.ldapProvider = auth.NewLDAPProvider(cfg)
	if cfg.Enabled {
		log.Printf("[LDAP] Provider initialized (host=%s, port=%d, tls=%v)", cfg.Host, cfg.Port, cfg.UseTLS)
	}
}

// InitOIDC initializes the OIDC provider from the database configuration.
// Should be called after the database is ready, before Start().
func (s *Server) InitOIDC() {
	cfg := s.loadOIDCConfigFromDB()
	s.oidcProvider = auth.NewOIDCProvider(cfg)
	if handoffs, ok := s.db.(db.ClusterStore); ok {
		s.oidcProvider.SetHandoffStore(handoffs)
	}
	if cfg.Enabled {
		log.Printf("[OIDC] Provider initialized (issuer=%s, client_id=%s)", cfg.IssuerURL, cfg.ClientID)
	}
}

// registerAPIRoutes mounts the HTTP surface of the API listener. It is a function
// rather than five hundred lines of Start so the route manifest, the middleware chain
// and the listener setup can each be read on their own.
//
// Every mount goes through the registry, so the manifest and the ServeMux are built by
// the same call: Start chains middleware on the mux it handed to routereg.New, and this
// file no longer touches it directly.
func (s *Server) registerAPIRoutes(rs *routereg.Set) {
	rs.UseClassGuard(routereg.ClassPanel, s.requirePanelRoute)
	rs.UseClassGuard(routereg.ClassAdmin, s.requirePanelRoute)
	// Health and public key are needed for client bootstrap. The health response
	// is deliberately minimal (status + version); the full operational payload
	// lives on /api/health/detail behind the same policy as Prometheus metrics
	// (audit H1, 2026-11-13).
	rs.Add(routereg.ClassPublic, routereg.AudAnonymous, "GET /api/health", "none", s.handleHealth)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/health/detail", "metrics-guard", s.metricsGuard(s.handleHealthDetail))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/server/stats", "metrics-guard", s.metricsGuard(s.handleServerStats))
	rs.Add(routereg.ClassPublic, routereg.AudAnonymous, "GET /api/server/pubkey", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handlePubKey))
	// Quick Support: publishes this instance's signing keys, attested by the
	// rendezvous key. Public because an agent has no credentials before it is
	// configured, and the statement carries its own signature.
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskAgent, "GET /api/quick-support/instance-keys", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handleQuickSupportInstanceKey))
	// The console signs through the server so the private key never leaves the
	// instance. Admin-only: signing a profile is equivalent to issuing an agent.
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/quick-support/sign", "panel-admin", s.requirePanelAdmin(s.handleQuickSupportSign))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/system/database-status", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleDatabaseStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/system/control-plane/status", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleControlPlaneStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/backup/create", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleBackupCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/system/backup/list", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleBackupList))
	// Database migration remains owned by the Node panel orchestrator for now.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/database/migrate-postgres", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleDatabaseMigratePostgres))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/system/database/migrate-postgres/{job_id}", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleDatabaseMigratePostgresStatus))
	// Host updater panel surface (strangler stage H1): a real branch-HEAD check
	// against the tracked GitHub repo, plus gated and audited install/rollback
	// endpoints that report the pending hostd stage instead of faking progress.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/updater/check", "perm:server.config + limit:updaterLimiter", s.rateLimitPublic(s.updaterLimiter, s.requirePermission(auth.PermServerConfig, s.handleUpdaterCheck)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/system/updater/status", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleUpdaterStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/updater/install", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleUpdaterInstall))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/updater/rollback", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleUpdaterRollback))
	// Host operations (strangler stage P1/H0): the panel drives the fixed
	// root-owned update broker behind HOST_UPDATE_MODE. Default mode "off"
	// leaves these routes answering 503 host_mode_off; the Node console and the
	// client-facing surface are untouched either way.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/system/host/status", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleHostStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/service/restart", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleServiceRestart))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/service/stop", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleServiceStop))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/daemon/reload", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleDaemonReload))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/server-binary/check", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleServerBinaryCheck))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/system/server-binary/deploy", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleServerBinaryDeploy))

	// Peers (permission-based access control)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleListPeers))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleGetPeer))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/peers/{id}", "perm:device.delete", s.requirePermission(auth.PermDeviceDelete, s.handleDeletePeer))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/peers/{id}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleUpdatePeerFields))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/ban", "perm:device.ban", s.requirePermission(auth.PermDeviceBan, s.handleBanPeer))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/unban", "perm:device.ban", s.requirePermission(auth.PermDeviceBan, s.handleUnbanPeer))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/restore", "perm:device.delete", s.requirePermission(auth.PermDeviceDelete, s.handleRestorePeer))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/change-id", "perm:device.change_id", s.requirePermission(auth.PermDeviceChangeID, s.handleChangePeerID))

	// Detailed device status (enhanced in Phase 4).
	//
	// SECURITY (audit M8, 2026-11-13): these handlers used to run with
	// authentication but no permission wrapper, so any valid credential —
	// including a RustDesk client session token — could map the fleet (online
	// peers, status, metrics, linked devices) without `device.view`.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/status/summary", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleStatusSummary))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/online", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleOnlinePeers))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/status", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePeerStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/metrics", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePeerMetrics))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/availability", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePeerAvailability))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/connection-sessions", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePeerConnectionSessions))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/telemetry", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleGetPeerTelemetry))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/telemetry/refresh", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleRefreshPeerHardware))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/telemetry/command", "role:operator", s.requireRole(auth.RoleOperator, s.handleQueuePeerTelemetryCommand))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/linked", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleLinkedPeers))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/wol", "role:operator", s.requireRole(auth.RoleOperator, s.handleWakeOnLan))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/access-policy", "role:operator", s.requireRole(auth.RoleOperator, s.handleGetAccessPolicy))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "PUT /api/peers/{id}/access-policy", "role:admin", s.requireRole(auth.RoleAdmin, s.handleSaveAccessPolicy))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "DELETE /api/peers/{id}/access-policy", "role:admin", s.requireRole(auth.RoleAdmin, s.handleDeleteAccessPolicy))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/connection-mode", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleGetConnectionMode))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/connection-mode", "perm:device.connection_mode", s.requirePermission(auth.PermDeviceConnectionMode, s.handleSetConnectionMode))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/session-grant", "role:operator", s.requireRole(auth.RoleOperator, s.handleIssueSupportSessionGrant))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/policy", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleGetPeerPolicy))

	// Cross-platform compatibility screen (P11): distribution and protocol
	// aggregates over the caller's visible peers, plus the per-device capability
	// report (the same payload as GET /api/peers/{id}).
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/cross-platform/distribution", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleCrossPlatformDistribution))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/cross-platform/protocols", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleCrossPlatformProtocols))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/cross-platform/capabilities/{deviceId}", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleCrossPlatformCapabilities))

	// Inventory screen (P12): list/detail over the shared inventory tables and
	// the collect-now write action (queues the collect.hardware device command).
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/inventory", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelInventoryList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/inventory/{deviceId}", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelInventoryDetail))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/inventory/{deviceId}/collect", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelInventoryCollect))

	// Public downloads portal installer listing (P11). The page has no panel
	// session; the release cache is public metadata.
	rs.Add(routereg.ClassPublic, routereg.AudAnonymous, "GET /api/portal/installers", "limit:portalLimiter", s.rateLimitPublic(s.portalLimiter, s.handlePortalInstallers))

	// Manually configured RDP/VNC targets.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/remote-targets", "perm:remote_target.view", s.requirePermission(auth.PermRemoteTargetView, s.handleListRemoteTargets))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/remote-targets", "perm:remote_target.edit", s.requirePermission(auth.PermRemoteTargetEdit, s.handleCreateRemoteTarget))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/remote-targets/test", "perm:remote_target.test", s.requirePermission(auth.PermRemoteTargetTest, s.handleTestRemoteTarget))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/remote-targets/{id}/credentials", "perm:remote_target.view", s.requirePermission(auth.PermRemoteTargetView, s.handleGetRemoteTargetCredentialStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/remote-targets/{id}/credentials", "perm:remote_target.edit", s.requirePermission(auth.PermRemoteTargetEdit, s.handleSetRemoteTargetCredentials))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/remote-targets/{id}/credentials", "perm:remote_target.edit", s.requirePermission(auth.PermRemoteTargetEdit, s.handleClearRemoteTargetCredentials))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/remote-targets/{id}/certificate/accept", "perm:remote_target.connect", s.requirePermission(auth.PermRemoteTargetConnect, s.handleAcceptRemoteTargetCertificate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/remote-targets/{id}/tunnel", "perm:remote_target.connect", s.requirePermission(auth.PermRemoteTargetConnect, s.handleRemoteTargetTunnel))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/remote-targets/{id}", "perm:remote_target.view", s.requirePermission(auth.PermRemoteTargetView, s.handleGetRemoteTarget))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/remote-targets/{id}", "perm:remote_target.edit", s.requirePermission(auth.PermRemoteTargetEdit, s.handleUpdateRemoteTarget))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/remote-targets/{id}", "perm:remote_target.delete", s.requirePermission(auth.PermRemoteTargetDelete, s.handleDeleteRemoteTarget))

	// Blocklist management
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/blocklist", "perm:blocklist.edit", s.requirePermission(auth.PermBlocklistEdit, s.handleListBlocklist))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/blocklist", "perm:blocklist.edit", s.requirePermission(auth.PermBlocklistEdit, s.handleAddBlocklist))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/blocklist/{entry}", "perm:blocklist.edit", s.requirePermission(auth.PermBlocklistEdit, s.handleRemoveBlocklist))

	// Tags
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/peers/{id}/tags", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleSetPeerTags))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/tags/{tag}/peers", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePeersByTag))
	// Chat (requires chat.access permission)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/chat/history/", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatHistory))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/chat/messages", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatSendMessage))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/chat/read", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatMarkRead))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/chat/unread/", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatUnread))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/chat/contacts/", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatContacts))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/chat/groups", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatCreateGroup))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/chat/groups/", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatListGroups))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/chat/groups/", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatUpdateGroup))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/chat/groups/", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleChatDeleteGroup))

	// Organizations — org membership enforced on org-specific routes
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/org", "perm:org.create", s.requirePermission(auth.PermOrgCreate, s.handleCreateOrg))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org", "none", s.handleListOrgs) // data-scoped in handler
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}", "org:membership", s.requireOrgMembership("id", s.handleGetOrg))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/org/{id}", "perm:org.edit + org:membership", s.requirePermission(auth.PermOrgEdit, s.requireOrgMembership("id", s.handleUpdateOrg)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/org/{id}", "perm:org.delete + org:membership", s.requirePermission(auth.PermOrgDelete, s.requireOrgMembership("id", s.handleDeleteOrg)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/users", "org:membership", s.requireOrgMembership("id", s.handleListOrgUsers))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/org/{id}/users", "perm:org.manage_users + org:membership", s.requirePermission(auth.PermOrgManageUsers, s.requireOrgMembership("id", s.handleCreateOrgUser)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/org/{id}/users/{uid}", "perm:org.manage_users + org:membership", s.requirePermission(auth.PermOrgManageUsers, s.requireOrgMembership("id", s.handleUpdateOrgUser)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/org/{id}/users/{uid}", "perm:org.manage_users + org:membership", s.requirePermission(auth.PermOrgManageUsers, s.requireOrgMembership("id", s.handleDeleteOrgUser)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/org/{id}/invite", "perm:org.manage_users + org:membership", s.requirePermission(auth.PermOrgManageUsers, s.requireOrgMembership("id", s.handleCreateOrgInvitation)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/invitations", "org:membership", s.requireOrgMembership("id", s.handleListOrgInvitations))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/org/{id}/devices", "perm:org.manage_devices + org:membership", s.requirePermission(auth.PermOrgManageDevices, s.requireOrgMembership("id", s.handleAssignOrgDevice)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/devices", "org:membership", s.requireOrgMembership("id", s.handleListOrgDevices))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/org/{id}/devices/{did}", "perm:org.manage_devices + org:membership", s.requirePermission(auth.PermOrgManageDevices, s.requireOrgMembership("id", s.handleUnassignOrgDevice)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/settings", "org:membership", s.requireOrgMembership("id", s.handleListOrgSettings))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/org/{id}/settings", "perm:org.edit + org:membership", s.requirePermission(auth.PermOrgEdit, s.requireOrgMembership("id", s.handleSetOrgSetting)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/address-book", "org:membership", s.requireOrgMembership("id", s.handleGetOrgAddressBook))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/org/{id}/address-book", "perm:org.edit + org:membership", s.requirePermission(auth.PermOrgEdit, s.requireOrgMembership("id", s.handleSetOrgAddressBook)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/peer-credentials", "org:membership", s.requireOrgMembership("id", s.handleListOrgPeerCredentials))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/org/{id}/peer-credentials/{peerId}", "perm:org.edit + org:membership", s.requirePermission(auth.PermOrgEdit, s.requireOrgMembership("id", s.handleSetOrgPeerCredential)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/org/{id}/peer-credentials/{peerId}", "perm:org.edit + org:membership", s.requirePermission(auth.PermOrgEdit, s.requireOrgMembership("id", s.handleClearOrgPeerCredential)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/peers/{id}/connect-password", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleGetPeerConnectPassword))
	// Browser client alias (#367): the Web Remote viewer fetches the devices
	// path for org-vault auto-fill, exactly like the Node console route.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/devices/{id}/connect-password", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleGetDeviceConnectPassword))
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/org/login", "none", s.handleOrgLogin) // public — no auth required

	// User-Org Linking (Issue #106)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/available-users", "perm:org.manage_users + org:membership", s.requirePermission(auth.PermOrgManageUsers, s.requireOrgMembership("id", s.handleListAvailableUsers)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/org/{id}/members", "perm:org.manage_users + org:membership", s.requirePermission(auth.PermOrgManageUsers, s.requireOrgMembership("id", s.handleLinkUserToOrg)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/org/{id}/members/{userId}", "perm:org.manage_users + org:membership", s.requirePermission(auth.PermOrgManageUsers, s.requireOrgMembership("id", s.handleUnlinkUserFromOrg)))

	// Organization Policies (stored as org_settings with policy_ prefix)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/policy", "org:membership", s.requireOrgMembership("id", s.handleGetOrgPolicy))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/org/{id}/policy/{category}", "perm:org.edit + org:membership", s.requirePermission(auth.PermOrgEdit, s.requireOrgMembership("id", s.handleSetOrgPolicy)))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/policy/effective/{deviceId}", "org:membership", s.requireOrgMembership("id", s.handleGetEffectivePolicy))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/org/{id}/policy/audit", "org:membership", s.requireOrgMembership("id", s.handleGetPolicyAudit))

	// Audit (audit.view permission required)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/audit/events", "perm:audit.view", s.requirePermission(auth.PermAuditView, s.handleAuditEvents))
	s.registerPanelSecurityAuditRoutes(rs)

	// WebSocket real-time events (audit.view permission required — events stream
	// includes peer/auth/system telemetry intended for audit-capable roles only)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/ws/events", "perm:audit.view", s.requirePermission(auth.PermAuditView, s.handleWSEvents))

	// Config (server.config permission)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/config/{key}", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleGetConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/config/{key}", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleSetConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/connection/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleGetConnectionConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/connection/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleSetConnectionConfig))
	s.registerSettingsRegistryRoutes(rs)

	// Auth (public — no auth required, handled by middleware exclusion)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/auth/login", "none", s.handleLogin)
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/panel/session", "none", s.handlePanelBrowserSessionLogin)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/session/logout", "none", s.handlePanelBrowserSessionLogout)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/session", "none", s.handlePanelBrowserSessionMe)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/auth/login/2fa", "none", s.handleLogin2FA)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/auth/me", "none", s.handleAuthMe)

	// RustDesk Client API (same consolidated HTTP port as REST — default :21121).
	// Clients with an explicit API Server URL use that; otherwise some builds
	// fall back to signal_port - 2 (21114).
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/login", "none", s.handleClientLogin)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/login-options", "none", s.handleClientLoginOptions)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/oidc/auth", "none", s.handleClientOIDCAuth)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/oidc/auth-query", "none", s.handleClientOIDCAuthQuery)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/oidc/callback", "none", s.handleOIDCCallback) // alias; same IdP Redirect URL family
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/logout", "none", s.handleClientLogout)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/currentUser", "none", s.handleClientCurrentUser)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/currentUser", "none", s.handleClientCurrentUser)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/ab", "none", s.handleClientAddressBook)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/ab", "none", s.handleClientAddressBook)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/ab/personal", "none", s.handleClientAddressBookPersonal)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/ab/personal", "none", s.handleClientAddressBookPersonal)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/ab/tags", "none", s.handleClientAddressBookTags)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/ab/settings", "none", s.handleAbSettings)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/ab/shared/profiles", "none", s.handleAbSharedProfiles)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/ab/peers", "none", s.handleAbPeers)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/ab/tags/{guid}", "none", s.handleAbTagsByGuid)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "PUT /api/ab/peer/update/{guid}", "none", s.handleRejectAbPeerUpdate)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/account/peer-passwords", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleListUserPeerPasswords))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/account/peer-passwords/{peerId}", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleGetUserPeerPassword))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/account/peer-passwords/{peerId}", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handlePutUserPeerPassword))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/account/peer-passwords/{peerId}", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleDeleteUserPeerPassword))

	// RustDesk PRO group endpoint stubs — Flutter clients query these and expect
	// the {total,data,msg} envelope; without them the device list never finishes
	// loading.  We expose empty-but-valid responses so the UI gracefully falls
	// back to address-book mode.  Idea credit: progloto (PR #81).
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/group", "none", s.handleClientGroupList)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/group/get", "none", s.handleClientGroupList)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/group/get", "none", s.handleClientGroupList)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/device-group", "none", s.handleClientGroupList)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/device-group/accessible", "none", s.handleClientGroupList)
	rs.Add(routereg.ClassAdmin, routereg.AudRustdeskClient, "POST /api/device-group", "panel-admin", s.requirePanelAdmin(s.handleDeviceGroupsPost))
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/peers/list", "none", s.handleClientGroupPeers)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "POST /api/peers/list", "none", s.handleClientGroupPeers)

	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/heartbeat", "none", s.handleClientHeartbeat)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/sysinfo", "none", s.handleClientSysinfo)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/sysinfo_ver", "none", s.handleClientSysinfoVer)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/telemetry/key", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handleTelemetryKey))

	// RustDesk client compat (Phase A — handlers in client_*.go, mirrored from Node :21121).
	// Public key distribution stays anonymous (clients need it before login) but is rate-limited.
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/server-key", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handleServerKey))
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/server-key/fingerprint", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handleServerKeyFingerprint))
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/software", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handleClientSoftware))
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/software/client-download-link", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handleClientSoftwareDownloadLink))
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/user/group", "none", s.handleClientUserGroup)
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/user-groups", "none", s.handleUserGroupsGet)
	rs.Add(routereg.ClassAdmin, routereg.AudRustdeskClient, "POST /api/user-groups", "panel-admin", s.requirePanelAdmin(s.handleUserGroupsPost))
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/strategies", "none", s.handleStrategiesGet)
	rs.Add(routereg.ClassAdmin, routereg.AudRustdeskClient, "POST /api/strategies", "panel-admin", s.requirePanelAdmin(s.handleStrategiesPost))
	rs.Add(routereg.ClassAdmin, routereg.AudRustdeskClient, "POST /api/strategies/assign", "panel-admin", s.requirePanelAdmin(s.handleStrategiesAssign))
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/strategies/{guid}", "none", s.handleStrategiesGetByGUID)
	rs.Add(routereg.ClassAdmin, routereg.AudRustdeskClient, "PUT /api/strategies/{guid}/status", "panel-admin", s.requirePanelAdmin(s.handleStrategiesStatus))
	rs.Add(routereg.ClassAdmin, routereg.AudRustdeskClient, "DELETE /api/strategies/{guid}", "panel-admin", s.requirePanelAdmin(s.handleStrategiesDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/devices", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleProDevicesList))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/devices/{guid}/assign", "panel-admin", s.requirePanelAdmin(s.handleProDeviceAssign))
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/audit/conn", "limit:auditWriteLimiter", s.rateLimitPublic(s.auditWriteLimiter, s.handleAuditConnPost))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/audit/conn", "perm:audit.view", s.requirePermission(auth.PermAuditView, s.handleAuditConnGet))
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/audit/file", "limit:auditWriteLimiter", s.rateLimitPublic(s.auditWriteLimiter, s.handleAuditFilePost))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/audit/file", "perm:audit.view", s.requirePermission(auth.PermAuditView, s.handleAuditFileGet))
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/audit/alarm", "limit:auditWriteLimiter", s.rateLimitPublic(s.auditWriteLimiter, s.handleAuditAlarmPost))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/audit/alarm", "perm:audit.view", s.requirePermission(auth.PermAuditView, s.handleAuditAlarmGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/audit", "perm:audit.view", s.requirePermission(auth.PermAuditView, s.handleClientAuditSummary))
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/peer-key/{id}", "none", s.handlePeerKey)

	// User management (permission-based)
	// Issue #138: RustDesk client calls GET /api/users?accessible&pageSize=100
	// with operator tokens. The _getUsers() result gates the entire group pull —
	// if it fails (403), _getPeers() is never called and the Available Devices
	// tab stays empty. Use a wrapper that detects client requests and returns
	// only the current user before the permission check.
	rs.Add(routereg.ClassClient, routereg.AudRustdeskClient, "GET /api/users", "none", s.handleUsersWithClientFallback)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/users", "perm:user.create", s.requirePermission(auth.PermUserCreate, s.handleCreateUser))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/users/{id}", "perm:user.edit", s.requirePermission(auth.PermUserEdit, s.handleUpdateUser))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/users/{id}", "perm:user.delete", s.requirePermission(auth.PermUserDelete, s.handleDeleteUser))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/users/{id}/organizations", "perm:user.view", s.requirePermission(auth.PermUserView, s.handleListUserOrganizations))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/users/{id}/organizations", "perm:org.manage_users", s.requirePermission(auth.PermOrgManageUsers, s.handleAssignUserToOrg))
	// Admin password reset. The Node console exposed the same route; the panel
	// uses it instead of a full PUT so the audit trail names the operation.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/users/{id}/reset-password", "perm:user.edit", s.requirePermission(auth.PermUserEdit, s.handleResetUserPassword))

	// Roles and permissions (RBAC Phase 52)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/roles", "perm:user.view", s.requirePermission(auth.PermUserView, s.handleListRoles))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/roles/{role}/permissions", "perm:user.view", s.requirePermission(auth.PermUserView, s.handleGetRolePermissions))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/role-permissions", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleListRolePermissionOverrides))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/role-permissions", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleSetRolePermission))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/role-permissions/{role}/{permission}", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleDeleteRolePermission))

	// TOTP management (admin only)
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/users/{id}/totp/setup", "role:admin", s.requireRole(auth.RoleAdmin, s.handleSetupTOTP))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/users/{id}/totp/confirm", "role:admin", s.requireRole(auth.RoleAdmin, s.handleConfirmTOTP))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "DELETE /api/users/{id}/totp", "role:admin", s.requireRole(auth.RoleAdmin, s.handleDisableTOTP))

	// API key management (server.keys permission)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/keys", "perm:server.keys", s.requirePermission(auth.PermServerKeys, s.handleListAPIKeys))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/keys", "perm:server.keys", s.requirePermission(auth.PermServerKeys, s.handleCreateAPIKey))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/keys/{id}", "perm:server.keys", s.requirePermission(auth.PermServerKeys, s.handleDeleteAPIKey))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/keys/{id}/bind", "perm:server.keys", s.requirePermission(auth.PermServerKeys, s.handleBindAPIKeyPeer))

	// Device token management (Dual Key System - admin only)
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "GET /api/tokens", "role:admin", s.requireRole(auth.RoleAdmin, s.handleListDeviceTokens))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/tokens", "role:admin", s.requireRole(auth.RoleAdmin, s.handleCreateDeviceToken))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "GET /api/tokens/{id}", "role:admin", s.requireRole(auth.RoleAdmin, s.handleGetDeviceToken))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "PUT /api/tokens/{id}", "role:admin", s.requireRole(auth.RoleAdmin, s.handleUpdateDeviceToken))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "DELETE /api/tokens/{id}", "role:admin", s.requireRole(auth.RoleAdmin, s.handleRevokeDeviceToken))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/tokens/generate-bulk", "role:admin", s.requireRole(auth.RoleAdmin, s.handleBulkGenerateTokens))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/tokens/{id}/bind", "role:admin", s.requireRole(auth.RoleAdmin, s.handleBindTokenToPeer))

	// Enrollment mode management (Dual Key System - admin only)
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "GET /api/enrollment/mode", "role:admin", s.requireRole(auth.RoleAdmin, s.handleGetEnrollmentMode))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "PUT /api/enrollment/mode", "role:admin", s.requireRole(auth.RoleAdmin, s.handleSetEnrollmentMode))

	// Enrollment — device self-registration (public, no auth, rate-limited via M-07)
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "POST /api/devices/register", "limit:enrollmentLimiter", s.rateLimitPublic(s.enrollmentLimiter, s.handleDeviceRegister))
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "GET /api/devices/register/status", "limit:enrollmentLimiter", s.rateLimitPublic(s.enrollmentLimiter, s.handleDeviceRegisterStatus))
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "POST /api/devices/self/access-policy", "limit:enrollmentLimiter", s.rateLimitPublic(s.enrollmentLimiter, s.handleDeviceSelfAccessPolicy))
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "POST /api/devices/self/help-request", "limit:enrollmentLimiter", s.rateLimitPublic(s.enrollmentLimiter, s.handleDeviceSelfHelpRequest))
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "POST /api/devices/self/totp", "limit:enrollmentLimiter", s.rateLimitPublic(s.enrollmentLimiter, s.handleDeviceSelfTOTP))

	// Help requests — operator panel (raised by agents via CDAP or REST self endpoint)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/help/requests", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleListHelpRequests))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/help/requests/{id}", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleGetHelpRequest))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/help/requests/{id}/acknowledge", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleAcknowledgeHelpRequest))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/help/requests/{id}/resolve", "perm:chat.access", s.requirePermission(auth.PermChatAccess, s.handleResolveHelpRequest))

	// Panel grouping — device groups, their members and ACL, folders, grants.
	// Go owns these writes (strangler stage P2); the RustDesk client reads the
	// same tables through /api/device-group/accessible and /api/peers/list.
	s.registerPanelGroupRoutes(rs)
	s.registerCompanyGroupRoutes(rs)
	s.registerClientBuildRoutes(rs)
	s.registerHelpdeskAccountRoutes(rs)

	// Panel strategies — the console's own view of access-control strategies
	// and the user-group picker its dialogs need (strangler stage P2).
	s.registerPanelStrategyRoutes(rs)

	// Panel tickets — Go owns the panel ticket CRUD and comments (strangler P5).
	s.registerPanelTicketRoutes(rs)
	s.registerWebhookRoutes(rs)
	s.registerPluginRoutes(rs)
	s.registerPanelAccessRoutes(rs)
	// Activity, automation rules/history and saved reports (strangler P5).
	s.registerPanelOpsRoutes(rs)
	// Generated reports and CSV exports over the same database surfaces.
	s.registerPanelReportRoutes(rs)
	// Console settings: SMTP delivery and the panel security policy.
	s.registerPanelSettingsRoutes(rs)
	s.registerPanelObserveRoutes(rs)
	s.registerPanelScalingRoutes(rs)
	// Console identity: password reset, invitations and account security.
	s.registerPanelIdentityRoutes(rs)
	// Deployment Center backend: wizard registry state, drafts, completion,
	// session step-up re-auth, nav preferences and notice acknowledgements.
	s.registerDeploymentRoutes(rs)
	s.registerInstanceRoutes(rs)

	// Panel authorization catalog — the console's single source of section and
	// role-default definitions (strangler stage P3). Every signed-in principal
	// may read it: each role needs it to render its own navigation.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/catalog", "none", s.handlePanelCatalog)
	// Dashboard payload for the Go console: totals, uptime, ports, public key
	// and the RustDesk client fields, in one request.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/dashboard", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelDashboard))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/keys", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handlePanelKeys))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/keys/qr.png", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handlePanelKeysQR))
	// Console browser session: sign-in, second factor, session probe, sign-out.
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/panel/session/totp", "none", s.handlePanelBrowserSessionTOTP)
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/panel/session/totp/skip", "none", s.handlePanelBrowserSessionTOTPSkip)
	// One-time ticket for the live channels below. Requires an authenticated
	// principal (console session or panel-trust bridge), which the global auth
	// middleware already enforces for this path.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/ws-ticket", "none", s.handleWSTicket)
	// Injected panel events (LAN discovery, alert rules) published by the console
	// process so there is one fan-out path to the browser.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/ws-publish", "none", s.handleWSPublish)
	// Live channels served by Go directly (no console relay hop). The ticket is
	// a query parameter because a browser cannot set headers on a WebSocket
	// handshake; it is single-use and expires in 30 seconds.
	rs.Add(routereg.ClassInternal, routereg.AudOperator, "GET /ws/device-status", "ticket-in-query", s.handleWSDeviceStatus)
	rs.Add(routereg.ClassInternal, routereg.AudOperator, "GET /ws/panel-events", "ticket-in-query", s.handleWSPanelEvents)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/address-book/peers/{id}/alias", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelAddressBookAlias))

	// Time sync / billing (commercialization)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/timesync/status", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleTimeSyncStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/timesync/check", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleTimeSyncCheck))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/timesync/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleGetTimeSyncConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/timesync/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleSetTimeSyncConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/check", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleBillingConnectionCheck))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/packages", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleListBillingPackages))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/packages/{id}/preview", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleBillingPackagePreview))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/billing/packages", "perm:billing.manage", s.requirePermission(auth.PermBillingManage, s.handleCreateBillingPackage))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/billing/packages/{id}", "perm:billing.manage", s.requirePermission(auth.PermBillingManage, s.handleUpdateBillingPackage))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/billing/packages/{id}", "perm:billing.manage", s.requirePermission(auth.PermBillingManage, s.handleDeleteBillingPackage))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/contracts", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleListBillingContracts))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/billing/contracts", "perm:billing.manage", s.requirePermission(auth.PermBillingManage, s.handleCreateBillingContract))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/billing/contracts/{id}", "perm:billing.manage", s.requirePermission(auth.PermBillingManage, s.handleUpdateBillingContract))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/billing/contracts/{id}", "perm:billing.manage", s.requirePermission(auth.PermBillingManage, s.handleDeleteBillingContract))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/stats", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleBillingStats))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/sessions", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleListBillingSessions))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/sessions/pending", "perm:billing.reports", s.requirePermission(auth.PermBillingReports, s.handleGetPendingBillingSession))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/sessions/export", "perm:billing.export", s.requirePermission(auth.PermBillingExport, s.handleExportBillingSessions))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/reports", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleListBillingReports))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/reports/export", "perm:billing.export", s.requirePermission(auth.PermBillingExport, s.handleExportBillingReports))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/billing/sessions/{id}/report", "perm:billing.reports", s.requirePermission(auth.PermBillingReports, s.handleSubmitBillingReport))
	// Browser client aliases: the Web Remote document (billing-report.js) calls
	// the panel paths the Node console exposed, so the post-session work report
	// keeps working under the Go console. Same handlers, same guards.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/billing/check", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleBillingConnectionCheck))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/billing/sessions/pending", "perm:billing.reports", s.requirePermission(auth.PermBillingReports, s.handleGetPendingBillingSession))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/billing/sessions/{id}/report", "perm:billing.reports", s.requirePermission(auth.PermBillingReports, s.handleSubmitBillingReport))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/billing/currencies", "perm:billing.view", s.requirePermission(auth.PermBillingView, s.handleListBillingCurrencies))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/billing/currencies/{code}", "perm:billing.manage", s.requirePermission(auth.PermBillingManage, s.handleUpsertBillingCurrency))

	// Enrollment — operator approval (admin/operator)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/enrollment/pending", "role:operator", s.requireRole(auth.RoleOperator, s.handleListPendingDevices))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/enrollment/history", "role:operator", s.requireRole(auth.RoleOperator, s.handleListEnrollmentHistory))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/enrollment/approve/{id}", "role:operator", s.requireRole(auth.RoleOperator, s.handleApproveDevice))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/enrollment/reject/{id}", "role:operator", s.requireRole(auth.RoleOperator, s.handleRejectDevice))
	// Key rotation for a reinstalled/reset device that kept its ID. Approving a
	// new identity is a privileged decision, so it shares the enrollment
	// approval boundary rather than plain device edit.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/enrollment/pending-keys", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleListPendingDeviceKeys))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/enrollment/pending-keys/{id}", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleGetPendingDeviceKey))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/enrollment/pending-keys/{id}/approve", "role:operator", s.requireRole(auth.RoleOperator, s.handleApproveDeviceKey))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/enrollment/pending-keys/{id}/reject", "role:operator", s.requireRole(auth.RoleOperator, s.handleRejectDeviceKey))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/enrollment/clear-rejection/{id}", "role:operator", s.requireRole(auth.RoleOperator, s.handleClearEnrollmentRejection))

	// LDAP configuration (server.config permission)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/auth/ldap/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleGetLDAPConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/auth/ldap/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleSaveLDAPConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/auth/ldap/test", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleTestLDAPConnection))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/auth/ldap/verify", "none", s.handleLDAPVerifyCredentials)

	// OIDC/OAuth2 configuration (server.config permission)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/auth/oidc/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleGetOIDCConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/auth/oidc/config", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleSaveOIDCConfig))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/auth/oidc/test", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleTestOIDCDiscovery))
	// OIDC public endpoints (no auth — used by login page and IdP callback)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/auth/oidc/status", "none", s.handleOIDCLoginStatus)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/auth/oidc/authorize", "none", s.handleOIDCAuthorize)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/auth/oidc/callback", "none", s.handleOIDCCallback)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/auth/oidc/session", "none", s.handleOIDCSessionRedirect)
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "POST /api/auth/oidc/exchange", "none", s.handleOIDCExchange)

	// Combined SSO status — public, used by Node.js console to detect
	// whether LDAP or OIDC is enabled and auto-provision LDAP-authenticated
	// users on first login (#148).
	rs.Add(routereg.ClassPublic, routereg.AudRustdeskClient, "GET /api/auth/sso/status", "none", s.handleSSOStatus)

	// Branding (GET is public for desktop clients, POST is admin)
	rs.Add(routereg.ClassPublic, routereg.AudAnonymous, "GET /api/branding", "limit:brandingLimiter", s.rateLimitPublic(s.brandingLimiter, s.handleGetBranding))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/branding", "role:admin", s.requireRole(auth.RoleAdmin, s.handleSaveBranding))

	// Panel-facing branding. The console edits client branding through the same
	// handlers, but gated by branding.edit: role:admin alone locked out the
	// global_admin role that the Node console admits. Console branding (the
	// shell's own colours, micro-texts and logo) sits behind server.config.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/branding", "perm:branding.edit", s.requirePermission(auth.PermBrandingEdit, s.handleGetBranding))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/branding", "perm:branding.edit", s.requirePermission(auth.PermBrandingEdit, s.handleSaveBranding))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/settings/branding", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleGetConsoleBranding))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/settings/branding", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleSaveConsoleBranding))

	// Short-code pairing (host + 6 characters).
	// Redeem/preview are public because the client has no credentials yet; they are
	// rate-limited and a valid code is required. Minting and revoking require an operator.
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "POST /api/pairing/redeem", "limit:pairingLimiter", s.rateLimitPublic(s.pairingLimiter, s.handlePairingRedeem))
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "POST /api/pairing/config", "limit:pairingLimiter", s.rateLimitPublic(s.pairingLimiter, s.handlePairingConfigPreview))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/pairing/codes", "role:operator", s.requireRole(auth.RoleOperator, s.handleCreatePairingCode))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/pairing/codes", "role:operator", s.requireRole(auth.RoleOperator, s.handleListPairingCodes))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/pairing/codes/{id}", "role:operator", s.requireRole(auth.RoleOperator, s.handleDeletePairingCode))

	// BetterRDP connector: host pairing, outbound channel and browser viewer relay.
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "POST /api/betterrdp/pair", "limit:pairingLimiter", s.rateLimitPublic(s.pairingLimiter, s.handleBetterRdpPair))
	rs.Add(routereg.ClassInternal, routereg.AudBetterdeskAgent, "GET /ws/betterrdp/agent", "device-signature", s.handleBetterRdpAgent)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/betterrdp/devices/{id}/info", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleBetterRdpInfo))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/betterrdp/devices/{id}/session", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleBetterRdpViewer))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/account/betterrdp-credentials/{deviceId}", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleGetBetterRdpCredential))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/account/betterrdp-credentials/{deviceId}", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handlePutBetterRdpCredential))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/account/betterrdp-credentials/{deviceId}", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleDeleteBetterRdpCredential))

	// Browser support agents: public page endpoints are token-gated and rate-limited.
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/browser-agents/enroll", "limit:browserAgentLimiter", s.rateLimitPublic(s.browserAgentLimiter, s.handleBrowserAgentEnroll))
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "GET /api/browser-agents/push/key", "limit:browserAgentLimiter", s.rateLimitPublic(s.browserAgentLimiter, s.handleBrowserAgentPushKey))
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/browser-agents/push/subscribe", "limit:browserAgentLimiter", s.rateLimitPublic(s.browserAgentLimiter, s.handleBrowserAgentPushSubscribe))
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/browser-agents/push/unsubscribe", "limit:browserAgentLimiter", s.rateLimitPublic(s.browserAgentLimiter, s.handleBrowserAgentPushUnsubscribe))
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/browser-agents/pending", "limit:browserAgentLimiter", s.rateLimitPublic(s.browserAgentLimiter, s.handleBrowserAgentPending))
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/browser-agents/pending/ack", "limit:browserAgentLimiter", s.rateLimitPublic(s.browserAgentLimiter, s.handleBrowserAgentPendingAck))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/browser-agents/enrollments", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleBrowserAgentEnrollmentCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/browser-agents/enrollments", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleBrowserAgentEnrollmentList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/browser-agents/enrollments/{id}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleBrowserAgentEnrollmentRevoke))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/browser-agents/devices/{id}", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleBrowserAgentDeviceInfo))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/browser-agents/devices/{id}/notify", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleBrowserAgentNotify))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/browser-agents/devices/{id}/revoke", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handleBrowserAgentRevoke))

	// CDAP device management (requires CDAP gateway to be enabled)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/status", "none", s.handleCDAPStatus)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/devices", "none", s.handleCDAPListDevices)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/devices/{id}", "none", s.handleCDAPDeviceInfo)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/devices/{id}/manifest", "none", s.handleCDAPDeviceManifest)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/devices/{id}/state", "none", s.handleCDAPDeviceState)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/cdap/devices/{id}/command", "role:operator", s.requireRole(auth.RoleOperator, s.handleCDAPSendCommand))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/alerts", "none", s.handleCDAPAlerts)
	// The console's CDAP page toggles the gateway through this route; the
	// setting is persisted and applied on the next server start.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/cdap/toggle", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleCDAPToggle))

	// CDAP auth delegation (admin only)
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "POST /api/cdap/delegate", "role:admin", s.requireRole(auth.RoleAdmin, s.handleCDAPDelegateCreate))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "DELETE /api/cdap/delegate/{id}", "role:admin", s.requireRole(auth.RoleAdmin, s.handleCDAPDelegateRevoke))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "GET /api/cdap/delegations", "role:admin", s.requireRole(auth.RoleAdmin, s.handleCDAPDelegateList))

	// CDAP terminal WebSocket (admin only, upgraded inside handler)
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "GET /api/cdap/devices/{id}/terminal", "role:admin", s.requireRole(auth.RoleAdmin, s.handleCDAPTerminal))

	// CDAP remote desktop WebSocket. Browser support agents are view-only and
	// available to operators; non-browser CDAP desktops remain admin-only inside
	// the handler.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/devices/{id}/desktop", "role:operator", s.requireRole(auth.RoleOperator, s.handleCDAPDesktop))

	// CDAP video stream WebSocket (operator+)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/devices/{id}/video", "role:operator", s.requireRole(auth.RoleOperator, s.handleCDAPVideo))

	// CDAP file browser WebSocket (admin only)
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "GET /api/cdap/devices/{id}/files", "role:admin", s.requireRole(auth.RoleAdmin, s.handleCDAPFileBrowser))

	// CDAP audio stream WebSocket (operator+)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/cdap/devices/{id}/audio", "role:operator", s.requireRole(auth.RoleOperator, s.handleCDAPAudio))

	// MeshCentral compatibility REST
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/mesh/server-id", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleMeshServerID))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/mesh/status", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleMeshStatus))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/mesh/groups", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleMeshGroupsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/groups", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleMeshGroupsSave))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/mesh/download.msh", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleMeshDownloadMSH))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/desktop", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleMeshDesktopTunnel))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/terminal", "perm:mesh.terminal", s.requirePermission(auth.PermMeshTerminal, s.handleMeshTerminalTunnel))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/files", "perm:mesh.files", s.requirePermission(auth.PermMeshFiles, s.handleMeshFilesTunnel))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/share", "role:operator", s.requireRole(auth.RoleOperator, s.handleMeshShareCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/mesh/share/validate", "none", s.handleMeshShareValidate)

	// Guest Access Links (temporary RdClient allowlist links)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/guest/access-links", "perm:guest.create", s.requirePermission(auth.PermGuestCreate, s.handleGuestAccessCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/guest/access-links", "perm:guest.create", s.requirePermission(auth.PermGuestCreate, s.handleGuestAccessList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/guest/access-links/{id}", "perm:guest.create", s.requirePermission(auth.PermGuestCreate, s.handleGuestAccessRevoke))
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "GET /api/guest/access-links/validate", "none", s.handleGuestAccessValidate)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/guest/access-links/consume", "perm:guest.create", s.requirePermission(auth.PermGuestCreate, s.handleGuestAccessConsume))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/guest/access-links/events", "perm:guest.create", s.requirePermission(auth.PermGuestCreate, s.handleGuestAccessEvent))
	rs.Add(routereg.ClassPublic, routereg.AudBetterdeskClient, "GET /api/guest/access-links/peers", "none", s.handleGuestAccessPeers)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/tcp", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleMeshTcpRelay))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/udp", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleMeshUdpRelay))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/power", "perm:mesh.power", s.requirePermission(auth.PermMeshPower, s.handleMeshPower))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/group", "perm:server.config", s.requirePermission(auth.PermServerConfig, s.handleMeshDeviceGroup))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/mesh/recordings", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleMeshRecordingsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/mesh/recordings/{id}", "perm:device.connect", s.requirePermission(auth.PermDeviceConnect, s.handleMeshRecordingDownload))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/session/recordings", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handleSessionRecordingsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/mesh/devices/{id}/exec", "role:operator", s.requireRole(auth.RoleOperator, s.handleMeshExec))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/peers/{id}/exec", "role:operator", s.requireRole(auth.RoleOperator, s.handleUnifiedPeerExec))

	if s.meshGw != nil {
		s.meshGw.RegisterRoutes(rs)
	}

	// BetterDesk desktop client management WebSocket (no API key — device auth)
	rs.Add(routereg.ClassInternal, routereg.AudBetterdeskAgent, "GET /ws/bd-mgmt/{device_id}", "ticket-in-query", s.handleBdMgmt)
	// Management REST endpoints (admin/operator only)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/bd/mgmt/{device_id}/status", "none", s.handleBdMgmtStatus)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/bd/mgmt/{device_id}/send", "role:operator", s.requireRole(auth.RoleOperator, s.handleBdMgmtSend))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/bd/mgmt/connected", "none", s.handleBdMgmtConnected)

	// Prometheus metrics. Gated via H-03 — see handleMetrics for the actual
	// IP-allowlist / auth check. We register a wrapper here that enforces the
	// policy before any metric data is exposed.
	rs.Add(routereg.ClassInternal, routereg.AudOperator, "GET /metrics", "metrics-guard", s.metricsGuard(s.handleMetrics))

	// Catch-all: return JSON 404 for unmatched routes.
	// Go's default ServeMux returns HTML which breaks RustDesk (Dart) client parsing.
	// Logs every miss so missing client compatibility endpoints are easy to spot.
	// Diagnostics suggestion credit: progloto (PR #81).
	rs.Add(routereg.ClassPublic, routereg.AudAnonymous, "/", "none", s.handleNotFound)
}

// handleNotFound answers every unmatched request. Go's default ServeMux replies with
// HTML, which breaks RustDesk's (Dart) JSON parsing, so the miss is answered here in
// JSON and logged: the log line is how a client calling an endpoint that was never
// mounted shows up during a release.
func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip == "" {
		ip = r.RemoteAddr
	}
	ua := r.Header.Get("User-Agent")
	if len(ua) > 80 {
		ua = ua[:80] + "…"
	}
	log.Printf("[api] 404 %s %s from %s ua=%q", r.Method, r.URL.Path, ip, ua)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	w.Write([]byte(`{"error":"not found"}`))
}

// Start launches the HTTP API server.
func (s *Server) Start(ctx context.Context) error {
	// The registry owns the mux. Everything the chain below can route is therefore
	// something the manifest lists, which is what the route gates in routes_ast_test.go
	// assert against source.
	rs := routereg.New(http.NewServeMux())

	// Server-owned lifetime: background loops (ticket janitor) must end when the
	// server stops, not when the caller's context happens to be cancelled. Tests
	// pass a context that never ends, so Stop must be able to cancel them.
	runCtx, cancelRun := context.WithCancel(ctx)
	s.runCancel = cancelRun

	s.registerAPIRoutes(rs)

	addr := fmt.Sprintf(":%d", s.cfg.APIPort)
	s.httpSrv = &http.Server{
		Addr:        addr,
		Handler:     s.compressMiddleware(s.countRequests(s.secureEnvelopeMiddleware(s.authMiddleware(rs.Mux())))),
		ReadTimeout: 10 * time.Second,
		// No WriteTimeout — WebSocket connections need unlimited write time.
		// Individual REST handlers are responsible for their own deadlines.
		IdleTimeout: 120 * time.Second,
		BaseContext: func(l net.Listener) context.Context {
			return ctx
		},
	}

	// Enable TLS only if explicitly opted in via --tls-api or --force-https
	useTLS := s.cfg.APITLSEnabled()
	if useTLS {
		tlsCfg, err := config.LoadTLSConfig(s.cfg.TLSCertFile, s.cfg.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("api: %w", err)
		}
		s.httpSrv.TLSConfig = tlsCfg
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runWSTicketJanitor(runCtx)
	}()

	// Bind explicitly so the API port can also accept relay framing from clients
	// whose baked `relay-server` value carries no port (they resolve it to the API
	// port). HTTP and TLS pass through untouched; see sniff_listener.go.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("api: listen %s: %w", addr, err)
	}
	var serveLn net.Listener = ln
	if s.relay != nil {
		serveLn = newProtocolSniffListener(ln, s.relay.ServeConn)
		log.Printf("[api] relay compatibility enabled on %s (portless relay-server clients)", addr)
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if useTLS {
			log.Printf("[api] HTTPS listening on %s (TLS enabled)", addr)
			if err := s.httpSrv.ServeTLS(serveLn, "", ""); err != nil && err != http.ErrServerClosed {
				log.Printf("[api] HTTPS server error: %v", err)
			}
		} else {
			log.Printf("[api] HTTP listening on %s", addr)
			if err := s.httpSrv.Serve(serveLn); err != nil && err != http.ErrServerClosed {
				log.Printf("[api] HTTP server error: %v", err)
			}
		}
	}()

	return nil
}

// Stop gracefully shuts down the HTTP server.
func (s *Server) Stop() {
	log.Printf("[api] Shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if s.runCancel != nil {
		s.runCancel()
	}
	if s.httpSrv != nil {
		s.httpSrv.Shutdown(ctx)
	}
	s.wg.Wait()
	log.Printf("[api] Stopped")
}

// --- Middleware ---

// --- Handlers ---

// handleHealth returns a minimal liveness payload.
//
// SECURITY (audit H1, 2026-11-13): `/api/health` used to be public and exposed
// peer counts, relay configuration, clock-sync state and the billing flag — a
// free fleet map for anyone on the Internet. Anonymous callers now get
// `{status, version}` only; the operational detail moved to `/api/server/stats`,
// which is gated by `metricsGuard` (IP allowlist or a valid API key).
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.version,
	})
}

// handleHealthDetail serves the full health payload for authorized operators.
// Access is enforced by metricsGuard, same policy as /metrics.
func (s *Server) handleHealthDetail(w http.ResponseWriter, r *http.Request) {
	total, online, _ := s.db.GetPeerCount()
	payload := map[string]any{
		"status":       "ok",
		"version":      s.version,
		"peers_total":  total,
		"peers_online": online,
		"uptime":       time.Since(startTime).String(),
		"tls":          s.cfg.TLSCertFile != "" && s.cfg.TLSKeyFile != "",
	}
	if s.peers != nil {
		peerStats := s.peers.GetStats(config.DegradedThreshold, config.CriticalThreshold)
		payload["peers_in_memory"] = peerStats.Total
		payload["peers_degraded"] = peerStats.Degraded
		payload["peers_critical"] = peerStats.Critical
		payload["peers_udp"] = peerStats.UDP
		payload["peers_tcp"] = peerStats.TCP
		payload["peers_ws"] = peerStats.WS
	}
	if s.relay != nil {
		payload["relay_active_sessions"] = s.relay.ActiveSessions.Load()
		payload["relay_total_relayed"] = s.relay.TotalRelayed.Load()
		// Non-zero means at least one client resolves a portless relay to the API
		// port and is served by the sniff fallback (api/sniff_listener.go).
		payload["relay_api_port_fallback_connections"] = RelayFallbackConnections.Load()
	}
	if s.billing != nil {
		payload["billing_pending_relays"] = s.billing.PendingRelayCount()
	}
	if s.timeSync != nil {
		payload["clock_synced"] = s.timeSync.IsSynced()
	}
	if s.cfg != nil {
		connection := s.cfg.ConnectionSettings()
		payload["connection"] = map[string]any{
			"p2p_first":                  connection.P2PFirst,
			"always_use_relay":           connection.AlwaysUseRelay,
			"p2p_fallback_ms":            connection.P2PFallbackMs,
			"same_nat_relay":             connection.SameNATRelay,
			"allow_shared_nat_initiator": connection.AllowSharedNATInitiator,
			"logged_in_only_initiator":   connection.LoggedInOnlyInitiator,
			"operator_only_outbound":     connection.OperatorOnlyOutbound,
			"relay_servers":              s.cfg.RelayServers,
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleQuickSupportSign signs a Quick Support profile with this instance's key.
//
// The seed never leaves the server: the console posts the profile payload and
// gets back the signed blob plus the public key and its attestation. That keeps
// the private half inside one instance, under the same permissions as the server
// key, instead of copying it into the panel's environment or a file next to it.
func (s *Server) handleQuickSupportSign(w http.ResponseWriter, r *http.Request) {
	if s.instanceKeys == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "instance keys not initialized",
		})
		return
	}

	// The payload is the exact bytes to sign. Reading it as raw JSON and signing
	// the canonical re-encoding keeps the signature stable across key order.
	var body struct {
		Payload map[string]any `json:"payload"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unreadable body"})
		return
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Payload == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload required"})
		return
	}

	canonical, err := canonicalJSON(body.Payload)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload not encodable"})
		return
	}

	set, err := s.instanceKeys.Load()
	if err != nil {
		log.Printf("[api] instance keys unavailable: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "instance keys unavailable"})
		return
	}

	sig, err := set.Profile.Sign(canonical)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "signing failed"})
		return
	}

	// NaCl combined form: [64-byte signature][message], base64 — what the client
	// expects in custom.txt.
	combined := append([]byte(nil), sig...)
	combined = append(combined, canonical...)

	publicKey := set.Profile.PublicKeyBase64()
	// Bind the attestation to the host the profile actually advertises. Behind
	// Docker/Traefik the console reaches this endpoint on an internal address,
	// so the request Host would otherwise bind the attestation to the container
	// name while the agent expects the public server host.
	host := payloadInstanceHost(body.Payload)
	if host == "" {
		host = requestInstanceHost(r)
	}
	attestation, err := s.signInstanceAttestation(instancekeys.KindProfile, host, publicKey)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "attestation failed"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"schema_version":        1,
		"signed":                base64.StdEncoding.EncodeToString(combined),
		"public_key":            publicKey,
		"attestation":           base64.StdEncoding.EncodeToString(attestation),
		"instance_host":         host,
		"rendezvous_public_key": rendezvousKeyBase64(s),
	})
}

func rendezvousKeyBase64(s *Server) string {
	if s.keyPair == nil {
		return ""
	}
	return s.keyPair.PublicKeyBase64()
}

// canonicalJSON marshals a JSON value with sorted object keys and no extra
// whitespace, so the same payload always produces the same bytes to sign.
func canonicalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonical(&buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonical(buf *bytes.Buffer, value any) error {
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			encodedKey, err := json.Marshal(key)
			if err != nil {
				return err
			}
			buf.Write(encodedKey)
			buf.WriteByte(':')
			if err := writeCanonical(buf, typed[key]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, item := range typed {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonical(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return err
		}
		buf.Write(encoded)
	}
	return nil
}

// handlePubKey returns the server's Ed25519 public key in base64 format.
// This is the "key" value that RustDesk clients use for E2E encryption verification.
// Public endpoint — no authentication required (rate-limited at the route).
// Only the base64 form is returned; key_hex was removed to keep the surface minimal.
func (s *Server) handlePubKey(w http.ResponseWriter, r *http.Request) {
	if s.keyPair == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "Server keypair not initialized",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"key": s.keyPair.PublicKeyBase64(),
	})
}

// handleQuickSupportInstanceKey publishes this instance's Quick Support signing
// keys, attested by the rendezvous key the client already trusts.
//
// Why attestation instead of publishing the key alone: an agent must learn which
// key signs its profile without embedding one in the binary (a shared key would
// let any operator of that build mint an agent for someone else's server). The
// client knows the rendezvous public key from its connection profile, so it can
// verify this statement and pin the result. The signature is bound to the
// instance host and to the key itself, so neither can be replayed elsewhere.
//
// Rotation is deliberately absent: a new key invalidates every deployed agent,
// so replacing these is an operator action with a fresh build, not an endpoint.
func (s *Server) handleQuickSupportInstanceKey(w http.ResponseWriter, r *http.Request) {
	if s.instanceKeys == nil || s.keyPair == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "instance keys not initialized",
		})
		return
	}

	set, err := s.instanceKeys.Load()
	if err != nil {
		log.Printf("[api] instance keys unavailable: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "instance keys unavailable",
		})
		return
	}

	host := requestInstanceHost(r)
	profileKey := set.Profile.PublicKeyBase64()
	updateKey := set.Update.PublicKeyBase64()

	profileSig, err := s.signInstanceAttestation(
		instancekeys.KindProfile, host, profileKey)
	if err != nil {
		log.Printf("[api] profile attestation failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "attestation failed"})
		return
	}
	updateSig, err := s.signInstanceAttestation(
		instancekeys.KindUpdate, host, updateKey)
	if err != nil {
		log.Printf("[api] update attestation failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "attestation failed"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"schema_version":        1,
		"instance_host":         host,
		"rendezvous_public_key": s.keyPair.PublicKeyBase64(),
		"profile": map[string]string{
			"public_key":  profileKey,
			"attestation": base64.StdEncoding.EncodeToString(profileSig),
		},
		"update": map[string]string{
			"public_key":  updateKey,
			"attestation": base64.StdEncoding.EncodeToString(updateSig),
		},
	})
}

// signInstanceAttestation signs the domain-separated statement for one key.
func (s *Server) signInstanceAttestation(kind instancekeys.Kind, host, publicKey string) ([]byte, error) {
	if s.keyPair == nil || len(s.keyPair.PrivateKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("rendezvous signing key unavailable")
	}
	msg := instancekeys.AttestationContext(kind, host, publicKey)
	return ed25519.Sign(s.keyPair.PrivateKey, msg), nil
}

// requestInstanceHost resolves the host an attestation is bound to. It prefers the
// request host the agent dialled, so a statement made for one deployment cannot be
// replayed against another that shares a key.
func payloadInstanceHost(payload map[string]any) string {
	override, _ := payload["override-settings"].(map[string]any)
	for _, key := range []string{"custom-rendezvous-server", "api-server"} {
		value, _ := override[key].(string)
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		value = strings.TrimPrefix(strings.TrimPrefix(value, "https://"), "http://")
		if slash := strings.IndexByte(value, '/'); slash >= 0 {
			value = value[:slash]
		}
		if at := strings.LastIndexByte(value, '@'); at >= 0 {
			value = value[at+1:]
		}
		if strings.HasPrefix(value, "[") {
			if end := strings.IndexByte(value, ']'); end > 0 {
				value = value[1:end]
			}
		} else if idx := strings.IndexByte(value, ':'); idx > 0 {
			value = value[:idx]
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" && value != "unknown" {
			return value
		}
	}
	return ""
}

func requestInstanceHost(r *http.Request) string {
	host := ""
	if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
		host = strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end > 0 {
			host = host[1:end]
		}
	} else if idx := strings.IndexByte(host, ':'); idx > 0 {
		host = host[:idx]
	}
	if host == "" {
		return "unknown"
	}
	return strings.ToLower(host)
}

func (s *Server) handleServerStats(w http.ResponseWriter, r *http.Request) {
	total, online, _ := s.db.GetPeerCount()
	memStats := runtime.MemStats{}
	runtime.ReadMemStats(&memStats)

	peerStats := s.peers.GetStats(config.DegradedThreshold, config.CriticalThreshold)

	stats := map[string]any{
		"version":         s.version,
		"go_version":      runtime.Version(),
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"goroutines":      runtime.NumGoroutine(),
		"memory_alloc_mb": float64(memStats.Alloc) / 1024 / 1024,
		"memory_sys_mb":   float64(memStats.Sys) / 1024 / 1024,
		"peers_total":     total,
		"peers_online":    online,
		"peers_in_memory": s.peers.Count(),
		"uptime":          time.Since(startTime).String(),
		"uptime_seconds":  int(time.Since(startTime).Seconds()),
		// Enhanced status stats from peer map
		"peers_online_live": peerStats.Online,
		"peers_degraded":    peerStats.Degraded,
		"peers_critical":    peerStats.Critical,
		"peers_udp":         peerStats.UDP,
		"peers_tcp":         peerStats.TCP,
		"peers_ws":          peerStats.WS,
		"peers_banned": func() int {
			if n, err := s.db.GetBannedPeerCount(); err == nil {
				return n
			}
			return peerStats.Banned
		}(),
		"peers_disabled":      peerStats.Disabled,
		"avg_uptime_secs":     peerStats.AvgUptimeSecs,
		"avg_beat_age_secs":   peerStats.AvgBeatAge,
		"total_registrations": s.peers.TotalRegistrations(),
		"total_expired":       s.peers.TotalExpired(),
	}

	if s.relay != nil {
		stats["relay_active_sessions"] = s.relay.ActiveSessions.Load()
		stats["relay_total_relayed"] = s.relay.TotalRelayed.Load()
	}

	if s.bwLimiter != nil {
		bwStats := s.bwLimiter.Stats()
		stats["bandwidth_bytes_transferred"] = bwStats.TotalBytesTransferred
		stats["bandwidth_active_sessions"] = bwStats.ActiveSessions
		stats["bandwidth_throttle_hits"] = bwStats.ThrottleHits
	}

	if s.blocklist != nil {
		stats["blocklist_count"] = s.blocklist.Count()
	}

	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handleListPeers(w http.ResponseWriter, r *http.Request) {
	// Detect RustDesk client group model request: the Flutter client sends
	// ?accessible=&status=1&pageSize=100 and expects {total,data} envelope
	// with PeerPayload format (status as int, info as nested map).
	// Issue #138: without this detection, the client gets status:"ONLINE"
	// (string) where it expects int, causing "type 'String' is not a subtype
	// of type 'int?'" error.
	if r.URL.Query().Has("accessible") || r.URL.Query().Has("pageSize") {
		s.handleClientPeersList(w, r)
		return
	}

	includeDeleted := r.URL.Query().Get("include_deleted") == "true"
	limit, offset, paginated := parsePeerListPagination(r)

	// Data scoping: global roles see everything; every other principal is
	// limited to devices assigned to its active organization(s). An account
	// without an organization gets an explicit denial, not a global list.
	globalScope, callerOrgIDs, scopeErr := s.resolveCallerOrgScope(r)
	if scopeErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Organization scope unavailable"})
		return
	}
	if !globalScope && len(callerOrgIDs) == 0 {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "No organization scope for this account"})
		return
	}
	orgID := getOrgIDFromCtx(r)
	username := getUsernameFromCtx(r)
	role := getRoleFromCtx(r)
	needsDeviceACL := !globalScope

	var peers []*db.Peer
	var total int
	var err error
	// When device-group ACL applies, load the full candidate set first so
	// pagination cannot leak peers on later pages from an unscoped DB query.
	if needsDeviceACL {
		seen := make(map[string]bool)
		for _, scopedOrgID := range callerOrgIDs {
			orgPeers, listErr := s.db.ListPeersForOrg(scopedOrgID, includeDeleted)
			if listErr != nil {
				err = listErr
				break
			}
			for _, p := range orgPeers {
				if p != nil && !seen[p.ID] {
					seen[p.ID] = true
					peers = append(peers, p)
				}
			}
		}
	} else if paginated {
		if orgID != "" {
			peers, total, err = s.db.ListPeersForOrgPaginated(orgID, includeDeleted, limit, offset)
		} else {
			peers, total, err = s.db.ListPeersPaginated(includeDeleted, limit, offset)
		}
	} else if orgID != "" {
		peers, err = s.db.ListPeersForOrg(orgID, includeDeleted)
	} else {
		peers, err = s.db.ListPeers(includeDeleted)
	}
	if err != nil {
		writeInternalError(w, err, "ListPeers")
		return
	}

	if needsDeviceACL {
		peerByID := make(map[string]*db.Peer, len(peers))
		for _, p := range peers {
			if p != nil {
				peerByID[p.ID] = p
			}
		}
		user := s.rustDeskUserForGroups(r, username, role)
		if visible := s.rustDeskVisiblePeerSet(user, role, peerByID); visible != nil {
			filtered := make([]*db.Peer, 0, len(peers))
			for _, p := range peers {
				if p != nil && visible[p.ID] {
					filtered = append(filtered, p)
				}
			}
			peers = filtered
		}
		total = len(peers)
		if paginated {
			start := offset
			if start < 0 {
				start = 0
			}
			if start > len(peers) {
				peers = nil
			} else {
				end := start + limit
				if end > len(peers) {
					end = len(peers)
				}
				peers = peers[start:end]
			}
		}
	}

	// Enrich with live online status and status tier from memory map.
	// Issue #138 hardening: override db.Peer.Status (string) with an int
	// so any RustDesk client that reaches this handler without the
	// ?accessible / ?pageSize detection still receives a valid int.
	type peerResponse struct {
		*db.Peer
		Status        int         `json:"status"`      // 1=active, 0=disabled (overrides db.Peer.Status string)
		StatusText    string      `json:"status_text"` // Original string status for admin panel
		LiveOnline    bool        `json:"live_online"`
		SignalReady   bool        `json:"signal_ready"` // Live signal transport is registered
		LiveStatus    peer.Status `json:"live_status"`
		Platform      string      `json:"platform"`
		CDAPConnected bool        `json:"cdap_connected"`
		MeshConnected bool        `json:"mesh_connected"`
		MeshNodeID    string      `json:"mesh_node_id,omitempty"`
	}

	result := make([]peerResponse, len(peers))
	for i, p := range peers {
		liveOnline := s.peers.IsOnline(p.ID, config.RegTimeout)
		signalReady := liveOnline
		liveStatus := peer.StatusOffline
		if snap, ok := s.peers.GetSnapshot(p.ID, config.DegradedThreshold, config.CriticalThreshold); ok {
			liveStatus = snap.Status
		}
		// BetterDesk clients may be reachable through the HTTP heartbeat API
		// without a UDP/WebSocket signal entry. Use the recent DB heartbeat as
		// the liveness source in that case.
		if !liveOnline && p.DeviceType != "browser_agent" && p.DeviceType != "betterrdp" && !p.LastOnline.IsZero() && time.Since(p.LastOnline) <= config.RegTimeout {
			liveOnline = true
			liveStatus = peer.StatusOnline
		}

		// BetterRDP hosts connect outbound through a signed agent WebSocket; the
		// BetterRDP hub owns that presence, not the UDP signal map.
		if betterRdpHubState.connected(p.ID) {
			if !liveOnline {
				liveOnline = true
				signalReady = true
				liveStatus = peer.StatusOnline
			}
			p.LastOnline = time.Now().UTC()
		}

		// CDAP overlay: device connected via CDAP gateway is online
		cdapConnected := s.cdapGw != nil && s.cdapGw.IsConnected(p.ID)
		if cdapConnected && !liveOnline {
			liveOnline = true
			liveStatus = peer.StatusOnline
		}
		meshConnected := s.meshGw != nil && s.meshGw.IsConnected(p.ID)
		if meshConnected && !liveOnline {
			liveOnline = true
			liveStatus = peer.StatusOnline
		}
		meshNodeID := ""
		if s.meshGw != nil {
			meshNodeID = s.meshGw.MeshNodeID(p.ID)
		}

		statusInt := 1
		if p.Disabled {
			statusInt = 0
		}

		result[i] = peerResponse{
			Peer:          p,
			Status:        statusInt,
			StatusText:    p.Status,
			LiveOnline:    liveOnline,
			SignalReady:   signalReady,
			LiveStatus:    liveStatus,
			Platform:      p.OS,
			CDAPConnected: cdapConnected,
			MeshConnected: meshConnected,
			MeshNodeID:    meshNodeID,
		}
	}

	if paginated {
		writeJSON(w, http.StatusOK, map[string]any{
			"total": total,
			"data":  result,
		})
		return
	}

	writeJSON(w, http.StatusOK, result)
}

func parsePeerListPagination(r *http.Request) (limit, offset int, paginated bool) {
	limitStr := r.URL.Query().Get("limit")
	if limitStr == "" {
		limitStr = r.URL.Query().Get("page_size")
	}
	if limitStr == "" {
		return 0, 0, false
	}
	limit, _ = strconv.Atoi(limitStr)
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	return limit, (page - 1) * limit, true
}

// handleClientPeersList returns peers in the {total,data} envelope format
// expected by the RustDesk Flutter client's group model.  The PeerPayload
// format requires:
//   - status: int (1=active, 0=disabled) — NOT the string "ONLINE"/"OFFLINE"
//   - info: map with device_name, os, username — NOT flat hostname/os fields
//   - user: string (owner username)
//   - user_name: string (display name)
//
// This fixes Issue #138: "type 'String' is not a subtype of type 'int?'"
// which occurred because the admin API returned status as a string.
func (s *Server) handleClientPeersList(w http.ResponseWriter, r *http.Request) {
	data, total := s.buildRustDeskPeerList(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"total": total,
		"data":  data,
	})
}

func (s *Server) handleGetPeer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	// Org scope check: org-scoped users can only access devices in their org.
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	p, err := s.db.GetPeer(id)
	if err != nil {
		writeInternalError(w, err, "GetPeer")
		return
	}
	if p == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Peer not found"})
		return
	}

	// Enrich with live status from memory map (same as handleListPeers)
	liveOnline := s.peers.IsOnline(p.ID, config.RegTimeout)
	liveStatus := peer.StatusOffline
	if snap, ok := s.peers.GetSnapshot(p.ID, config.DegradedThreshold, config.CriticalThreshold); ok {
		liveStatus = snap.Status
	}
	if !liveOnline && p.DeviceType != "browser_agent" && p.DeviceType != "betterrdp" && !p.LastOnline.IsZero() && time.Since(p.LastOnline) <= config.RegTimeout {
		liveOnline = true
		liveStatus = peer.StatusOnline
	}

	// BetterRDP hosts connect outbound through a signed agent WebSocket; the
	// BetterRDP hub owns that presence, not the UDP signal map.
	betterRdpConnected := betterRdpHubState.connected(p.ID)
	if betterRdpConnected {
		if !liveOnline {
			liveOnline = true
			liveStatus = peer.StatusOnline
		}
		p.LastOnline = time.Now().UTC()
	}

	// CDAP overlay
	cdapConnected := s.cdapGw != nil && s.cdapGw.IsConnected(p.ID)
	if cdapConnected && !liveOnline {
		liveOnline = true
		liveStatus = peer.StatusOnline
	}
	meshConnected := s.meshGw != nil && s.meshGw.IsConnected(p.ID)
	if meshConnected && !liveOnline {
		liveOnline = true
		liveStatus = peer.StatusOnline
	}
	meshNodeID := ""
	if s.meshGw != nil {
		meshNodeID = s.meshGw.MeshNodeID(p.ID)
	}

	type singlePeerResponse struct {
		*db.Peer
		Status        int         `json:"status"`      // 1=active, 0=disabled (overrides db.Peer.Status string)
		StatusText    string      `json:"status_text"` // Original string status for admin panel
		LiveOnline    bool        `json:"live_online"`
		SignalReady   bool        `json:"signal_ready"` // Live signal transport is registered
		LiveStatus    peer.Status `json:"live_status"`
		Platform      string      `json:"platform"`
		CDAPConnected bool        `json:"cdap_connected"`
		MeshConnected bool        `json:"mesh_connected"`
		MeshNodeID    string      `json:"mesh_node_id,omitempty"`
	}

	statusInt := 1
	if p.Disabled {
		statusInt = 0
	}
	signalReady := s.peers.IsOnline(p.ID, config.RegTimeout) || betterRdpConnected

	writeJSON(w, http.StatusOK, singlePeerResponse{
		Peer:          p,
		Status:        statusInt,
		StatusText:    p.Status,
		LiveOnline:    liveOnline,
		SignalReady:   signalReady,
		LiveStatus:    liveStatus,
		Platform:      p.OS,
		CDAPConnected: cdapConnected,
		MeshConnected: meshConnected,
		MeshNodeID:    meshNodeID,
	})
}

// handleLinkedPeers returns all peers linked to the given peer ID.
// GET /api/peers/{id}/linked
func (s *Server) handleLinkedPeers(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	linked, err := s.db.GetLinkedPeers(id)
	if err != nil {
		writeInternalError(w, err, "GetLinkedPeers")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"peer_id": id,
		"linked":  linked,
		"total":   len(linked),
	})
}

// handleUpdatePeerFields partially updates a peer's editable fields (note, user, tags).
// PATCH /api/peers/{id}
func (s *Server) handleUpdatePeerFields(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	var body struct {
		Note        *string `json:"note"`
		User        *string `json:"user"`
		Tags        *string `json:"tags"`
		DisplayName *string `json:"display_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}

	fields := make(map[string]string)
	if body.Note != nil {
		fields["note"] = *body.Note
	}
	if body.User != nil {
		fields["user"] = *body.User
	}
	if body.Tags != nil {
		fields["tags"] = *body.Tags
	}
	if body.DisplayName != nil {
		fields["display_name"] = *body.DisplayName
	}

	if len(fields) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "No fields to update"})
		return
	}

	if err := s.db.UpdatePeerFields(id, fields); err != nil {
		writeInternalError(w, err, "UpdatePeerFields")
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerUpdated, s.remoteIP(r), id, nil)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated", "id": id})
}

func (s *Server) handleDeletePeer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}
	hard := r.URL.Query().Get("hard") == "true"
	revoke := r.URL.Query().Get("revoke") == "true"
	cascade := r.URL.Query().Get("cascade") == "true"

	// Collect linked peers before deletion (for cascade and response).
	var linkedIDs []string
	if revoke || cascade {
		if linked, err := s.db.GetLinkedPeers(id); err == nil {
			for _, lp := range linked {
				linkedIDs = append(linkedIDs, lp.ID)
			}
		}
	}

	var err error
	if hard {
		err = s.db.HardDeletePeer(id)
	} else {
		err = s.db.DeletePeer(id)
	}
	if err != nil {
		writeInternalError(w, err, "DeletePeer")
		return
	}
	if hard {
		s.forgetSecureDeviceState(id)
	}
	if revoke && !hard {
		if err := s.db.BanPeer(id, "revoked via panel"); err != nil {
			writeInternalError(w, err, "RevokePeer")
			return
		}
	}

	// Remove from memory (closes TCP/WS connections — Phase 3.9).
	s.peers.Remove(id)
	s.revokeBetterRdpAccess(id)

	// Revocation: add device ID to blocklist to prevent re-registration.
	if revoke && s.blocklist != nil {
		s.blocklist.BlockID(id, "revoked via panel")
	}

	// CDAP revocation: send revoke message and disconnect CDAP device.
	if revoke && s.cdapGw != nil {
		if err := s.cdapGw.SendRevoke(r.Context(), id, "revoked via panel"); err != nil {
			// Not an error — device may not be CDAP-connected
			_ = err
		}
	}

	// Cascade: revoke linked devices (e.g., paired mobile→desktop).
	var cascadedIDs []string
	if cascade && len(linkedIDs) > 0 {
		for _, lid := range linkedIDs {
			if hard {
				if err := s.db.HardDeletePeer(lid); err == nil {
					s.forgetSecureDeviceState(lid)
				}
			} else {
				s.db.DeletePeer(lid)
				if revoke {
					s.db.BanPeer(lid, "revoked via cascade")
				}
			}
			s.peers.Remove(lid)
			s.revokeBetterRdpAccess(lid)
			if revoke && s.blocklist != nil {
				s.blocklist.BlockID(lid, "revoked via cascade")
			}
			if revoke && s.cdapGw != nil {
				s.cdapGw.SendRevoke(r.Context(), lid, "revoked via cascade")
			}
			cascadedIDs = append(cascadedIDs, lid)
		}
	}

	// Publish event.
	if s.eventBus != nil {
		action := eventsModule.EventPeerDeleted
		if revoke {
			action = eventsModule.EventPeerRevoked
		}
		s.eventBus.Publish(eventsModule.Event{
			Type: action,
			Data: map[string]string{
				"id":      id,
				"hard":    fmt.Sprintf("%v", hard),
				"revoke":  fmt.Sprintf("%v", revoke),
				"cascade": fmt.Sprintf("%v", cascadedIDs),
			},
		})
	}

	// Audit log.
	if s.auditLog != nil {
		action := audit.ActionPeerDeleted
		if revoke {
			action = audit.ActionPeerRevoked
		}
		details := map[string]string{
			"hard":    fmt.Sprintf("%v", hard),
			"revoke":  fmt.Sprintf("%v", revoke),
			"cascade": fmt.Sprintf("%v", cascade),
		}
		if len(cascadedIDs) > 0 {
			details["cascaded_ids"] = fmt.Sprintf("%v", cascadedIDs)
		}
		s.auditLog.Log(action, s.remoteIP(r), id, details)
	}

	resp := map[string]interface{}{
		"status":  "deleted",
		"id":      id,
		"revoked": revoke,
	}
	if len(cascadedIDs) > 0 {
		resp["cascaded"] = cascadedIDs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleBanPeer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	var body struct {
		Reason string `json:"reason"`
	}
	json.NewDecoder(r.Body).Decode(&body)

	if err := s.db.BanPeer(id, body.Reason); err != nil {
		writeInternalError(w, err, "BanPeer")
		return
	}

	// Remove peer from in-memory map to force immediate disconnect.
	// The peer will be rejected on next RegisterPeer/RegisterPk attempt.
	s.peers.Remove(id)
	betterRdpHubState.revokeDevice(id)

	// Also update database status to OFFLINE since the peer is now banned
	s.db.UpdatePeerStatus(id, "OFFLINE", "", "admin")

	// Hybrid builds (package 5): a banned client must not keep working with a
	// stale enrollment token. Bump the server-wide epoch so active system tokens
	// stamped with an older epoch stop validating. Best effort: the ban itself
	// already stands even if the epoch bump fails.
	var tokenEpoch int64
	if store, ok := s.db.(db.ClientBuildStore); ok {
		if epoch, err := store.BumpClientTokenEpoch("peer_ban:"+id, body.Reason); err != nil {
			log.Printf("[api] client token epoch bump after ban %s failed: %v", id, err)
		} else {
			tokenEpoch = epoch
		}
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerBanned, s.remoteIP(r), id, map[string]string{"reason": body.Reason})
		if tokenEpoch > 0 {
			s.auditLog.Log(audit.ActionClientTokenRefreshed, s.remoteIP(r), id, map[string]string{
				"bumped_by": "peer_ban:" + id,
				"epoch":     strconv.FormatInt(tokenEpoch, 10),
			})
		}
	}

	resp := map[string]any{"status": "banned", "id": id}
	if tokenEpoch > 0 {
		resp["token_epoch"] = tokenEpoch
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUnbanPeer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	peerRow, _ := s.db.GetPeer(id)
	enrollmentRejectBan := peerRow != nil && peerRow.BanReason == enrollmentRejectBanReason

	// Enrollment Reject & Ban created an audit-only peer. Unban must remove it
	// so managed mode re-queues for approval instead of treating the ID as enrolled (#351).
	if enrollmentRejectBan {
		s.clearEnrollmentRejectionState(id)
		if err := s.removeEnrollmentRejectAuditPeer(id); err != nil {
			writeInternalError(w, err, "removeEnrollmentRejectAuditPeer")
			return
		}
		if s.auditLog != nil {
			s.auditLog.Log(audit.ActionPeerUnbanned, s.remoteIP(r), id, map[string]string{
				"peer_removed": "true",
				"reason":       enrollmentRejectBanReason,
			})
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "unbanned", "id": id, "peer_removed": "true"})
		return
	}

	if err := s.db.UnbanPeer(id); err != nil {
		writeInternalError(w, err, "UnbanPeer")
		return
	}

	entry := s.peers.Get(id)
	if entry != nil {
		entry.Banned = false
	}

	// Also clear enrollment rejection lock so the device can re-queue (#351).
	s.clearEnrollmentRejectionState(id)

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerUnbanned, s.remoteIP(r), id, nil)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "unbanned", "id": id})
}

// handleRestorePeer clears the soft_deleted flag on a previously deleted peer.
// SECURITY (GHSA-3v82-3gf8-fxx8): This is the ONLY supported path for bringing
// a deleted device back. UpsertPeer no longer restores rows implicitly.
func (s *Server) handleRestorePeer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	deleted, err := s.db.IsPeerSoftDeleted(id)
	if err != nil {
		writeInternalError(w, err, "IsPeerSoftDeleted")
		return
	}
	if !deleted {
		live, gerr := s.db.GetPeer(id)
		if gerr != nil {
			writeInternalError(w, gerr, "GetPeer")
			return
		}
		if live == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "peer not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "already_active", "id": id})
		return
	}

	if err := s.db.RestorePeer(id); err != nil {
		writeInternalError(w, err, "RestorePeer")
		return
	}

	if err := s.db.UnbanPeer(id); err != nil {
		log.Printf("[api] handleRestorePeer: UnbanPeer failed for %s: %v", id, err)
	}
	if s.blocklist != nil {
		s.blocklist.UnblockID(id)
		if store, ok := s.scalingClusterStore(); ok {
			if _, err := store.DeleteBlocklistEntry(id); err != nil {
				log.Printf("[api] handleRestorePeer: shared blocklist delete failed for %s: %v", id, err)
			}
		}
		s.publishBlocklistChanged(id)
	}

	if s.eventBus != nil {
		s.eventBus.Publish(eventsModule.Event{
			Type: eventsModule.EventPeerRestored,
			Data: map[string]string{"id": id},
		})
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerRestored, s.remoteIP(r), id, nil)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "restored", "id": id})
}

func (s *Server) handleChangePeerID(w http.ResponseWriter, r *http.Request) {
	oldID := r.PathValue("id")
	if !s.peerOrgScopeCheck(w, r, oldID) {
		return
	}

	var body struct {
		NewID string `json:"new_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.NewID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new_id is required"})
		return
	}

	// Validate new peer ID format (H1: prevent injection of arbitrary IDs)
	if !peerIDRegexp.MatchString(body.NewID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "Invalid peer ID format. Must be 6-16 alphanumeric characters, hyphens, or underscores.",
		})
		return
	}

	targetState, err := s.db.GetPeerIDState(body.NewID)
	if err != nil {
		writeInternalError(w, err, "GetPeerIDState")
		return
	}
	switch targetState {
	case db.PeerIDActive:
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Device ID already exists"})
		return
	case db.PeerIDSoftDeleted:
		writeJSON(w, http.StatusConflict, map[string]string{"error": "This ID belongs to a deleted device. Restore or permanently delete that device before reusing the ID."})
		return
	}

	if err := s.db.ChangePeerID(oldID, body.NewID, "panel"); err != nil {
		if errors.Is(err, db.ErrPeerIDExists) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Device ID already exists"})
			return
		}
		if errors.Is(err, db.ErrPeerIDSoftDeleted) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "This ID belongs to a deleted device. Restore or permanently delete that device before reusing the ID."})
			return
		}
		if errors.Is(err, db.ErrPeerNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "peer not found"})
			return
		}
		// Log the actual error but return a generic message to prevent leakage
		log.Printf("[API] ChangePeerID %s -> %s: %v", oldID, body.NewID, err)
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Failed to change peer ID (ID conflict or not found)"})
		return
	}

	// Preserve a live TCP/WSS registration while changing its map key.
	s.peers.Rename(oldID, body.NewID)

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerIDChanged, s.remoteIP(r), oldID, map[string]string{"new_id": body.NewID})
	}

	if s.eventBus != nil {
		s.eventBus.Publish(eventsModule.Event{
			Type: eventsModule.EventPeerIDChanged,
			Data: map[string]string{
				"old_id": oldID,
				"new_id": body.NewID,
				"source": "panel",
			},
		})
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status": "changed",
		"old_id": oldID,
		"new_id": body.NewID,
	})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")

	// M6: Validate config key name to prevent arbitrary key injection
	if !configKeyRegexp.MatchString(key) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "Invalid config key. Must be 1-64 alphanumeric characters, underscores, hyphens, or dots.",
		})
		return
	}

	// Private key material is never exposed through the API, regardless of role.
	if config.IsProtectedSecret(key) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "This setting holds private key material and cannot be read through the API",
		})
		return
	}

	val, err := s.db.GetConfig(key)
	if err != nil {
		writeInternalError(w, err, "GetConfig")
		return
	}
	response := map[string]any{"key": key, "value": val}
	// The legacy route keeps serving unknown keys verbatim; catalogued secrets
	// are masked so a config read cannot leak them to a console session.
	if config.SettingSensitive(key) && val != "" {
		response["value"] = config.SensitiveMask
		response["masked"] = true
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleSetConfig(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	key := r.PathValue("key")

	// M6: Validate config key name to prevent arbitrary key injection
	if !configKeyRegexp.MatchString(key) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "Invalid config key. Must be 1-64 alphanumeric characters, underscores, hyphens, or dots.",
		})
		return
	}

	// Private key material can never be overwritten through the API.
	if config.IsProtectedSecret(key) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "This setting holds private key material and cannot be written through the API",
		})
		return
	}

	var body struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	def, catalogued := config.LookupSetting(key)
	if !catalogued {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "Unknown config key; it must exist in the settings catalog",
		})
		return
	}
	if !config.SettingSettable(def) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "This setting is read-only through the API",
		})
		return
	}
	if config.IsSensitiveMask(body.Value) {
		// The client echoed the mask from a GET; keep the stored secret.
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "key": key, "unchanged": true})
		return
	}
	if err := s.db.SetConfig(key, body.Value); err != nil {
		writeInternalError(w, err, "SetConfig")
		return
	}

	if s.auditLog != nil {
		logValue := body.Value
		if def.Sensitive || def.HideValue {
			logValue = "[redacted]"
		}
		s.auditLog.Log(audit.ActionConfigChanged, s.remoteIP(r), key, map[string]string{"value": logValue})
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "key": key})
}

// --- New Phase 4 Handlers ---

// handleStatusSummary returns aggregate device status counts.
// GET /api/peers/status/summary
func (s *Server) handleStatusSummary(w http.ResponseWriter, r *http.Request) {
	stats := s.peers.GetStats(config.DegradedThreshold, config.CriticalThreshold)
	writeJSON(w, http.StatusOK, stats)
}

// handleOnlinePeers returns detailed snapshots of all currently online peers.
// GET /api/peers/online
func (s *Server) handleOnlinePeers(w http.ResponseWriter, r *http.Request) {
	snapshots := s.peers.GetAllSnapshots(config.DegradedThreshold, config.CriticalThreshold)
	writeJSON(w, http.StatusOK, map[string]any{
		"count": len(snapshots),
		"peers": snapshots,
	})
}

// handlePeerStatus returns detailed live status for a specific peer.
// GET /api/peers/{id}/status
func (s *Server) handlePeerStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	snap, ok := s.peers.GetSnapshot(id, config.DegradedThreshold, config.CriticalThreshold)
	if !ok {
		// Not in memory — check database for historical data
		dbPeer, err := s.db.GetPeer(id)
		if err != nil {
			writeInternalError(w, err, "GetPeer (status)")
			return
		}
		if dbPeer == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Peer not found"})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"id":          id,
			"status":      peer.StatusOffline,
			"in_memory":   false,
			"db_status":   dbPeer.Status,
			"last_online": dbPeer.LastOnline,
			"hostname":    dbPeer.Hostname,
			"os":          dbPeer.OS,
			"version":     dbPeer.Version,
		})
		return
	}

	// Peer is in memory — return full live snapshot
	writeJSON(w, http.StatusOK, map[string]any{
		"in_memory": true,
		"snapshot":  snap,
	})
}

// handlePeerAvailability returns server-observed status transitions for one local day.
// GET /api/peers/{id}/availability?day=YYYY-MM-DD&tz_offset=<js getTimezoneOffset()>
func (s *Server) handlePeerAvailability(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || !peerIDRegexp.MatchString(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid peer ID"})
		return
	}
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	enabled := s.db.IsAvailabilityHistoryEnabled()
	retention := s.db.AvailabilityHistoryRetentionDays()
	day := r.URL.Query().Get("day")
	if day == "" {
		day = time.Now().UTC().Format("2006-01-02")
	}
	tzOffset := 0
	if raw := r.URL.Query().Get("tz_offset"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			tzOffset = parsed
		}
	}

	from, to, err := db.LocalDayBounds(day, tzOffset)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid day; expected YYYY-MM-DD"})
		return
	}

	events := []*db.PeerAvailabilityEvent{}
	if enabled {
		events, err = s.db.GetPeerAvailabilityEvents(id, from, to)
		if err != nil {
			writeInternalError(w, err, "GetPeerAvailabilityEvents")
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"peer_id":        id,
		"enabled":        enabled,
		"retention_days": retention,
		"day":            day,
		"tz_offset":      tzOffset,
		"from":           from.UTC().Format(time.RFC3339),
		"to":             to.UTC().Format(time.RFC3339),
		"count":          len(events),
		"events":         events,
	})
}

// handlePeerConnectionSessions returns server-observed remote-control sessions.
// GET /api/peers/{id}/connection-sessions?limit=50
func (s *Server) handlePeerConnectionSessions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || !peerIDRegexp.MatchString(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid peer ID"})
		return
	}
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 && parsed <= 500 {
			limit = parsed
		}
	}

	sessions, err := s.db.ListPeerConnectionSessions(id, limit)
	if err != nil {
		writeInternalError(w, err, "ListPeerConnectionSessions")
		return
	}
	if sessions == nil {
		sessions = []*db.PeerConnectionSession{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"peer_id":  id,
		"count":    len(sessions),
		"sessions": sessions,
	})
}

// handlePeerMetrics returns historical metrics (CPU, memory, disk) for a peer.
// GET /api/peers/{id}/metrics?limit=100
func (s *Server) handlePeerMetrics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" || !peerIDRegexp.MatchString(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid peer ID"})
		return
	}
	if !s.peerOrgScopeCheck(w, r, id) {
		return
	}

	// Parse optional limit param (default 100, max 1000)
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 && parsed <= 1000 {
			limit = parsed
		}
	}

	metrics, err := s.db.GetPeerMetrics(id, limit)
	if err != nil {
		writeInternalError(w, err, "GetPeerMetrics")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"peer_id": id,
		"count":   len(metrics),
		"metrics": metrics,
	})
}

func (s *Server) publishBlocklistChanged(value string) {
	if store, ok := s.scalingClusterStore(); ok {
		if _, err := store.AppendClusterEvent(s.clusterLocalID, "blocklist_changed", value); err != nil {
			log.Printf("[api] blocklist change broadcast failed: %v", err)
		}
	}
}

// handleListBlocklist returns all blocklist entries.
// GET /api/blocklist
func (s *Server) handleListBlocklist(w http.ResponseWriter, r *http.Request) {
	if s.blocklist == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false,
			"entries": []any{},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true,
		"count":   s.blocklist.Count(),
		"entries": s.blocklist.List(),
	})
}

// handleAddBlocklist adds an entry to the blocklist.
// POST /api/blocklist
func (s *Server) handleAddBlocklist(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	if s.blocklist == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Blocklist not enabled",
		})
		return
	}

	var body struct {
		Value  string `json:"value"`
		Type   string `json:"type"` // "ip", "id", or "cidr"
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Value == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "value is required"})
		return
	}

	switch body.Type {
	case "ip", "id":
	case "cidr":
		if _, _, err := net.ParseCIDR(body.Value); err != nil {
			log.Printf("[API] Invalid CIDR %s: %v", body.Value, err)
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid CIDR notation"})
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "type must be ip, id, or cidr"})
		return
	}

	if store, ok := s.scalingClusterStore(); ok {
		if err := store.UpsertBlocklistEntry(&db.ClusterBlocklistEntry{
			Value:     body.Value,
			Type:      body.Type,
			Reason:    body.Reason,
			CreatedBy: getUsernameFromCtx(r),
			CreatedAt: time.Now().UTC(),
		}); err != nil {
			writeInternalError(w, err, "UpsertBlocklistEntry")
			return
		}
	}

	switch body.Type {
	case "ip":
		s.blocklist.BlockIP(body.Value, body.Reason)
	case "id":
		s.blocklist.BlockID(body.Value, body.Reason)
	case "cidr":
		if err := s.blocklist.BlockCIDR(body.Value, body.Reason); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid CIDR notation"})
			return
		}
	}
	s.publishBlocklistChanged(body.Value)

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionBlocklistAdd, s.remoteIP(r), body.Value, map[string]string{
			"type": body.Type, "reason": body.Reason,
		})
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "blocked", "value": body.Value})
}

// handleRemoveBlocklist removes an entry from the blocklist.
// DELETE /api/blocklist/{entry}
func (s *Server) handleRemoveBlocklist(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	entry := r.PathValue("entry")
	if s.blocklist == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Blocklist not enabled",
		})
		return
	}

	removed := s.blocklist.UnblockIP(entry) || s.blocklist.UnblockID(entry) || s.blocklist.UnblockCIDR(entry)
	if store, ok := s.scalingClusterStore(); ok {
		deleted, err := store.DeleteBlocklistEntry(entry)
		if err != nil {
			writeInternalError(w, err, "DeleteBlocklistEntry")
			return
		}
		if deleted {
			removed = true
		}
	}
	if !removed {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Entry not found"})
		return
	}
	s.publishBlocklistChanged(entry)

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionBlocklistRemove, s.remoteIP(r), entry, nil)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "unblocked", "entry": entry})
}

// --- Helpers ---

var startTime = time.Now()

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// writeInternalError logs the actual error internally and returns a generic
// "Internal server error" message to the client. This prevents leaking
// sensitive implementation details (file paths, SQL queries, stack traces).
func writeInternalError(w http.ResponseWriter, err error, action string) {
	log.Printf("[API] %s failed: %v", action, err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal server error"})
}

// remoteIP extracts the client IP from a request.
// When TrustProxy is enabled and the direct peer is in TRUSTED_PROXIES,
// respects X-Forwarded-For and X-Real-IP headers. Otherwise uses RemoteAddr.
func (s *Server) remoteIP(r *http.Request) string {
	if s.cfg != nil && s.cfg.ShouldHonorForwardedHeaders(r.RemoteAddr) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			// Use the first (leftmost) IP — the original client
			client := strings.TrimSpace(xff)
			if idx := strings.Index(client, ","); idx != -1 {
				client = strings.TrimSpace(client[:idx])
			}
			// Strip optional :port and reject non-IP / port 0.
			if host, port, err := net.SplitHostPort(client); err == nil {
				if port != "0" {
					if ip := net.ParseIP(host); ip != nil {
						return ip.String()
					}
				}
			} else if ip := net.ParseIP(client); ip != nil {
				return ip.String()
			}
		}
		if xri := r.Header.Get("X-Real-IP"); xri != "" {
			client := strings.TrimSpace(xri)
			if host, port, err := net.SplitHostPort(client); err == nil {
				if port != "0" {
					if ip := net.ParseIP(host); ip != nil {
						return ip.String()
					}
				}
			} else if ip := net.ParseIP(client); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// --- Tags Handlers ---

// handleSetPeerTags updates tags for a peer.
// PUT /api/peers/{id}/tags
// Accepts either { "tags": "tag1,tag2" } (string) or { "tags": ["tag1","tag2"] } (array).
func (s *Server) handleSetPeerTags(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var raw json.RawMessage
	var wrapper struct {
		Tags json.RawMessage `json:"tags"`
	}
	if err := json.NewDecoder(r.Body).Decode(&wrapper); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	raw = wrapper.Tags

	// Determine if tags is a string or an array
	var tagsStr string
	if len(raw) > 0 && raw[0] == '"' {
		// JSON string
		if err := json.Unmarshal(raw, &tagsStr); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid tags value"})
			return
		}
	} else if len(raw) > 0 && raw[0] == '[' {
		// JSON array
		var arr []string
		if err := json.Unmarshal(raw, &arr); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid tags array"})
			return
		}
		tagsStr = strings.Join(arr, ",")
	} else if len(raw) == 0 || string(raw) == "null" {
		tagsStr = ""
	} else {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Tags must be a string or array"})
		return
	}

	if err := s.db.UpdatePeerTags(id, tagsStr); err != nil {
		writeInternalError(w, err, "UpdatePeerTags")
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerTagsUpdated, s.remoteIP(r), id, map[string]string{"tags": tagsStr})
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "updated", "id": id, "tags": tagsStr})
}

// handlePeersByTag returns peers matching a tag.
// GET /api/peers/by-tag/{tag}
func (s *Server) handlePeersByTag(w http.ResponseWriter, r *http.Request) {
	tag := r.PathValue("tag")
	peers, err := s.db.ListPeersByTag(tag)
	if err != nil {
		writeInternalError(w, err, "ListPeersByTag")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tag":   tag,
		"count": len(peers),
		"peers": peers,
	})
}

// --- Audit Handler ---

// handleAuditEvents returns recent audit events.
// GET /api/audit/events?limit=50&action=peer_banned
func (s *Server) handleAuditEvents(w http.ResponseWriter, r *http.Request) {
	if s.auditLog == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": false,
			"events":  []any{},
		})
		return
	}

	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := fmt.Sscanf(v, "%d", &limit); err != nil || n != 1 {
			limit = 50
		}
	}
	if limit > 1000 {
		limit = 1000
	}

	action := r.URL.Query().Get("action")
	var events []audit.Event
	if action != "" {
		events = s.auditLog.RecentByAction(audit.Action(action), limit)
	} else {
		events = s.auditLog.Recent(limit)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true,
		"total":   s.auditLog.Total(),
		"count":   len(events),
		"events":  events,
	})
}

// --- Metrics Handler ---

// handleMetrics serves Prometheus text exposition format metrics.
// GET /metrics
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.metrics == nil {
		http.Error(w, "metrics not available", http.StatusServiceUnavailable)
		return
	}

	// Refresh gauge values from current state
	if s.peers != nil {
		peerStats := s.peers.GetStats(config.DegradedThreshold, config.CriticalThreshold)
		snap := s.peers.GetAllSnapshots(
			config.DegradedThreshold,
			config.CriticalThreshold,
		)
		var online, degraded, critical, offline int64
		for _, p := range snap {
			switch p.Status {
			case peer.StatusOnline:
				online++
			case peer.StatusDegraded:
				degraded++
			case peer.StatusCritical:
				critical++
			default:
				offline++
			}
		}
		s.metrics.PeersTotal.Store(int64(len(snap)))
		s.metrics.PeersOnline.Store(online)
		s.metrics.PeersDegraded.Store(degraded)
		s.metrics.PeersCritical.Store(critical)
		s.metrics.PeersOffline.Store(offline)
		s.metrics.PeersUDP.Store(int64(peerStats.UDP))
		s.metrics.PeersTCP.Store(int64(peerStats.TCP))
		s.metrics.PeersWS.Store(int64(peerStats.WS))
	}

	if s.relay != nil {
		s.metrics.RelayActiveSessions.Store(s.relay.ActiveSessions.Load())
		s.metrics.TotalRelaySessions.Store(s.relay.TotalRelayed.Load())
	}

	if s.billing != nil {
		s.metrics.BillingPendingRelays.Store(int64(s.billing.PendingRelayCount()))
	}

	if s.blocklist != nil {
		s.metrics.BlocklistCount.Store(int64(s.blocklist.Count()))
	}

	if s.eventBus != nil {
		s.metrics.EventSubscribers.Store(int64(s.eventBus.Count()))
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	s.metrics.WritePrometheus(w)
}

// --- WebSocket Events Handler ---

// handleWSEvents upgrades the HTTP connection to WebSocket and streams events.
// GET /api/ws/events?filter=peer_online
func (s *Server) handleWSEvents(w http.ResponseWriter, r *http.Request) {
	if s.eventBus == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "Event bus not available",
		})
		return
	}

	acceptOpts := &websocket.AcceptOptions{}
	if origins := s.cfg.GetAPIAllowedWSOrigins(); len(origins) > 0 {
		acceptOpts.OriginPatterns = origins
	}

	conn, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		log.Printf("[api] WebSocket upgrade failed: %v", err)
		return
	}
	defer conn.CloseNow()

	filter := eventsModule.EventType(r.URL.Query().Get("filter"))
	sub := s.eventBus.Subscribe(filter)
	defer s.eventBus.Unsubscribe(sub)

	ctx := r.Context()
	log.Printf("[api] WebSocket events client connected (filter=%q)", filter)

	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "server closing")
			return
		case evt, ok := <-sub.Ch:
			if !ok {
				conn.Close(websocket.StatusNormalClosure, "unsubscribed")
				return
			}
			data := eventsModule.MarshalEvent(evt)
			if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
				log.Printf("[api] WebSocket write error: %v", err)
				return
			}
		}
	}
}

// POST /api/peers/{id}/wol — Send Wake-on-LAN magic packet (Phase 44)
func (s *Server) handleWakeOnLan(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, `{"error":"missing peer id"}`, http.StatusBadRequest)
		return
	}

	peer, err := s.db.GetPeer(id)
	if err != nil || peer == nil {
		http.Error(w, `{"error":"peer not found"}`, http.StatusNotFound)
		return
	}

	// Try to get MAC from request body (operator may provide it)
	var body struct {
		MAC string `json:"mac"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	mac := body.MAC
	if mac == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"success": false,
			"error":   "MAC address required. Provide {\"mac\": \"AA:BB:CC:DD:EE:FF\"} in request body.",
		})
		return
	}

	if err := sendWOLPacket(mac); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"success": false,
			"error":   fmt.Sprintf("Failed to send WOL packet: %v", err),
		})
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerUpdated, s.remoteIP(r), id, map[string]string{"action": "wol", "mac": mac})
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "mac": mac})
}

// sendWOLPacket sends a Wake-on-LAN magic packet to the given MAC address.
func sendWOLPacket(macStr string) error {
	mac, err := net.ParseMAC(macStr)
	if err != nil {
		return fmt.Errorf("invalid MAC address %q: %w", macStr, err)
	}

	// Build magic packet: 6 bytes of 0xFF + 16 repetitions of MAC address
	var packet [102]byte
	for i := 0; i < 6; i++ {
		packet[i] = 0xFF
	}
	for i := 0; i < 16; i++ {
		copy(packet[6+i*6:], mac)
	}

	// Send via UDP broadcast
	addr, err := net.ResolveUDPAddr("udp4", "255.255.255.255:9")
	if err != nil {
		return err
	}
	conn, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return err
	}
	defer conn.Close()

	_, err = conn.Write(packet[:])
	return err
}

// ============================================================
// Access Policy Handlers (Unattended Access Management)
// ============================================================

func (s *Server) handleGetAccessPolicy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "peer ID required"})
		return
	}

	policy, err := s.db.GetAccessPolicy(id)
	if err != nil {
		// No policy = defaults (all disabled)
		writeJSON(w, http.StatusOK, map[string]any{
			"peer_id":             id,
			"unattended_enabled":  false,
			"password_set":        false,
			"schedule_enabled":    false,
			"schedule_days":       "",
			"schedule_start_time": "",
			"schedule_end_time":   "",
			"schedule_timezone":   "",
			"allowed_operators":   "",
			"updated_at":          "",
			"updated_by":          "",
		})
		return
	}

	writeJSON(w, http.StatusOK, policy)
}

func (s *Server) handleSaveAccessPolicy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "peer ID required"})
		return
	}

	var body struct {
		UnattendedEnabled bool   `json:"unattended_enabled"`
		Password          string `json:"password,omitempty"`       // Plain text — will be hashed
		ClearPassword     bool   `json:"clear_password,omitempty"` // If true, remove password
		ScheduleEnabled   bool   `json:"schedule_enabled"`
		ScheduleDays      string `json:"schedule_days"`
		ScheduleStartTime string `json:"schedule_start_time"`
		ScheduleEndTime   string `json:"schedule_end_time"`
		ScheduleTimezone  string `json:"schedule_timezone"`
		AllowedOperators  string `json:"allowed_operators"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body"})
		return
	}

	// Validate schedule time format (HH:MM)
	timeRe := regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	if body.ScheduleEnabled {
		if body.ScheduleStartTime != "" && !timeRe.MatchString(body.ScheduleStartTime) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid schedule_start_time format (HH:MM)"})
			return
		}
		if body.ScheduleEndTime != "" && !timeRe.MatchString(body.ScheduleEndTime) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid schedule_end_time format (HH:MM)"})
			return
		}
	}

	// Validate schedule days
	validDays := map[string]bool{"mon": true, "tue": true, "wed": true, "thu": true, "fri": true, "sat": true, "sun": true}
	if body.ScheduleDays != "" {
		for _, d := range strings.Split(body.ScheduleDays, ",") {
			if !validDays[strings.TrimSpace(strings.ToLower(d))] {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid day in schedule_days: " + d})
				return
			}
		}
	}

	policy := &db.AccessPolicy{
		PeerID:            id,
		UnattendedEnabled: body.UnattendedEnabled,
		ScheduleEnabled:   body.ScheduleEnabled,
		ScheduleDays:      body.ScheduleDays,
		ScheduleStartTime: body.ScheduleStartTime,
		ScheduleEndTime:   body.ScheduleEndTime,
		ScheduleTimezone:  body.ScheduleTimezone,
		AllowedOperators:  body.AllowedOperators,
		UpdatedBy:         s.remoteIP(r),
	}

	// Hash password if provided
	if body.Password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to hash password"})
			return
		}
		policy.PasswordHash = string(hash)
	} else if body.ClearPassword {
		policy.PasswordHash = "CLEAR"
	}
	// If PasswordHash is empty string, SaveAccessPolicy preserves existing hash

	if err := s.db.SaveAccessPolicy(policy); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to save access policy"})
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerUpdated, s.remoteIP(r), id, map[string]string{
			"action":     "access_policy_updated",
			"unattended": fmt.Sprintf("%v", body.UnattendedEnabled),
			"schedule":   fmt.Sprintf("%v", body.ScheduleEnabled),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleDeleteAccessPolicy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "peer ID required"})
		return
	}

	if err := s.db.DeleteAccessPolicy(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to delete access policy"})
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPeerUpdated, s.remoteIP(r), id, map[string]string{
			"action": "access_policy_deleted",
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
