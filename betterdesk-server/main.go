// BetterDesk Server — Clean-room RustDesk-compatible signal + relay server
// Single binary replacing both hbbs and hbbr
package main

import (
	"context"
	cryptoRand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	osSignal "os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/unitronix/betterdesk-server/admin"
	"github.com/unitronix/betterdesk-server/api"
	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/billing"
	"github.com/unitronix/betterdesk-server/cdap"
	"github.com/unitronix/betterdesk-server/clientbuild"
	"github.com/unitronix/betterdesk-server/clientpanel"
	"github.com/unitronix/betterdesk-server/cluster"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto"
	"github.com/unitronix/betterdesk-server/crypto/configvault"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/internal/migrate"
	"github.com/unitronix/betterdesk-server/internal/productversion"
	"github.com/unitronix/betterdesk-server/logging"
	"github.com/unitronix/betterdesk-server/meshcentral"
	"github.com/unitronix/betterdesk-server/metrics"
	"github.com/unitronix/betterdesk-server/plugins"
	"github.com/unitronix/betterdesk-server/ratelimit"
	"github.com/unitronix/betterdesk-server/relay"
	"github.com/unitronix/betterdesk-server/reload"
	"github.com/unitronix/betterdesk-server/security"
	sigServer "github.com/unitronix/betterdesk-server/signal"
	"github.com/unitronix/betterdesk-server/timesync"
	"github.com/unitronix/betterdesk-server/web"
	"github.com/unitronix/betterdesk-server/webhooks"
)

var (
	Version   = "dev"
	BuildDate = "unknown"

	runSQLiteAuthConsolidation               bool
	sqliteAuthConsolidationDryRun            bool
	sqliteAuthConsolidationBackupDir         string
	sqliteAuthConsolidationPreferTargetCreds bool
	sqliteAuthConsolidationRollback          string

	ensureConsoleAdmin bool

	migrateToPostgres bool
	migrateTargetDB   string
	migrateSourceDB   string
	migrateDryRun     bool
	migrateBackupDir  string

	runEncryptConfig      bool
	runDecryptConfig      bool
	runRotateConfigKey    bool
	configCryptoDryRun    bool
	configCryptoBackupDir string

	clusterInit              bool
	clusterJoin              bool
	clusterJoinToken         bool
	clusterStatus            bool
	clusterVerify            bool
	clusterRepairKind        string
	clusterSetNameID         string
	clusterForgetID          string
	clusterPending           bool
	clusterApproveID         string
	clusterRejectID          string
	clusterRevokeID          string
	clusterPromoteID         string
	clusterSetRoleID         string
	clusterSetCapabilityID   string
	clusterAudit             bool
	clusterJSON              bool
	clusterForce             bool
	clusterJoinTokenValue    string
	clusterReason            string
	clusterActor             string
	clusterTokenTTL          int
	clusterAuditLimit        int
	clusterRotateCredentials bool
)

type persistedTimeSyncConfig struct {
	NTPServers         string `json:"ntp_servers"`
	MaxSkewMS          int    `json:"max_skew_ms"`
	RequireSyncedClock bool   `json:"require_synced_clock"`
	TrustOSNTP         bool   `json:"trust_os_ntp"`
	BillingTimezone    string `json:"billing_timezone"`
}

func applyPersistedTimeSyncConfig(cfg *config.Config, database db.Database) {
	raw, err := database.GetConfig(timesync.PersistedConfigKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return
	}

	var persisted persistedTimeSyncConfig
	if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
		log.Printf("WARN: Ignoring invalid persisted time-sync configuration: %v", err)
		return
	}
	if strings.TrimSpace(persisted.NTPServers) == "" || persisted.MaxSkewMS <= 0 || persisted.MaxSkewMS > 600000 {
		log.Printf("WARN: Ignoring invalid persisted time-sync configuration values")
		return
	}

	cfg.NTPServers = persisted.NTPServers
	cfg.BillingMaxClockSkewMS = persisted.MaxSkewMS
	cfg.BillingRequireSyncedClock = persisted.RequireSyncedClock
	cfg.BillingTrustOSNTP = persisted.TrustOSNTP
	if tz := strings.TrimSpace(persisted.BillingTimezone); tz != "" {
		if _, err := time.LoadLocation(tz); err == nil {
			cfg.BillingTimezone = tz
		}
	}
	log.Printf("Restored time-sync configuration from DB")
}

func applyPersistedConnectionSettings(cfg *config.Config, database db.Database) {
	raw, err := database.GetConfig(config.PersistedConnectionSettingsKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		log.Printf("WARN: Ignoring invalid persisted connection configuration: %v", err)
		return
	}
	for _, key := range []string{
		"mode",
		"p2p_fallback_ms",
		"same_nat_relay",
		"allow_shared_nat_initiator",
		"logged_in_only_initiator",
		"operator_only_outbound",
	} {
		if _, ok := fields[key]; !ok {
			log.Printf("WARN: Ignoring incomplete persisted connection configuration: missing %s", key)
			return
		}
	}

	var persisted config.ConnectionSettings
	if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
		log.Printf("WARN: Ignoring invalid persisted connection configuration: %v", err)
		return
	}
	if err := persisted.Validate(); err != nil {
		log.Printf("WARN: Ignoring invalid persisted connection configuration values: %v", err)
		return
	}

	cfg.ApplyConnectionSettings(persisted)
	log.Printf("Restored connection strategy configuration from DB: mode=%s fallback=%dms", persisted.Mode, persisted.P2PFallbackMs)
}

func init() {
	if Version == "dev" {
		if v := productversion.Product(); v != "" && v != "dev" {
			Version = v
		}
	}
}

func main() {
	cfg := parseFlags()

	// Configure log format (must be before any log output)
	logCleanup := logging.Setup(cfg.LogFormat, cfg.LogLevel)
	defer logCleanup()

	if sqliteAuthConsolidationRollback != "" {
		if err := db.RollbackSQLiteAuth(cfg.DBPath, sqliteAuthConsolidationRollback); err != nil {
			log.Fatalf("SQLite auth consolidation rollback failed: %v", err)
		}
		log.Printf("SQLite auth consolidation rollback completed")
		return
	}
	if runSQLiteAuthConsolidation {
		report, err := db.ConsolidateSQLiteAuth(db.SQLiteAuthConsolidationOptions{
			DBPath:                  cfg.DBPath,
			AuthDBPath:              cfg.AuthDBPath,
			BackupDir:               sqliteAuthConsolidationBackupDir,
			DryRun:                  sqliteAuthConsolidationDryRun,
			PreferTargetCredentials: sqliteAuthConsolidationPreferTargetCreds,
		})
		if err != nil {
			log.Fatalf("SQLite auth consolidation failed: %v", err)
		}
		encoded, err := json.Marshal(report)
		if err != nil {
			log.Fatalf("Encode SQLite auth consolidation report: %v", err)
		}
		fmt.Println(string(encoded))
		return
	}
	if ensureConsoleAdmin {
		os.Exit(runEnsureConsoleAdmin(cfg, os.Stdin, os.Stdout, os.Stderr))
	}
	if runEncryptConfig || runDecryptConfig || runRotateConfigKey {
		os.Exit(runConfigEncryptionCommand(cfg))
	}
	if migrateToPostgres {
		source := migrateSourceDB
		if strings.TrimSpace(source) == "" {
			source = cfg.DBPath
		}
		if migrate.IsPostgresDSN(source) {
			log.Fatal("SQLite -> PostgreSQL migration: source is already a PostgreSQL DSN")
		}
		if !migrate.IsPostgresDSN(migrateTargetDB) {
			log.Fatal("SQLite -> PostgreSQL migration: -target-db must be a postgres:// or postgresql:// DSN")
		}
		report, err := migrate.Run(context.Background(), migrate.Options{
			SourcePath: source,
			TargetDSN:  migrateTargetDB,
			DryRun:     migrateDryRun,
			BackupDir:  migrateBackupDir,
			Log:        log.Printf,
		})
		if err != nil {
			log.Fatalf("SQLite -> PostgreSQL migration failed: %v", err)
		}
		encoded, err := json.Marshal(report)
		if err != nil {
			log.Fatalf("Encode migration report: %v", err)
		}
		fmt.Println(string(encoded))
		if report.Incomplete {
			log.Fatalf("SQLite -> PostgreSQL migration incomplete: %d row(s) failed; the target database is not a full copy", report.TotalFailed)
		}
		return
	}

	if clusterCmd, cmdErr := selectedClusterCommand(); cmdErr != nil {
		fmt.Fprintf(os.Stderr, "cluster: %v\n", cmdErr)
		os.Exit(2)
	} else if clusterCmd.name != "" {
		os.Exit(runClusterCommand(cfg, clusterCmd, os.Stdout, os.Stderr))
	}

	log.Printf("========================================")
	log.Printf("  BetterDesk Server %s", Version)
	log.Printf("  Build: %s", BuildDate)
	log.Printf("========================================")
	log.Printf("  Mode:       %s", cfg.Mode)
	log.Printf("  Signal:     :%d (UDP+TCP)", cfg.SignalPort)
	log.Printf("  NAT Test:   :%d (TCP)", cfg.SignalPort-1)
	log.Printf("  WS Signal:  :%d (WebSocket)", cfg.SignalPort+2)
	log.Printf("  Relay:      :%d (TCP)", cfg.RelayPort)
	log.Printf("  WS Relay:   :%d (WebSocket)", cfg.RelayPort+2)
	if cfg.APITLSEnabled() {
		log.Printf("  API:        :%d (HTTPS)", cfg.APIPort)
	} else {
		log.Printf("  API:        :%d (HTTP)", cfg.APIPort)
	}
	log.Printf("  Database:   %s", config.RedactedDBPath(cfg.DBPath))
	if cfg.SignalTLSEnabled() {
		log.Printf("  TLS Signal: ENABLED (dual-mode: plain+TLS)")
	}
	if cfg.RelayTLSEnabled() {
		log.Printf("  TLS Relay:  ENABLED (dual-mode: plain+TLS)")
	}
	if cfg.APITLSEnabled() {
		log.Printf("  TLS API:    ENABLED")
		log.Printf("  ⚠ WARNING:  TLS on API port breaks Node.js console (HTTP) and RustDesk client connections!")
		log.Printf("              Only enable --tls-api if ALL consumers use HTTPS. See issue #104.")
		log.Printf("              To fix: remove TLS_API=Y from env or -tls-api from flags.")
	}
	if cfg.HasTLSCert() {
		log.Printf("  TLS Cert:   %s", cfg.TLSCertFile)
		// Validate cert files actually exist — a missing file silently disables TLS
		// without any error, which is a common misconfiguration (e.g. typo in path).
		if _, err := os.Stat(cfg.TLSCertFile); os.IsNotExist(err) {
			log.Printf("  ⚠ WARNING:  TLS certificate file NOT FOUND: %s", cfg.TLSCertFile)
			log.Printf("              TLS_SIGNAL and TLS_RELAY will be silently disabled.")
			log.Printf("              Check TLS_CERT env var or --tls-cert flag for typos.")
		}
		if _, err := os.Stat(cfg.TLSKeyFile); os.IsNotExist(err) {
			log.Printf("  ⚠ WARNING:  TLS key file NOT FOUND: %s", cfg.TLSKeyFile)
			log.Printf("              TLS_SIGNAL and TLS_RELAY will be silently disabled.")
			log.Printf("              Check TLS_KEY env var or --tls-key flag for typos.")
		}
	} else if cfg.TLSSignal || cfg.TLSRelay {
		// User set TLS_SIGNAL=Y or TLS_RELAY=Y but forgot to set cert/key paths
		log.Printf("  ⚠ WARNING:  TLS_SIGNAL=%v TLS_RELAY=%v but TLS_CERT/TLS_KEY are not set.", cfg.TLSSignal, cfg.TLSRelay)
		log.Printf("              Signal and relay will run without TLS. Set TLS_CERT and TLS_KEY env vars.")
	}
	log.Printf("========================================")

	// Initialize database
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("Failed to open database: %v", err)
	}
	defer database.Close()

	if err := database.Migrate(); err != nil {
		log.Fatalf("Failed to run migrations: %v", err)
	}
	// Install the configuration codec before anything reads server_config or
	// server_settings. Mode "on" without a usable master key stops the server.
	if err := configureConfigEncryption(cfg, database); err != nil {
		log.Fatalf("Configuration encryption: %v", err)
	}

	var (
		kp              *crypto.KeyPair
		instanceKeyMgr  *instancekeys.Manager
		clusterIdentity *cluster.IdentityResult
		instanceID      string
		opIdentity      *cluster.OpIdentity
	)
	if cfg.ClusterEnabled {
		lower := strings.ToLower(cfg.DBPath)
		if !strings.HasPrefix(lower, "postgres://") && !strings.HasPrefix(lower, "postgresql://") {
			log.Fatalf("CLUSTER_ENABLED requires a PostgreSQL database (DB_URL starting with postgres:// or postgresql://); SQLite is single-instance only")
		}
		masterKey, _, keyErr := resolveMasterKey(cfg, false)
		if keyErr != nil {
			log.Fatalf("CLUSTER_ENABLED requires a usable master key: %v", keyErr)
		}
		prevKeys, err := previousMasterKeys()
		if err != nil {
			log.Fatalf("Cluster identity master keys: %v", err)
		}
		identityCodec := configvault.NewCodec(masterKey, prevKeys...)
		instanceID, err = cluster.ResolveInstanceID(cfg.KeyFile, cfg.InstanceID)
		if err != nil {
			log.Fatalf("Cluster instance id: %v", err)
		}
		// Validate registration state and the operational key before the sealed
		// identity is opened, so pending or revoked instances never materialize
		// cluster key files.
		if store, ok := database.(db.ClusterStore); ok {
			earlyOp, opErr := cluster.EnsureOpIdentity(cfg.KeyFile)
			if opErr != nil {
				log.Fatalf("Cluster operational key: %v", opErr)
			}
			existing, getErr := store.GetServerInstance(instanceID)
			if getErr == nil {
				if existing.Status == db.InstanceStatusRevoked {
					log.Fatalf("Cluster instance %s has been revoked; refusing to start. Re-enroll as a new instance.", instanceID)
				}
				if existing.Status == db.InstanceStatusPending {
					log.Fatalf("Cluster instance %s is pending approval; approve it from the primary instance or CLI before starting.", instanceID)
				}
				if existing.OpPublicKey != "" && existing.OpPublicKey != earlyOp.PublicKey {
					log.Fatalf("Cluster operational key mismatch for instance %s (stored fingerprint %s, local %s); refusing to start.",
						instanceID, cluster.FingerprintPublicKey(existing.OpPublicKey), earlyOp.Fingerprint)
				}
			} else if errors.Is(getErr, db.ErrInstanceNotFound) {
				instances, listErr := store.ListServerInstances()
				if listErr == nil && len(instances) > 0 {
					log.Fatalf("Cluster instance %s is not registered with this database; use the cluster join flow and approve it first.", instanceID)
				}
			} else {
				log.Fatalf("Failed to read cluster instance %s: %v", instanceID, getErr)
			}
		}
		clusterIdentity, err = cluster.EnsureIdentity(cluster.IdentityOptions{
			DB:           database,
			KeyFile:      cfg.KeyFile,
			Codec:        identityCodec,
			APIKeyEnv:    os.Getenv("API_KEY"),
			JWTSecretEnv: cfg.JWTSecret,
			InstanceID:   instanceID,
		})
		if err != nil {
			log.Fatalf("Cluster identity: %v", err)
		}
		kp = clusterIdentity.KeyPair
		instanceKeyMgr = clusterIdentity.Manager
		log.Printf("Server public key: %s", kp.PublicKeyBase64())
		log.Printf("Quick Support profile signing key: %s", clusterIdentity.InstanceKeys.Profile.PublicKeyBase64())
		log.Printf("Quick Support update  signing key: %s", clusterIdentity.InstanceKeys.Update.PublicKeyBase64())
	} else {
		// Load or generate Ed25519 keypair
		var err error
		kp, err = crypto.LoadOrGenerateKeyPair(cfg.KeyFile)
		if err != nil {
			log.Fatalf("Failed to initialize keypair: %v", err)
		}
		log.Printf("Server public key: %s", kp.PublicKeyBase64())
		// Per-instance Quick Support signing keys live beside the server key so they
		// are backed up and permissioned the same way. Pairs are generated on first
		// use; a server that never issues agents does not touch the disk.
		instanceKeyMgr = instancekeys.NewManager(filepath.Dir(cfg.KeyFile))
		if set, keyErr := instanceKeyMgr.Load(); keyErr != nil {
			// Not fatal: agents cannot be built without these, but the server still
			// runs. The endpoint reports 503 and the panel surfaces the reason.
			log.Printf("[warn] Quick Support instance keys unavailable: %v", keyErr)
		} else {
			log.Printf("Quick Support profile signing key: %s", set.Profile.PublicKeyBase64())
			log.Printf("Quick Support update  signing key: %s", set.Update.PublicKeyBase64())
		}
	}
	if instanceID == "" {
		id, idErr := cluster.ResolveInstanceID(cfg.KeyFile, cfg.InstanceID)
		if idErr != nil {
			log.Printf("WARN: instance id unavailable: %v", idErr)
		} else {
			instanceID = id
		}
	}
	if opID, opErr := cluster.EnsureOpIdentity(cfg.KeyFile); opErr != nil {
		if cfg.ClusterEnabled {
			log.Fatalf("Cluster operational key: %v", opErr)
		}
		log.Printf("WARN: instance operational key unavailable: %v", opErr)
	} else {
		opIdentity = opID
	}
	// Defensive: ensure client_sessions exists even if an older binary skipped #242 DDL (#284).
	if err := database.EnsureClientSessionsSchema(); err != nil {
		log.Fatalf("Failed to ensure client_sessions schema: %v", err)
	}
	applyPersistedTimeSyncConfig(cfg, database)
	applyPersistedConnectionSettings(cfg, database)

	if cfg.ClusterEnabled && clusterIdentity != nil {
		// The API key is part of the sealed cluster identity; make sure the
		// scoped api_keys row exists on this node too.
		if err := ensureScopedAPIKey(database, clusterIdentity.APIKey); err != nil {
			log.Printf("WARN: Failed to ensure scoped API key: %v", err)
		} else {
			log.Printf("API key loaded from sealed cluster identity")
		}
	} else {
		// Load API key from .api_key file or API_KEY env var and sync to database.
		// This ensures the Node.js console and Go server share the same API key
		// even when the server is started without the ALL-IN-ONE install script.
		preexistingConsoleKey := consoleBridgeKeyPreexisting(cfg, database)
		loadAPIKey(cfg, database)
		if preexistingConsoleKey {
			rotateConsoleBridgeAPIKeyOnUpgrade(cfg, database)
		}
	}

	// Reset peers to offline on startup. In a cluster only peers owned by dead
	// or stopped instances are reset; a booting instance must never flip devices
	// still served by healthy peers.
	if cfg.ClusterEnabled {
		if store, ok := database.(db.ClusterStore); ok {
			ttl := 3 * cfg.ClusterHeartbeatInterval
			if err := store.ResetPeersOwnedByDeadInstances(ttl); err != nil {
				log.Printf("WARN: Failed to reset peers owned by dead instances: %v", err)
			}
		}
	} else if err := database.SetAllOffline(); err != nil {
		log.Printf("WARN: Failed to reset peers to offline: %v", err)
	}

	log.Printf("Database initialized successfully")

	// Explicit ENROLLMENT_MODE is deployment configuration and wins over a
	// stale value persisted by the panel. Entrypoint-generated defaults are
	// marked non-explicit so the panel remains authoritative there.
	enrollmentSource, enrollmentModeErr := applyEnrollmentMode(cfg, database)
	if enrollmentModeErr != nil {
		log.Printf("WARN: Failed to reconcile enrollment mode: %v", enrollmentModeErr)
	}
	switch enrollmentSource {
	case "environment":
		log.Printf("Enrollment mode from explicit environment: %s", cfg.EnrollmentMode)
	case "database":
		log.Printf("Restored enrollment mode from DB: %s", cfg.EnrollmentMode)
	}
	if cfg.EnrollmentMode != "" && cfg.EnrollmentMode != "open" {
		log.Printf("Enrollment restriction active: mode=%s (new devices need token/approval)", cfg.EnrollmentMode)
	}

	// Initialize security modules
	blocklist := security.NewBlocklist()
	loadBlocklistFromSources(cfg, database, blocklist)

	ipLimiter := ratelimit.NewIPLimiter(
		cfg.SignalRateLimitPerIP,
		config.IPRateLimitWindow,
		config.IPRateLimitCleanup,
	)
	defer ipLimiter.Stop()

	bwLimiter := ratelimit.NewBandwidthLimiter(
		config.DefaultTotalBandwidth,
		config.DefaultSingleBandwidth,
	)

	rateLimitDesc := fmt.Sprintf("%d/min", cfg.SignalRateLimitPerIP)
	if cfg.SignalRateLimitPerIP <= 0 {
		rateLimitDesc = "disabled"
	}
	log.Printf("Security modules initialized (blocklist=%d entries, rate-limit=%s)",
		blocklist.Count(), rateLimitDesc)

	// Initialize JWT manager for API authentication
	jwtSecret := cfg.JWTSecret
	if cfg.ClusterEnabled && clusterIdentity != nil {
		jwtSecret = clusterIdentity.JWTSecret
	} else if jwtSecret == "" {
		// Use a persistent secret from the database so tokens survive restarts.
		// GetOrCreateConfig makes concurrent first boots first-writer-wins.
		generated, genErr := auth.GenerateRandomString(32)
		if genErr != nil {
			log.Fatalf("Failed to generate JWT secret: %v", genErr)
		}
		if store, ok := database.(db.ClusterStore); ok {
			value, created, cfgErr := store.GetOrCreateConfig("jwt_secret", generated)
			if cfgErr != nil {
				log.Fatalf("Failed to load JWT secret: %v", cfgErr)
			}
			jwtSecret = value
			if created {
				log.Printf("Generated and stored new JWT secret")
			}
		} else {
			stored, _ := database.GetConfig("jwt_secret")
			if stored != "" {
				jwtSecret = stored
			} else {
				jwtSecret = generated
				_ = database.SetConfig("jwt_secret", jwtSecret)
				log.Printf("Generated and stored new JWT secret")
			}
		}
	}
	jwtExpiry := cfg.JWTExpiry
	if jwtExpiry <= 0 {
		jwtExpiry = 24
	}
	jwtManager := auth.NewJWTManager(jwtSecret, time.Duration(jwtExpiry)*time.Hour)

	// Create initial admin user if no users exist. The store serializes the
	// check+insert, so two first-booting instances cannot create two admins.
	adminUser := cfg.InitAdminUser
	if adminUser == "" {
		adminUser = "admin"
	}
	adminPass := cfg.InitAdminPass
	adminPasswordGenerated := false
	adminPasswordFromFile := false
	if adminPass == "" {
		dbDir := bootstrapDataDir(cfg)
		if existingPass := readBootstrapAdminPassword(dbDir); existingPass != "" {
			adminPass = existingPass
			adminPasswordFromFile = true
		} else {
			adminPass, _ = auth.GenerateRandomString(16)
			adminPasswordGenerated = true
		}
	}
	adminHash, hashErr := auth.HashPassword(adminPass)
	if hashErr != nil {
		log.Fatalf("Failed to hash initial admin password: %v", hashErr)
	}
	adminCreated := false
	if store, ok := database.(db.ClusterStore); ok {
		adminCreated, err = store.CreateInitialAdminIfAbsent(&db.User{
			Username:     adminUser,
			PasswordHash: adminHash,
			Role:         auth.RoleAdmin,
		})
		if err != nil {
			log.Fatalf("Failed to create initial admin user: %v", err)
		}
	} else {
		userCount, _ := database.UserCount()
		if userCount == 0 {
			err = database.CreateUser(&db.User{
				Username:     adminUser,
				PasswordHash: adminHash,
				Role:         auth.RoleAdmin,
			})
			if err != nil {
				log.Fatalf("Failed to create initial admin user: %v", err)
			}
			adminCreated = true
		}
	}
	if adminCreated {
		log.Printf("========================================")
		log.Printf("  INITIAL ADMIN CREDENTIALS")
		log.Printf("  Username: %s", adminUser)
		if adminPasswordGenerated {
			dbDir := bootstrapDataDir(cfg)
			credsFile, err := writeBootstrapAdminCredentials(dbDir, adminUser, adminPass)
			if err != nil {
				log.Fatalf("Failed to write credentials file: %v", err)
			}
			log.Printf("  Password: written to %s (mode 0600)", credsFile)
		} else if adminPasswordFromFile {
			log.Printf("  Password: loaded from existing bootstrap credentials file")
		} else {
			log.Printf("  Password: *** (user-provided, not logged)")
		}
		log.Printf("  (change this password immediately!)")
		log.Printf("========================================")
	}
	adminPass = ""

	// Initialize per-IP relay connection limiter
	var connLimiter *ratelimit.ConnLimiter
	if cfg.RelayMaxConnsIP > 0 {
		connLimiter = ratelimit.NewConnLimiterFromInt(cfg.RelayMaxConnsIP)
		log.Printf("Relay per-IP connection limit: %d", cfg.RelayMaxConnsIP)
	}
	var sessionLimiter *ratelimit.ConnLimiter
	if cfg.RelayMaxConnsIP > 0 {
		sessionLimiter = ratelimit.NewConnLimiterFromInt(cfg.RelayMaxConnsIP)
		log.Printf("Relay active-session per-IP limit: %d", cfg.RelayMaxConnsIP)
	}

	if cfg.EnrollmentMode == config.EnrollmentModeOpen {
		if !cfg.SignalTLSEnabled() || !cfg.RelayTLSEnabled() {
			log.Printf("  ⛔ ERROR [SECURITY]: ENROLLMENT_MODE=open without TLS_SIGNAL and TLS_RELAY — unsafe for Internet-facing production")
		}
	}

	// Initialize audit logger
	auditLogger := audit.NewLogger(cfg.AuditLogFile)
	defer auditLogger.Close()
	auditLogger.Log(audit.ActionServerStart, "system", "", map[string]string{
		"version": Version, "mode": cfg.Mode,
	})
	if cfg.AuditLogFile != "" {
		log.Printf("Audit logging to %s", cfg.AuditLogFile)
	}

	// Initialize metrics collector
	mc := metrics.NewCollector()
	log.Printf("Prometheus metrics available at /metrics")

	// Initialize config reload handler (SIGHUP on Unix, admin command on Windows)
	reloadHandler := reload.NewHandler()
	if cfg.BlocklistFile != "" {
		reloadHandler.OnReload(func() error {
			log.Printf("[reload] Reloading blocklist from %s", cfg.BlocklistFile)
			return blocklist.LoadFromFile(cfg.BlocklistFile)
		})
	}
	reloadHandler.OnReload(func() error {
		log.Printf("[reload] Reloading configuration from environment")
		cfg.LoadEnv()
		applyPersistedTimeSyncConfig(cfg, database)
		applyPersistedConnectionSettings(cfg, database)
		return nil
	})

	// Initialize admin TCP interface
	adminSrv := admin.New(cfg, database, nil, Version) // peer map set per mode
	adminSrv.SetBlocklist(blocklist)
	adminSrv.SetReloadFunc(reloadHandler.Execute)

	// Context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Register this process in the shared instance registry and keep its
	// heartbeat fresh. In cluster mode an instance that is pending approval or
	// revoked must not serve traffic.
	if instanceID != "" {
		if store, ok := database.(db.ClusterStore); ok {
			role := db.InstanceRolePrimary
			status := db.InstanceStatusActive
			if cfg.ClusterEnabled {
				existing, getErr := store.GetServerInstance(instanceID)
				if getErr == nil {
					role, status = existing.Role, existing.Status
					if status == db.InstanceStatusRevoked {
						log.Fatalf("Cluster instance %s has been revoked; refusing to start. Re-enroll as a new instance.", instanceID)
					}
					if status == db.InstanceStatusPending {
						log.Fatalf("Cluster instance %s is pending approval; approve it from the primary instance or CLI before starting.", instanceID)
					}
					if opIdentity != nil && existing.OpPublicKey != "" && existing.OpPublicKey != opIdentity.PublicKey {
						log.Fatalf("Cluster operational key mismatch for instance %s (stored fingerprint %s, local %s); refusing to start.",
							instanceID, cluster.FingerprintPublicKey(existing.OpPublicKey), opIdentity.Fingerprint)
					}
				} else if errors.Is(getErr, db.ErrInstanceNotFound) {
					instances, listErr := store.ListServerInstances()
					if listErr == nil && len(instances) > 0 {
						// A cluster already exists; an unknown node must join via the
						// explicit join/approve flow and cannot self-register active.
						log.Fatalf("Cluster instance %s is not registered with this database; use the cluster join flow and approve it first.", instanceID)
					}
				} else {
					log.Fatalf("Failed to read cluster instance %s: %v", instanceID, getErr)
				}
			}
			opPub := ""
			if opIdentity != nil {
				opPub = opIdentity.PublicKey
			}
			if err := cluster.RegisterLocalInstance(database, cfg, cluster.LocalInstance{
				ID:              instanceID,
				Name:            cluster.DefaultInstanceName(cfg.InstanceName),
				Role:            role,
				Status:          status,
				ServerPublicKey: kp.PublicKeyBase64(),
				OpPublicKey:     opPub,
			}, Version); err != nil {
				log.Printf("WARN: Failed to register local instance: %v", err)
			} else {
				go cluster.StartHeartbeat(ctx, database, cfg, instanceID, Version, func() {
					log.Printf("cluster: WARNING: this instance has been revoked; shutting down to disconnect it from the cluster")
					cancel()
				})
				defer cluster.MarkInstanceStopped(database, instanceID)
				log.Printf("Instance registry: id=%s name=%s role=%s", instanceID, cluster.DefaultInstanceName(cfg.InstanceName), role)
			}
		}
	}

	// Cross-instance invalidation: publish committed writes into the outbox and
	// consume events from other instances. Only invalidation topics are mirrored;
	// side-effect consumers stay on the local bus.
	var leaseStore db.ClusterStore
	leaseTTL := cfg.ClusterLeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = 15 * time.Second
	}
	if store, ok := database.(db.ClusterStore); ok && cfg.ClusterEnabled && instanceID != "" {
		leaseStore = store
		pub := &cluster.EventPublisher{Store: store, Origin: instanceID}
		if setter, ok := database.(interface {
			SetClusterEventPublisher(func(topic, payload string))
		}); ok {
			setter.SetClusterEventPublisher(func(topic, payload string) {
				if err := pub.Publish(topic, payload); err != nil {
					log.Printf("cluster: publish %s failed: %v", topic, err)
				}
			})
		}
		go cluster.RunEventConsumer(ctx, store, instanceID, func(topic, payload string) {
			switch topic {
			case "token_epoch":
				if reader, ok := database.(interface{ GetClientTokenEpoch() (int64, error) }); ok {
					if epoch, err := reader.GetClientTokenEpoch(); err != nil {
						log.Printf("cluster: refresh token epoch failed: %v", err)
					} else {
						log.Printf("cluster: token epoch refreshed to %d", epoch)
					}
				}
			case "config_changed":
				database.InvalidateAvailabilityHistoryCache()
				applyPersistedTimeSyncConfig(cfg, database)
				applyPersistedConnectionSettings(cfg, database)
			case "blocklist_changed":
				loadBlocklistFromSources(cfg, database, blocklist)
			case "instance_revoked":
				if strings.TrimSpace(payload) == instanceID {
					log.Printf("cluster: WARNING: this instance has been revoked; shutting down to disconnect it from the cluster")
					cancel()
				}
			}
		})
	}

	// Periodic cleanup for optional availability history (#455) and connection
	// sessions, gated by the cluster cleanup lease when running in a cluster.
	go cluster.RunIfLeader(ctx, leaseStore, "cleanup", instanceID, leaseTTL, func(lctx context.Context) {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); runAvailabilityHistoryCleanup(lctx, database) }()
		go func() { defer wg.Done(); runConnectionSessionCleanup(lctx, database) }()
		wg.Wait()
	})

	if leaseStore != nil {
		go cluster.RunIfLeader(ctx, leaseStore, "leader", instanceID, leaseTTL, func(lctx context.Context) {
			<-lctx.Done()
		})
	}

	// Time sync + billing (commercialization module)
	timeSyncSvc := timesync.NewService(database, timesync.Config{
		Servers:         cfg.GetNTPServers(),
		Interval:        60 * time.Second,
		QueryTimeout:    5 * time.Second,
		MaxSkew:         time.Duration(cfg.BillingMaxClockSkewMS) * time.Millisecond,
		RequireSync:     cfg.BillingRequireSyncedClock,
		TrustOSNTP:      cfg.BillingTrustOSNTP,
		BillingTimezone: cfg.BillingTimezone,
	})
	log.Printf("[timesync] NTP servers: %v (trust OS NTP when queries fail: %v; billing TZ: %s)",
		cfg.GetNTPServers(), cfg.BillingTrustOSNTP, cfg.BillingLocation().String())
	timeSyncSvc.Start(ctx)
	defer timeSyncSvc.Stop()

	reloadHandler.OnReload(func() error {
		timeSyncSvc.ApplyConfig(timesync.Config{
			Servers:         cfg.GetNTPServers(),
			MaxSkew:         time.Duration(cfg.BillingMaxClockSkewMS) * time.Millisecond,
			RequireSync:     cfg.BillingRequireSyncedClock,
			TrustOSNTP:      cfg.BillingTrustOSNTP,
			BillingTimezone: cfg.BillingTimezone,
		})
		return nil
	})

	billingSvc := billing.NewService(database, timeSyncSvc, cfg.BillingRoundingMinutes, cfg.BillingRequireWorkReport)
	go cluster.RunIfLeader(ctx, leaseStore, "billing", instanceID, leaseTTL, func(lctx context.Context) {
		billingSvc.Start(lctx)
		<-lctx.Done()
	})

	// Start SIGHUP listener in background
	reloadDone := make(chan struct{})
	go reloadHandler.ListenSIGHUP(reloadDone)
	defer close(reloadDone)

	// BD-2026-010: Warn when WebSocket origin policy is permissive
	if cfg.AllowedWSOrigins == "" {
		log.Printf("[SECURITY] NOTICE: WS_ALLOWED_ORIGINS is not set — signal/relay WebSocket accepts all origins")
	}
	if cfg.APIAllowedWSOrigins == "" {
		log.Printf("[SECURITY] NOTICE: API_WS_ALLOWED_ORIGINS is not set — API events WebSocket accepts all origins")
	}

	// Profiler is opt-in (PPROF_PORT / --pprof-port) and loopback-only. It is
	// how scripts/perf produces CPU and heap profiles; nothing depends on it in
	// production.
	stopProfiler, err := startProfiler(cfg)
	if err != nil {
		log.Printf("WARN: pprof disabled: %v", err)
		stopProfiler = func() {}
	}
	defer stopProfiler()

	// Start servers based on mode
	switch cfg.Mode {
	case "all":
		log.Printf("Starting signal + relay + API servers...")
		sig := sigServer.New(cfg, kp, database)
		sig.SetBlocklist(blocklist)
		sig.SetRateLimiter(ipLimiter)
		sig.SetAuditLogger(auditLogger)
		sig.SetBillingService(billingSvc)
		if err := sig.Start(ctx); err != nil {
			log.Fatalf("Failed to start signal server: %v", err)
		}
		defer sig.Stop()

		relaySrv := relay.New(cfg)
		relaySrv.SetBandwidthLimiter(bwLimiter)
		if connLimiter != nil {
			relaySrv.SetConnLimiter(connLimiter)
		}
		if sessionLimiter != nil {
			relaySrv.SetSessionLimiter(sessionLimiter)
		}
		relaySrv.SetBillingCallbacks(billingSvc.ActivateRelay, func(uuid string) {
			billingSvc.EndRelay(uuid)
			closed, err := database.EndPeerConnectionSessionByRelay(uuid)
			if err != nil {
				log.Printf("[warn] end connection session for relay %s: %v", uuid, err)
			}
			// Only a row that actually transitioned to ended emits
			// session.closed; a repeated relay-close callback stays silent.
			if eb := sig.EventBus(); eb != nil && closed {
				eb.Publish(events.Event{Type: events.EventSessionClosed, Data: map[string]string{"relay_uuid": uuid}})
			}
		})
		if err := relaySrv.Start(ctx); err != nil {
			log.Fatalf("Failed to start relay server: %v", err)
		}
		defer relaySrv.Stop()

		apiSrv := api.New(cfg, database, sig.PeerMap(), relaySrv, Version)
		defer attachPanelSync(apiSrv, billingSvc, database, cfg.DBPath, cfg.AuthDBPath)()
		attachPanelTrust(apiSrv)
		apiSrv.SetBlocklist(blocklist)
		apiSrv.SetBandwidthLimiter(bwLimiter)
		apiSrv.SetAuditLogger(auditLogger)
		apiSrv.SetEventBus(sig.EventBus())
		startWebhooksWithLease(ctx, leaseStore, instanceID, leaseTTL, apiSrv, sig.EventBus(), database)
		pluginRegistry := startPlugins(ctx, apiSrv, sig.EventBus(), cfg.PluginsDir)
		apiSrv.SetMetrics(mc)
		apiSrv.SetJWTManager(jwtManager)
		apiSrv.SetKeyPair(kp)
		apiSrv.SetInstanceKeyManager(instanceKeyMgr)
		apiSrv.SetClusterLocal(instanceID, opIdentity)
		attachClientBuildManager(apiSrv, cfg, database, kp, instanceKeyMgr)
		apiSrv.SetTimeSyncService(timeSyncSvc)
		apiSrv.SetBillingService(billingSvc)
		vaultKey := cfg.OrgPeerVaultKey
		if vaultKey == "" {
			vaultKey = jwtSecret
		}
		if err := apiSrv.InitPeerCredentialVault(vaultKey); err != nil {
			log.Printf("[warn] org peer credential vault disabled: %v", err)
		} else {
			log.Printf("Org peer credential vault ready (AES-GCM)")
		}
		if cfg.RemoteTargetVaultKey == "" {
			log.Printf("[warn] remote target credential vault disabled: REMOTE_TARGET_VAULT_KEY is not configured")
		} else if err := apiSrv.InitRemoteTargetCredentialVault(cfg.RemoteTargetVaultKey); err != nil {
			log.Printf("[warn] remote target credential vault disabled: %v", err)
		} else {
			log.Printf("Remote target credential vault ready (AES-GCM)")
		}

		// LDAP provider (loads config from DB, hot-reloadable via API)
		apiSrv.InitLDAP()
		// OIDC/OAuth2 provider (loads config from DB, hot-reloadable via API)
		apiSrv.InitOIDC()

		// CDAP Gateway (optional — custom device automation protocol)
		var cdapGw *cdap.Gateway
		if cfg.CDAPEnabled {
			cdapGw = cdap.New(cfg, database, sig.PeerMap(), sig.EventBus())
			cdapGw.SetBlocklist(blocklist)
			cdapGw.SetAuditLogger(auditLogger)
			cdapGw.SetJWTManager(jwtManager)
			if err := cdapGw.SetSessionGrantPrivateKey(kp.PrivateKey); err != nil {
				log.Fatalf("Failed to configure CDAP session grant signer: %v", err)
			}
			cdapGw.SetVersion(Version)
			apiSrv.SetCDAPGateway(cdapGw)
		}

		// MeshCentral compatibility layer (optional)
		var meshGw *meshcentral.Gateway
		if cfg.MeshCentralEnabled {
			meshGw, err = meshcentral.NewGateway(cfg, database, sig.PeerMap(), sig.EventBus(), jwtSecret)
			if err != nil {
				log.Fatalf("Failed to init MeshCentral gateway: %v", err)
			}
			meshGw.SetBlocklist(blocklist)
			meshGw.SetAuditLogger(auditLogger)
			meshGw.SetJWTManager(jwtManager)
			meshGw.SetVersion(Version)
			// Web cert hash: MESH_WEB_CERT_FILE (public TLS agents see, e.g. proxy LE)
			// takes priority over TLS_CERT (may be internal/signal-only).
			webCertPath := cfg.MeshWebCertFile
			if webCertPath == "" {
				webCertPath = cfg.TLSCertFile
			}
			if webCertPath != "" {
				if certBytes, readErr := os.ReadFile(webCertPath); readErr == nil {
					if hashes := meshcentral.ParseWebCertHashes(certBytes); hashes != nil {
						meshGw.SetWebCertHashes(hashes)
						log.Printf("[mesh] web cert hash loaded from %s", webCertPath)
					} else {
						log.Printf("[mesh] warning: could not parse web cert at %s — web hash validation skipped", webCertPath)
					}
				} else {
					log.Printf("[mesh] warning: cannot read web cert %s: %v — web hash validation skipped", webCertPath, readErr)
				}
			}
			apiSrv.SetMeshGateway(meshGw)
		}

		if err := apiSrv.Start(ctx); err != nil {
			log.Fatalf("Failed to start API server: %v", err)
		}
		defer apiSrv.Stop()
		stopConsoleUI, err := startConsoleWeb(cfg, apiSrv.PanelViewer, apiSrv.ConsoleBranding, apiSrv.EventBus(), pluginRegistry)
		if err != nil {
			log.Fatalf("Failed to start Go console UI: %v", err)
		}
		defer stopConsoleUI()
		stopHelpdeskClient, err := startHelpdeskClientPanels(cfg, database, apiSrv.PanelTicketStore(), auditLogger, apiSrv.EventBus())
		if err != nil {
			log.Fatalf("Failed to start helpdesk client panel: %v", err)
		}
		defer stopHelpdeskClient()

		if cdapGw != nil {
			if err := cdapGw.Start(ctx); err != nil {
				log.Fatalf("Failed to start CDAP gateway: %v", err)
			}
			defer cdapGw.Stop()
		}

		if meshGw != nil {
			if err := meshGw.Start(ctx); err != nil {
				log.Fatalf("Failed to start MeshCentral gateway: %v", err)
			}
			defer meshGw.Stop()
		}

		adminSrv.SetPeerMap(sig.PeerMap())
		if cfg.AdminPassword != "" {
			adminSrv.SetAdminPassword(cfg.AdminPassword)
		}
		if err := adminSrv.Start(ctx); err != nil {
			log.Printf("WARN: Failed to start admin interface: %v", err)
		}
		defer adminSrv.Stop()

	case "signal":
		log.Printf("Starting signal + API servers...")
		sig := sigServer.New(cfg, kp, database)
		sig.SetBlocklist(blocklist)
		sig.SetRateLimiter(ipLimiter)
		sig.SetAuditLogger(auditLogger)
		if err := sig.Start(ctx); err != nil {
			log.Fatalf("Failed to start signal server: %v", err)
		}
		defer sig.Stop()

		apiSrv := api.New(cfg, database, sig.PeerMap(), nil, Version)
		defer attachPanelSync(apiSrv, billingSvc, database, cfg.DBPath, cfg.AuthDBPath)()
		attachPanelTrust(apiSrv)
		apiSrv.SetBlocklist(blocklist)
		apiSrv.SetBandwidthLimiter(bwLimiter)
		apiSrv.SetAuditLogger(auditLogger)
		apiSrv.SetEventBus(sig.EventBus())
		startWebhooksWithLease(ctx, leaseStore, instanceID, leaseTTL, apiSrv, sig.EventBus(), database)
		pluginRegistry := startPlugins(ctx, apiSrv, sig.EventBus(), cfg.PluginsDir)
		apiSrv.SetMetrics(mc)
		apiSrv.SetJWTManager(jwtManager)
		apiSrv.SetKeyPair(kp)
		apiSrv.SetInstanceKeyManager(instanceKeyMgr)
		apiSrv.SetClusterLocal(instanceID, opIdentity)
		attachClientBuildManager(apiSrv, cfg, database, kp, instanceKeyMgr)
		vaultKey := cfg.OrgPeerVaultKey
		if vaultKey == "" {
			vaultKey = jwtSecret
		}
		if err := apiSrv.InitPeerCredentialVault(vaultKey); err != nil {
			log.Printf("[warn] org peer credential vault disabled: %v", err)
		}
		if cfg.RemoteTargetVaultKey == "" {
			log.Printf("[warn] remote target credential vault disabled: REMOTE_TARGET_VAULT_KEY is not configured")
		} else if err := apiSrv.InitRemoteTargetCredentialVault(cfg.RemoteTargetVaultKey); err != nil {
			log.Printf("[warn] remote target credential vault disabled: %v", err)
		}
		apiSrv.InitLDAP()
		apiSrv.InitOIDC()
		if err := apiSrv.Start(ctx); err != nil {
			log.Fatalf("Failed to start API server: %v", err)
		}
		defer apiSrv.Stop()
		stopConsoleUI, err := startConsoleWeb(cfg, apiSrv.PanelViewer, apiSrv.ConsoleBranding, apiSrv.EventBus(), pluginRegistry)
		if err != nil {
			log.Fatalf("Failed to start Go console UI: %v", err)
		}
		defer stopConsoleUI()
		stopHelpdeskClient, err := startHelpdeskClientPanels(cfg, database, apiSrv.PanelTicketStore(), auditLogger, apiSrv.EventBus())
		if err != nil {
			log.Fatalf("Failed to start helpdesk client panel: %v", err)
		}
		defer stopHelpdeskClient()

		adminSrv.SetPeerMap(sig.PeerMap())
		if err := adminSrv.Start(ctx); err != nil {
			log.Printf("WARN: Failed to start admin interface: %v", err)
		}
		defer adminSrv.Stop()

	case "relay":
		log.Printf("Starting relay server only...")
		relaySrv := relay.New(cfg)
		relaySrv.SetBandwidthLimiter(bwLimiter)
		if connLimiter != nil {
			relaySrv.SetConnLimiter(connLimiter)
		}
		if sessionLimiter != nil {
			relaySrv.SetSessionLimiter(sessionLimiter)
		}
		if err := relaySrv.Start(ctx); err != nil {
			log.Fatalf("Failed to start relay server: %v", err)
		}
		defer relaySrv.Stop()

	default:
		log.Fatalf("Unknown mode: %s (use: all, signal, relay)", cfg.Mode)
	}

	// Wait for shutdown signal or a cluster control request (remote revoke).
	sigCh := make(chan os.Signal, 1)
	osSignal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		log.Printf("Received signal %v, shutting down...", sig)
	case <-ctx.Done():
		log.Printf("Cluster control requested shutdown, stopping...")
	}
	cancel()
	log.Printf("Server stopped")
}

// startConsoleWeb is opt-in (CONSOLE_UI=go). The SSR console and its
// same-origin API proxy run on CONSOLE_UI_PORT, independently from the Go API
// listener. The browser client (/remote), every WebSocket path and the assets
// those pages load stay on the Node console whatever PANEL_UI says; PANEL_UI
// only decides who serves the remaining panel pages.
func startWebhooksWithLease(ctx context.Context, store db.ClusterStore, instanceID string, ttl time.Duration, apiSrv *api.Server, bus *events.Bus, database db.Database) {
	go cluster.RunIfLeader(ctx, store, "webhooks", instanceID, ttl, func(lctx context.Context) {
		startWebhooks(lctx, apiSrv, bus, database)
		<-lctx.Done()
	})
}

// startWebhooks wires the v1 outbound webhook pipeline: the durable delivery
// worker, the events.Bus bridge, and the panel endpoints on apiSrv. It is a
// no-op when the selected engine does not implement db.WebhookStore.
func startWebhooks(ctx context.Context, apiSrv *api.Server, bus *events.Bus, database db.Database) {
	store, ok := database.(db.WebhookStore)
	if !ok {
		log.Printf("[webhooks] disabled: the selected database does not support webhooks")
		return
	}
	allowPrivate := func() bool { return false }
	if getter, ok := database.(interface{ GetConfig(string) (string, error) }); ok {
		allowPrivate = func() bool {
			value, err := getter.GetConfig(db.ConfigWebhooksAllowPrivateTargets)
			return err == nil && strings.EqualFold(strings.TrimSpace(value), "true")
		}
	}
	worker := webhooks.NewWorker(store, allowPrivate)
	bridge := webhooks.StartBridge(bus, worker)
	if bridge != nil {
		// Shutdown stops the bridge subscription so the bus subscriber map
		// does not outlive the server (and queued events are not consumed by
		// a dead process).
		go func() {
			<-ctx.Done()
			bridge.Stop()
		}()
	}
	go worker.Run(ctx)
	apiSrv.SetWebhooks(worker)
}

// startPlugins loads console extensions from dir, publishes the read-only
// inventory on the panel API, starts managed plugin services and event hook
// delivery. A broken plugin is reported in the inventory, never fatal to boot.
func startPlugins(ctx context.Context, apiSrv *api.Server, bus *events.Bus, dir string) *plugins.Registry {
	reg := plugins.Load(dir)
	apiSrv.SetPluginRegistry(reg)
	if manager := reg.StartServices(ctx); manager != nil {
		go func() {
			<-ctx.Done()
			manager.Stop()
		}()
	}
	if runner := reg.StartHooks(ctx, bus); runner != nil {
		go func() {
			<-ctx.Done()
			runner.Stop()
		}()
	}
	return reg
}

func startConsoleWeb(cfg *config.Config, identity web.IdentityFunc, branding web.BrandingFunc, eventBus *events.Bus, pluginRegistry *plugins.Registry) (func(), error) {
	if cfg == nil || cfg.ConsoleUI != "go" {
		return func() {}, nil
	}

	renderer, err := web.New(web.Options{
		ProductVersion:  Version,
		AppName:         envOr("APP_NAME", "BetterDesk"),
		DefaultLanguage: envOr("DEFAULT_LANGUAGE", "en"),
	})
	if err != nil {
		return nil, fmt.Errorf("console web renderer: %w", err)
	}

	scheme := "http"
	if cfg.APITLSEnabled() {
		scheme = "https"
	}
	apiTarget := &url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", cfg.APIPort)),
	}
	apiProxy := httputil.NewSingleHostReverseProxy(apiTarget)
	apiProxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
		log.Printf("[console-web] API proxy failed: %v", err)
		http.Error(w, "API unavailable", http.StatusBadGateway)
	}

	var nodeProxy http.Handler
	proxyPages := false
	if strings.EqualFold(strings.TrimSpace(cfg.PanelUI), "node") {
		target := strings.TrimSpace(cfg.PanelNodeURL)
		parsed, parseErr := url.Parse(target)
		if target == "" || parseErr != nil || parsed.Scheme == "" || parsed.Host == "" {
			log.Printf("[console-web] PANEL_UI=node needs a valid PANEL_NODE_URL (got %q); serving Go pages", target)
		} else {
			proxy := httputil.NewSingleHostReverseProxy(parsed)
			proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
				log.Printf("[console-web] Node page proxy failed: %v", err)
				http.Error(w, "console unavailable", http.StatusBadGateway)
			}
			nodeProxy = proxy
			proxyPages = true
			log.Printf("[console-web] proxying pages to Node console at %s", parsed.Redacted())
		}
	}

	addr := fmt.Sprintf(":%d", cfg.ConsoleUIPort)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", addr, err)
	}
	server := &http.Server{
		Addr: addr,
		Handler: web.NewHandler(apiProxy, nodeProxy, renderer, web.HandlerOptions{
			Identity:         identity,
			NodeURL:          cfg.PanelNodeURL,
			Branding:         branding,
			ProxyPages:       proxyPages,
			Events:           eventBus,
			Plugins:          pluginRegistry,
			BetterRdpEnabled: cfg.BetterRdpEnabled,
			PublicAPIURL:     cfg.PublicAPIURL,
			APIPort:          cfg.APIPort,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("[console-web] server error: %v", err)
		}
	}()
	log.Printf("[console-web] Go console listening on %s (API proxy → %s)", addr, apiTarget)

	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("[console-web] shutdown: %v", err)
			_ = server.Close()
		}
	}, nil
}

// startHelpdeskClientPanels starts one standalone customer (helpdesk) panel
// listener per configured company. The panel is a separate application on its
// own port; it binds loopback by default and is published on a dedicated
// domain by the reverse proxy. The admin console (:5443) is never proxied or
// exposed by this listener.
func startHelpdeskClientPanels(cfg *config.Config, database db.Database, tickets db.PanelTicketStore, auditLogger *audit.Logger, eventBus *events.Bus) (func(), error) {
	if cfg == nil || !cfg.HelpdeskClientEnabled {
		return func() {}, nil
	}
	store, ok := database.(db.HelpdeskClientSessionStore)
	if !ok {
		return nil, fmt.Errorf("database %T does not implement customer panel session storage", database)
	}
	var companyLookup clientpanel.CompanyLookup
	if lookup, ok := database.(clientpanel.CompanyLookup); ok {
		companyLookup = lookup
	}
	listeners, err := config.ParseHelpdeskClientListeners(cfg.HelpdeskClientCompany, cfg.HelpdeskClientPort, cfg.HelpdeskClientTenants)
	if err != nil {
		return nil, err
	}
	host := strings.TrimSpace(cfg.HelpdeskClientHost)
	if host == "" {
		host = "127.0.0.1"
	}
	type running struct {
		server   *http.Server
		listener net.Listener
	}
	var servers []running
	shutdown := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, item := range servers {
			if err := item.server.Shutdown(ctx); err != nil {
				_ = item.server.Close()
			}
		}
	}

	for _, target := range listeners {
		if legacyTickets, ok := tickets.(*db.ConsoleTicketDB); ok {
			groups, groupsOK := database.(db.CompanyGroupStore)
			accounts, accountsOK := database.(db.CompanyAccountStore)
			if !groupsOK || !accountsOK {
				shutdown()
				return nil, fmt.Errorf("company account storage is unavailable")
			}
			group, err := groups.GetCompanyGroupBySlug(target.Company)
			if err != nil {
				shutdown()
				return nil, err
			}
			if group != nil {
				members, err := accounts.ListCompanyAccounts(group.GUID)
				if err != nil {
					shutdown()
					return nil, err
				}
				if err := legacyTickets.BindLegacyTicketCompany(group.GUID, members); err != nil {
					shutdown()
					return nil, err
				}
			}
		}
		app, err := clientpanel.New(clientpanel.Options{
			Company:       target.Company,
			Audit:         auditLogger,
			AttachmentDir: cfg.HelpdeskAttachmentDir, AttachmentMaxBytes: cfg.HelpdeskAttachmentMaxBytes,
			AttachmentMaxTotalBytes: cfg.HelpdeskAttachmentMaxTotalBytes, AttachmentMaxCount: cfg.HelpdeskAttachmentMaxCount,
			Users:       database,
			Sessions:    store,
			Tickets:     tickets,
			Events:      eventBus,
			Companies:   companyLookup,
			DownloadDir: cfg.HelpdeskClientDownloadDir,
			APIURL:      cfg.HelpdeskClientAPIURL,
			ClientIP: func(r *http.Request) string {
				return helpdeskClientIP(cfg, r)
			},
		})
		if err != nil {
			shutdown()
			return nil, err
		}
		addr := net.JoinHostPort(host, strconv.Itoa(target.Port))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			shutdown()
			return nil, fmt.Errorf("listen %s: %w", addr, err)
		}
		httpSrv := &http.Server{
			Addr:              addr,
			Handler:           app,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    64 << 10,
		}
		servers = append(servers, running{server: httpSrv, listener: ln})
		go func(server *http.Server, listener net.Listener, company string) {
			if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
				log.Printf("[helpdesk-client] listener error (%s): %v", company, err)
			}
		}(httpSrv, ln, target.Company)
		log.Printf("[helpdesk-client] public panel for company %q listening on %s (own session/cookies; expose via reverse proxy)", target.Company, addr)
	}
	return shutdown, nil
}

// helpdeskClientIP resolves the caller address for customer-panel rate limits.
// Forwarded headers are honored only when the operator opted into TRUST_PROXY
// with a trusted proxy allowlist.
func helpdeskClientIP(cfg *config.Config, r *http.Request) string {
	if cfg != nil && cfg.ShouldHonorForwardedHeaders(r.RemoteAddr) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			client := strings.TrimSpace(xff)
			if idx := strings.Index(client, ","); idx != -1 {
				client = strings.TrimSpace(client[:idx])
			}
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

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// loadBlocklistFromSources rebuilds the in-memory blocklist from the local file
// (if configured) and the shared database rows, so every instance applies the
// same blocklist even after a restart or a change made through another instance.
func loadBlocklistFromSources(cfg *config.Config, database db.Database, blocklist *security.Blocklist) {
	if blocklist == nil {
		return
	}
	entries := []security.BlockEntry{}
	if cfg != nil && cfg.BlocklistFile != "" {
		fileList := security.NewBlocklist()
		if err := fileList.LoadFromFile(cfg.BlocklistFile); err != nil {
			log.Printf("WARN: Failed to load blocklist from %s: %v", cfg.BlocklistFile, err)
		} else {
			entries = append(entries, fileList.List()...)
		}
	}
	if store, ok := database.(db.ClusterStore); ok && database != nil {
		rows, err := store.ListBlocklistEntries()
		if err != nil {
			log.Printf("WARN: Failed to load shared blocklist entries: %v", err)
		} else {
			for _, row := range rows {
				entries = append(entries, security.BlockEntry{
					Value:     row.Value,
					Type:      security.BlockType(row.Type),
					Reason:    row.Reason,
					CreatedAt: row.CreatedAt,
				})
			}
		}
	}
	_ = blocklist.Replace(entries)
}

func resolveEnrollmentMode(configuredMode, storedMode string, envOverride bool) (string, string) {
	if envOverride {
		return configuredMode, "environment"
	}
	switch storedMode {
	case config.EnrollmentModeOpen, config.EnrollmentModeManaged, config.EnrollmentModeLocked:
		return storedMode, "database"
	default:
		return configuredMode, "configuration"
	}
}

func applyEnrollmentMode(cfg *config.Config, database db.Database) (string, error) {
	storedMode, err := database.GetConfig("enrollment_mode")
	if err != nil {
		return "configuration", err
	}

	resolvedMode, source := resolveEnrollmentMode(
		cfg.EnrollmentMode,
		storedMode,
		cfg.EnrollmentModeEnvOverride,
	)
	cfg.EnrollmentMode = resolvedMode

	validStored := storedMode == config.EnrollmentModeOpen ||
		storedMode == config.EnrollmentModeManaged ||
		storedMode == config.EnrollmentModeLocked

	// In a multi-instance cluster the database row is the cluster-wide authority.
	// The first instance to start may seed it; later instances must not overwrite
	// it with a different local configuration or ENROLLMENT_MODE value.
	if cfg.ClusterEnabled {
		if validStored {
			if storedMode != resolvedMode {
				log.Printf("cluster: enrollment_mode %q from database overrides local configuration %q", storedMode, resolvedMode)
				cfg.EnrollmentMode = storedMode
				return "database", nil
			}
			return source, nil
		}
		if store, ok := database.(db.ClusterStore); ok && source == "environment" {
			winner, created, err := store.GetOrCreateConfig("enrollment_mode", resolvedMode)
			if err != nil {
				return source, err
			}
			if !created {
				if winner == config.EnrollmentModeOpen || winner == config.EnrollmentModeManaged || winner == config.EnrollmentModeLocked {
					if winner != resolvedMode {
						log.Printf("cluster: enrollment_mode %q claimed by another instance overrides local configuration %q", winner, resolvedMode)
					}
					cfg.EnrollmentMode = winner
					return "database", nil
				}
			}
			return source, nil
		}
	}

	if source == "environment" && storedMode != resolvedMode && !cfg.ClusterEnabled {
		if err := database.SetConfig("enrollment_mode", resolvedMode); err != nil {
			return source, err
		}
	}
	return source, nil
}

// runAvailabilityHistoryCleanup deletes expired peer_availability_events when
// the optional feature is enabled (#455).
func runAvailabilityHistoryCleanup(ctx context.Context, database db.Database) {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	runOnce := func() {
		if !database.IsAvailabilityHistoryEnabled() {
			return
		}
		days := database.AvailabilityHistoryRetentionDays()
		if days <= 0 {
			days = db.DefaultAvailabilityHistoryRetention
		}
		n, err := database.CleanupOldAvailabilityEvents(time.Duration(days) * 24 * time.Hour)
		if err != nil {
			log.Printf("WARN: availability history cleanup: %v", err)
			return
		}
		if n > 0 {
			log.Printf("Availability history cleanup: removed %d events older than %d days", n, days)
		}
	}
	runOnce()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

// runConnectionSessionCleanup deletes old Metrics connection-session rows.
func runConnectionSessionCleanup(ctx context.Context, database db.Database) {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	runOnce := func() {
		n, err := database.CleanupOldPeerConnectionSessions(
			time.Duration(db.DefaultConnectionSessionRetentionDays) * 24 * time.Hour,
		)
		if err != nil {
			log.Printf("WARN: connection session cleanup: %v", err)
			return
		}
		if n > 0 {
			log.Printf("Connection session cleanup: removed %d rows older than %d days",
				n, db.DefaultConnectionSessionRetentionDays)
		}
	}
	runOnce()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce()
		}
	}
}

func consoleAPIKeyPath(cfg *config.Config) string {
	keyDir := filepath.Dir(cfg.KeyFile)
	if keyDir == "" || keyDir == "." {
		keyDir = "."
	}
	return filepath.Join(keyDir, ".api_key")
}

func consoleBridgeKeyPreexisting(cfg *config.Config, database db.Database) bool {
	if strings.TrimSpace(os.Getenv("API_KEY")) != "" {
		return false
	}
	data, err := os.ReadFile(consoleAPIKeyPath(cfg))
	if err != nil {
		return false
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return false
	}
	hash := sha256.Sum256([]byte(key))
	existing, err := database.GetAPIKeyByHash(hex.EncodeToString(hash[:]))
	return err == nil && existing != nil && existing.Name == "console-bridge"
}

func writeAPIKeyFileAtomic(path, apiKey string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(apiKey+"\n"), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows does not replace an existing file with os.Rename.
		_ = os.Remove(path)
		if renameErr := os.Rename(tmp, path); renameErr != nil {
			_ = os.Remove(tmp)
			return renameErr
		}
	}
	return os.Chmod(path, 0600)
}

func reconcileConsoleBridgeAPIKeyFile(cfg *config.Config, database db.Database) {
	apiKey, err := database.GetConfig("api_key")
	if err != nil || strings.TrimSpace(apiKey) == "" {
		return
	}
	apiKey = strings.TrimSpace(apiKey)
	hash := sha256.Sum256([]byte(apiKey))
	row, err := database.GetAPIKeyByHash(hex.EncodeToString(hash[:]))
	if err != nil || row == nil || row.Name != "console-bridge" {
		return
	}
	path := consoleAPIKeyPath(cfg)
	if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) == apiKey {
		return
	}
	if err := writeAPIKeyFileAtomic(path, apiKey); err != nil {
		log.Printf("WARN: console-bridge key is rotated in the database but %s could not be updated: %v", path, err)
		return
	}
	log.Printf("console-bridge API key file reconciled from the database")
}

func rotateConsoleBridgeAPIKeyOnUpgrade(cfg *config.Config, database db.Database) {
	// Environment-managed keys and clustered identities have no single writable
	// shared file this startup path can safely rotate.
	if strings.TrimSpace(os.Getenv("API_KEY")) != "" {
		return
	}
	store, ok := database.(db.ConsoleKeyRotationStore)
	if !ok {
		return
	}
	marker, _ := database.GetConfig(db.ConsoleBridgeKeyRotatedKey)
	if marker == "1" {
		reconcileConsoleBridgeAPIKeyFile(cfg, database)
		return
	}

	path := consoleAPIKeyPath(cfg)
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	oldKey := strings.TrimSpace(string(data))
	if oldKey == "" {
		return
	}
	oldHash := sha256.Sum256([]byte(oldKey))
	oldHashHex := hex.EncodeToString(oldHash[:])
	existing, err := database.GetAPIKeyByHash(oldHashHex)
	if err != nil || existing == nil || existing.Name != "console-bridge" {
		return
	}

	b := make([]byte, 32)
	if _, err := cryptoRand.Read(b); err != nil {
		log.Printf("WARN: could not generate rotated console-bridge API key: %v", err)
		return
	}
	newKey := hex.EncodeToString(b)
	newHash := sha256.Sum256([]byte(newKey))
	newHashHex := hex.EncodeToString(newHash[:])
	rotated, err := store.RotateConsoleBridgeAPIKey(oldHashHex, newHashHex, newKey[:min(len(newKey), 8)], newKey)
	if err != nil {
		log.Printf("WARN: console-bridge API key rotation failed: %v", err)
		return
	}
	if !rotated {
		reconcileConsoleBridgeAPIKeyFile(cfg, database)
		return
	}
	if err := writeAPIKeyFileAtomic(path, newKey); err != nil {
		log.Printf("WARN: console-bridge API key rotated in database but %s update failed (will retry on next start): %v", path, err)
		return
	}
	log.Printf("console-bridge API key rotated on upgrade; previous key revoked")
}

func ensureScopedAPIKey(database db.Database, apiKey string) error {
	if strings.TrimSpace(apiKey) == "" {
		return nil
	}
	hash := sha256.Sum256([]byte(apiKey))
	hashHex := hex.EncodeToString(hash[:])
	if existing, err := database.GetAPIKeyByHash(hashHex); err == nil && existing != nil {
		return nil
	}
	key := &db.APIKey{
		KeyHash:   hashHex,
		KeyPrefix: apiKey[:min(len(apiKey), 8)],
		Name:      "console-bridge",
		Role:      auth.RoleAdmin,
	}
	return database.CreateAPIKey(key)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// bootstrapDataDir resolves the directory for bootstrap credential files.
// A PostgreSQL DSN is not a filesystem path, so it falls back to the key file
// directory (where .api_key lives) instead of deriving an invalid path.
func bootstrapDataDir(cfg *config.Config) string {
	lower := strings.ToLower(cfg.DBPath)
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		if dir := filepath.Dir(cfg.KeyFile); dir != "" {
			return dir
		}
		return "."
	}
	if dir := filepath.Dir(cfg.DBPath); dir != "" {
		return dir
	}
	return "."
}

func writeBootstrapAdminCredentials(dbDir, adminUser, adminPass string) (string, error) {
	if dbDir == "" || dbDir == "." {
		dbDir = "."
	}
	credsFile := filepath.Join(dbDir, ".admin_credentials")
	credsContent := fmt.Sprintf(
		"Admin Username: %s\nAdmin Password: %s\n\nChange this password immediately and delete this file!\n",
		adminUser, adminPass,
	)
	file, err := os.OpenFile(credsFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if os.IsExist(err) {
			return credsFile, nil
		}
		return "", err
	}
	if _, err := file.WriteString(credsContent); err != nil {
		_ = file.Close()
		_ = os.Remove(credsFile)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(credsFile)
		return "", err
	}
	return credsFile, nil
}

func readBootstrapAdminPassword(dbDir string) string {
	if dbDir == "" || dbDir == "." {
		dbDir = "."
	}
	contents, err := os.ReadFile(filepath.Join(dbDir, ".admin_credentials"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(contents), "\n") {
		if strings.HasPrefix(line, "Admin Password:") {
			password := strings.TrimSpace(strings.TrimPrefix(line, "Admin Password:"))
			if password != "" {
				return password
			}
		}
	}
	return ""
}

func syncAPIKeyToServerConfig(database db.Database, apiKey string) (string, error) {
	existing, _ := database.GetConfig("api_key")
	if existing == apiKey {
		return "unchanged", nil
	}
	if err := database.SetConfig("api_key", apiKey); err != nil {
		return "failed", err
	}
	if existing == "" {
		return "stored", nil
	}
	return "updated", nil
}

func logAPIKeySyncOutcome(source, outcome string, syncErr error) {
	switch outcome {
	case "unchanged":
		log.Printf("API key loaded from %s (already in database)", source)
	case "stored":
		log.Printf("API key loaded from %s and stored in database", source)
	case "updated":
		log.Printf("API key loaded from %s and updated in database", source)
	case "failed":
		if syncErr != nil {
			log.Printf("WARN: Failed to sync API key to server_config: %v", syncErr)
		} else {
			log.Printf("WARN: Failed to sync API key to server_config")
		}
	}
}

// loadAPIKey reads the API key from API_KEY environment variable or .api_key file
// in the key file directory (and DB directory as fallback), and syncs it to the
// database's server_config table. This ensures the Node.js console and Go server
// share the same API key regardless of how the server was started.
func loadAPIKey(cfg *config.Config, database db.Database) {
	var apiKey string
	var source string

	// 1. Check API_KEY environment variable (highest priority)
	if v := os.Getenv("API_KEY"); v != "" {
		apiKey = strings.TrimSpace(v)
		source = "API_KEY env var"
	}

	// 2. Check .api_key file in key file directory
	if apiKey == "" {
		keyDir := filepath.Dir(cfg.KeyFile)
		if keyDir == "" || keyDir == "." {
			keyDir = "."
		}
		apiKeyFile := filepath.Join(keyDir, ".api_key")
		if data, err := os.ReadFile(apiKeyFile); err == nil {
			apiKey = strings.TrimSpace(string(data))
			if apiKey != "" {
				source = ".api_key file (key directory)"
			}
		}
	}

	// 3. Check .api_key file in database directory as fallback
	if apiKey == "" {
		dbDir := filepath.Dir(cfg.DBPath)
		if dbDir == "" || dbDir == "." {
			dbDir = "."
		}
		apiKeyFile := filepath.Join(dbDir, ".api_key")
		if data, err := os.ReadFile(apiKeyFile); err == nil {
			apiKey = strings.TrimSpace(string(data))
			if apiKey != "" {
				source = ".api_key file (database directory)"
			}
		}
	}

	// 4. Check database server_config table (may have been set previously)
	if apiKey == "" {
		if existing, _ := database.GetConfig("api_key"); existing != "" {
			apiKey = existing
			source = "database server_config"
		}
	}

	// 5. Auto-generate if nothing found anywhere
	if apiKey == "" {
		b := make([]byte, 32)
		if _, err := cryptoRand.Read(b); err != nil {
			log.Printf("WARN: Failed to generate API key: %v. Console→Server auth will fail.", err)
			return
		}
		apiKey = hex.EncodeToString(b)
		source = "auto-generated"

		// Write to key file directory so Node.js console can read it
		keyDir := filepath.Dir(cfg.KeyFile)
		if keyDir == "" || keyDir == "." {
			keyDir = "."
		}
		apiKeyFile := filepath.Join(keyDir, ".api_key")
		if err := os.WriteFile(apiKeyFile, []byte(apiKey+"\n"), 0600); err != nil {
			log.Printf("WARN: Auto-generated API key but failed to write .api_key file in key directory: %v", err)
			// Still try to store in DB even if file write fails
		} else {
			log.Printf("Auto-generated API key written to .api_key file in key directory")
		}
	}

	outcome, syncErr := syncAPIKeyToServerConfig(database, apiKey)
	logAPIKeySyncOutcome(source, outcome, syncErr)

	// Always ensure the scoped API key exists in api_keys table.
	// This is critical — authenticateRequest() checks ONLY the api_keys table.
	if err := ensureScopedAPIKey(database, apiKey); err != nil {
		log.Printf("WARN: Failed to migrate API key into scoped api_keys table: %v", err)
	} else {
		log.Printf("API key is available in scoped api_keys table")
	}
}

// resolveAuthDBPath finds legacy console auth.db (SQLite-only deployments).
// PostgreSQL deployments use PanelSyncStore on the primary database instead.
func resolveAuthDBPath(explicit, dbPath string) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	candidates := []string{
		"/opt/BetterDeskConsole/data/auth.db",
		"/opt/rustdesk/../BetterDeskConsole/data/auth.db",
	}
	if v := os.Getenv("CONSOLE_DATA_DIR"); v != "" {
		candidates = append(candidates, filepath.Join(v, "auth.db"))
	}
	if v := os.Getenv("DATA_DIR"); v != "" {
		candidates = append(candidates, filepath.Join(v, "auth.db"))
	}
	if v := os.Getenv("BETTERDESK_AUTH_DB_PATH"); v != "" {
		candidates = append(candidates, v)
	}
	if dbPath != "" && !strings.HasPrefix(dbPath, "postgres") {
		dir := filepath.Dir(dbPath)
		candidates = append(candidates,
			filepath.Join(dir, "auth.db"),
			filepath.Join(dir, "../data/auth.db"),
			filepath.Join(dir, "../../BetterDeskConsole/data/auth.db"),
			filepath.Join(dir, "../BetterDeskConsole/data/auth.db"),
		)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return explicit
}

// attachPanelTrust wires the panel trust bridge (see api/panel_trust.go).
// The secret is optional: without it the bridge stays off and Go only accepts
// its usual JWT / API-key credentials. It is read from the installer-managed
// .env, which the panel updater appends to and never overwrites.
func attachPanelTrust(apiSrv *api.Server) {
	secret := strings.TrimSpace(os.Getenv(api.PanelTrustSecretEnv))
	if secret == "" {
		log.Printf("[panel-trust] disabled (no %s) — panel requests use API key auth only", api.PanelTrustSecretEnv)
		return
	}
	if len(secret) < 32 {
		log.Printf("[panel-trust] WARN: %s is shorter than 32 characters; use a generated value", api.PanelTrustSecretEnv)
	}
	apiSrv.SetPanelTrustSecret(secret)
	log.Printf("[panel-trust] enabled for panel-originated requests")
}

// attachPanelSync wires RustDesk group/folder sync to PostgreSQL, the
// consolidated SQLite store, or a legacy auth.db during the migration window.
// attachClientBuildManager wires the hybrid client-build pipeline (Next 4.0
// package 5). Non-fatal: without it the panel client-build routes answer 503
// and /api/software keeps its empty-object behaviour.
func attachClientBuildManager(apiSrv *api.Server, cfg *config.Config, database db.Database, kp *crypto.KeyPair, instanceKeyMgr *instancekeys.Manager) {
	store, ok := database.(db.ClientBuildStore)
	if !ok {
		return
	}
	mgr, err := clientbuild.NewManager(clientbuild.Options{
		DataDir:      filepath.Dir(cfg.KeyFile),
		DownloadDir:  cfg.HelpdeskClientDownloadDir,
		Store:        store,
		InstanceKeys: instanceKeyMgr,
		ServerKey:    kp,
	})
	if err != nil {
		log.Printf("[warn] hybrid client builds disabled: %v", err)
		return
	}
	apiSrv.SetClientBuildManager(mgr)
	log.Printf("Hybrid client builds ready (base cache %s)", mgr.BaseDir())
}

func attachPanelSync(apiSrv *api.Server, billingSvc *billing.Service, database db.Database, primaryDBPath, authDBPath string) func() {
	apiSrv.SetPanelTicketStore(nil)
	if pg, ok := database.(*db.PostgresDB); ok {
		apiSrv.SetPanelTicketStore(pg)
		apiSrv.SetPanelStore(pg)
		if billingSvc != nil {
			billingSvc.SetPanelSyncStore(pg)
		}
		log.Printf("RustDesk panel sync: PostgreSQL (device groups, folders, ACL)")
		return func() {}
	}
	if _, ok := database.(*db.SQLiteDB); ok {
		authMode := strings.ToLower(strings.TrimSpace(os.Getenv("SQLITE_AUTH_DB_MODE")))
		consolidated := authMode == "consolidated"
		var err error
		if authMode != "legacy" && authMode != "consolidated" {
			_, legacyErr := os.Stat(authDBPath)
			if strings.TrimSpace(authDBPath) == "" || os.IsNotExist(legacyErr) {
				// Match the console's auto mode: without a legacy auth.db, its
				// auth tables (including tickets) live in the primary database.
				consolidated = true
			} else if legacyErr != nil {
				err = legacyErr
			} else {
				consolidated, err = db.SQLiteAuthConsolidated(primaryDBPath)
			}
		}
		if err != nil {
			log.Printf("WARN: cannot determine SQLite consolidation state: %v", err)
		} else if consolidated {
			if ticketStore, ok := database.(db.PanelTicketStore); ok {
				apiSrv.SetPanelTicketStore(ticketStore)
			}
			authDBPath = primaryDBPath
			log.Printf("RustDesk panel sync: consolidated SQLite database")
		} else if strings.TrimSpace(authDBPath) != "" {
			apiSrv.SetPanelAutomationStore(nil)
			ticketStore, ticketErr := db.OpenConsoleTickets(authDBPath)
			if ticketErr != nil {
				log.Printf("WARN: Go ticket store not opened (%s): %v", authDBPath, ticketErr)
			} else {
				apiSrv.SetPanelTicketStore(ticketStore)
				apiSrv.SetPanelAutomationStore(ticketStore)
				log.Printf("Panel tickets: Go writes to legacy auth.db at %s", authDBPath)
				// The panel sync store below is read-only and has a separate handle.
				// Keep the ticket handle alive for the API server's lifetime.
				return attachLegacyPanelStores(apiSrv, billingSvc, authDBPath, ticketStore)
			}
		}
	}
	if strings.TrimSpace(authDBPath) == "" {
		log.Printf("WARN: no panel sync source — device groups/folders unavailable to RustDesk client")
		return func() {}
	}
	consoleAuth, err := db.OpenConsoleAuth(authDBPath)
	if err != nil {
		log.Printf("WARN: console auth.db not opened (%s): %v — RustDesk groups from panel may be missing", authDBPath, err)
		return func() {}
	}
	apiSrv.SetPanelStore(consoleAuth)
	if billingSvc != nil {
		billingSvc.SetPanelSyncStore(consoleAuth)
	}
	log.Printf("RustDesk panel sync: legacy auth.db at %s", authDBPath)
	return func() { _ = consoleAuth.Close() }
}

func attachLegacyPanelStores(apiSrv *api.Server, billingSvc *billing.Service, authDBPath string, ticketStore *db.ConsoleTicketDB) func() {
	consoleAuth, err := db.OpenConsoleAuth(authDBPath)
	if err != nil {
		log.Printf("WARN: console auth.db not opened (%s): %v — RustDesk groups from panel may be missing", authDBPath, err)
		return func() { _ = ticketStore.Close() }
	}
	apiSrv.SetPanelStore(consoleAuth)
	if billingSvc != nil {
		billingSvc.SetPanelSyncStore(consoleAuth)
	}
	log.Printf("RustDesk panel sync: legacy auth.db at %s", authDBPath)
	return func() {
		_ = consoleAuth.Close()
		_ = ticketStore.Close()
	}
}

func parseFlags() *config.Config {
	cfg := config.DefaultConfig()

	flag.IntVar(&cfg.SignalPort, "port", cfg.SignalPort, "Signal server port (UDP+TCP)")
	flag.IntVar(&cfg.RelayPort, "relay-port", cfg.RelayPort, "Relay server port (TCP)")
	flag.IntVar(&cfg.APIPort, "api-port", cfg.APIPort, "HTTP API port")
	flag.StringVar(&cfg.Mode, "mode", cfg.Mode, "Server mode: all, signal, relay")
	flag.StringVar(&cfg.DBPath, "db", cfg.DBPath, "Database DSN: SQLite path or postgres://... URI")
	flag.StringVar(&cfg.KeyFile, "key-file", cfg.KeyFile, "Ed25519 key file path (without extension)")
	flag.StringVar(&cfg.RelayServers, "relay-servers", cfg.RelayServers, "Comma-separated relay server addresses")
	flag.StringVar(&cfg.RendezvousServers, "rendezvous-servers", cfg.RendezvousServers, "Comma-separated rendezvous server addresses")
	flag.StringVar(&cfg.Mask, "mask", cfg.Mask, "LAN mask (e.g. 192.168.0.0/24)")
	flag.BoolVar(&cfg.AlwaysUseRelay, "always-relay", cfg.AlwaysUseRelay, "Always use relay (skip hole punching)")
	flag.StringVar(&cfg.BlocklistFile, "blocklist", cfg.BlocklistFile, "Path to blocklist file (IP/ID/CIDR entries)")
	flag.StringVar(&cfg.AuditLogFile, "audit-log", cfg.AuditLogFile, "Path to audit log file (JSON lines)")
	flag.StringVar(&cfg.TLSCertFile, "tls-cert", cfg.TLSCertFile, "Path to TLS certificate file")
	flag.StringVar(&cfg.TLSKeyFile, "tls-key", cfg.TLSKeyFile, "Path to TLS key file")
	flag.StringVar(&cfg.LogFormat, "log-format", cfg.LogFormat, "Log format: text (default) or json")
	flag.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "Log level: error, warn, info (default), debug")
	flag.IntVar(&cfg.AdminPort, "admin-port", cfg.AdminPort, "TCP admin interface port (0 = disabled)")
	flag.StringVar(&cfg.JWTSecret, "jwt-secret", cfg.JWTSecret, "JWT signing secret (auto-generated if empty)")
	flag.IntVar(&cfg.JWTExpiry, "jwt-expiry", cfg.JWTExpiry, "JWT token expiry in hours (default 24)")
	flag.BoolVar(&runSQLiteAuthConsolidation, "migrate-sqlite-auth", false, "Safely consolidate legacy auth.db into the selected SQLite DB, then exit")
	flag.BoolVar(&sqliteAuthConsolidationDryRun, "migrate-sqlite-auth-dry-run", false, "Validate legacy auth.db consolidation without modifying databases")
	flag.StringVar(&sqliteAuthConsolidationBackupDir, "migrate-sqlite-auth-backup-dir", "", "Directory for SQLite auth consolidation backups")
	flag.BoolVar(&sqliteAuthConsolidationPreferTargetCreds, "migrate-sqlite-auth-prefer-target-credentials", false, "Keep the target (Go server) password hash and role/MFA state when a shared account differs; logs a warning per account")
	flag.StringVar(&sqliteAuthConsolidationRollback, "rollback-sqlite-auth", "", "Restore the selected SQLite DB from a consolidation snapshot, then exit")
	flag.BoolVar(&ensureConsoleAdmin, "ensure-console-admin", false, "Create or reset the console admin user in the main database from BETTERDESK_ADMIN_USER and a password on stdin, then exit")
	flag.BoolVar(&migrateToPostgres, "migrate-to-postgres", false, "Copy the SQLite database into PostgreSQL, print a JSON report, then exit")
	flag.StringVar(&migrateTargetDB, "target-db", "", "PostgreSQL DSN for -migrate-to-postgres")
	flag.StringVar(&migrateSourceDB, "migrate-source-db", "", "SQLite file to migrate (default: the -db value)")
	flag.BoolVar(&migrateDryRun, "migrate-dry-run", false, "Inspect both schemas and report without writing to PostgreSQL")
	flag.StringVar(&migrateBackupDir, "migrate-backup-dir", "", "Directory for the pre-migration SQLite backup")
	flag.BoolVar(&runEncryptConfig, "encrypt-config", false, "Seal configuration and secrets in the database with the master key, then exit")
	flag.BoolVar(&runDecryptConfig, "decrypt-config", false, "Rewrite encrypted configuration values back to plaintext, then exit")
	flag.BoolVar(&runRotateConfigKey, "rotate-config-key", false, "Re-encrypt configuration with BETTERDESK_MASTER_KEY_NEXT, then exit")
	flag.BoolVar(&configCryptoDryRun, "dry-run", false, "With -encrypt-config/-decrypt-config/-rotate-config-key: report without writing")
	flag.StringVar(&configCryptoBackupDir, "backup-dir", "", "With -encrypt-config/-decrypt-config/-rotate-config-key: directory for the pre-change SQLite snapshot")
	flag.BoolVar(&cfg.ClusterEnabled, "cluster-enabled", cfg.ClusterEnabled, "Run as a cluster instance sharing one PostgreSQL database (CLUSTER_ENABLED=Y)")
	flag.StringVar(&cfg.InstanceID, "instance-id", cfg.InstanceID, "Stable cluster instance id (INSTANCE_ID; auto-persisted beside the key file when empty)")
	flag.StringVar(&cfg.InstanceName, "instance-name", cfg.InstanceName, "Initial operator-facing cluster instance name (INSTANCE_NAME)")
	flag.StringVar(&cfg.ClusterAdvertiseURL, "cluster-advertise-url", cfg.ClusterAdvertiseURL, "Internal URL other cluster instances use to reach this instance (CLUSTER_ADVERTISE_URL)")
	flag.DurationVar(&cfg.ClusterHeartbeatInterval, "cluster-heartbeat-interval", cfg.ClusterHeartbeatInterval, "Cluster heartbeat interval (default 10s)")
	flag.DurationVar(&cfg.ClusterLeaseTTL, "cluster-lease-ttl", cfg.ClusterLeaseTTL, "Cluster lease TTL (default 15s)")
	flag.BoolVar(&clusterInit, "cluster-init", false, "Initialize a cluster on a PostgreSQL database, register this instance as primary, print a JSON report, then exit")
	flag.BoolVar(&clusterJoin, "cluster-join", false, "Join an initialized cluster database: register this instance as pending with its own operational key, then exit")
	flag.BoolVar(&clusterJoinToken, "cluster-join-token", false, "Issue a one-time join token from the primary/authorized instance, print it once, then exit")
	flag.BoolVar(&clusterStatus, "cluster-status", false, "Print cluster instances, roles, effective status, primary and leader, then exit")
	flag.BoolVar(&clusterVerify, "cluster-verify", false, "Verify cluster identity, local keys, registry invariants and leases, then exit non-zero on errors")
	flag.StringVar(&clusterRepairKind, "cluster-repair", "", "Apply a safe cluster repair: identity, keys, config, pending, leases, peers or permissions, then exit")
	flag.StringVar(&clusterSetNameID, "cluster-set-name", "", "Rename an instance: -cluster-set-name <id> <name>")
	flag.StringVar(&clusterForgetID, "cluster-forget", "", "Remove an inactive instance from the registry: -cluster-forget <id> [-force]")
	flag.BoolVar(&clusterPending, "cluster-pending", false, "List pending join requests, then exit")
	flag.StringVar(&clusterApproveID, "cluster-approve", "", "Approve a pending instance: -cluster-approve <id>")
	flag.StringVar(&clusterRejectID, "cluster-reject", "", "Reject a pending instance: -cluster-reject <id>")
	flag.StringVar(&clusterRevokeID, "cluster-revoke", "", "Revoke an instance and destroy its cluster credentials: -cluster-revoke <id> -cluster-reason <reason> [-rotate-credentials]")
	flag.StringVar(&clusterPromoteID, "cluster-promote", "", "Promote an instance to primary: -cluster-promote <id>")
	flag.StringVar(&clusterSetRoleID, "cluster-set-role", "", "Set an instance role: -cluster-set-role <id> <primary|member>")
	flag.StringVar(&clusterSetCapabilityID, "cluster-set-capability", "", "Grant or remove an instance capability: -cluster-set-capability <id> <capability> <on|off>")
	flag.BoolVar(&clusterAudit, "cluster-audit", false, "List recent instance-management audit entries, then exit")
	flag.BoolVar(&clusterJSON, "json", false, "With -cluster-*: print machine-readable JSON")
	flag.BoolVar(&clusterForce, "force", false, "With -cluster-forget: allow removing an online instance")
	flag.StringVar(&clusterJoinTokenValue, "join-token", "", "One-time join token for -cluster-join")
	flag.StringVar(&clusterReason, "cluster-reason", "", "Reason for -cluster-revoke (alias: -reason)")
	flag.StringVar(&clusterReason, "reason", "", "Alias for -cluster-reason")
	flag.StringVar(&clusterActor, "cluster-actor", "cli", "Audit actor name for -cluster-* mutations")
	flag.IntVar(&clusterTokenTTL, "cluster-token-ttl", 1800, "Join token lifetime in seconds for -cluster-join-token")
	flag.IntVar(&clusterAuditLimit, "cluster-audit-limit", 100, "Number of audit entries for -cluster-audit")
	flag.BoolVar(&clusterRotateCredentials, "rotate-credentials", false, "With -cluster-revoke: request rotation of shared cluster credentials (handled by installer scripts with per-instance PostgreSQL roles)")
	flag.StringVar(&cfg.AdminPassword, "admin-password", cfg.AdminPassword, "Password for admin TCP interface")
	flag.BoolVar(&cfg.ForceHTTPS, "force-https", cfg.ForceHTTPS, "Reject non-TLS API requests")
	flag.BoolVar(&cfg.TrustProxy, "trust-proxy", cfg.TrustProxy, "Trust X-Forwarded-For/X-Real-IP headers from reverse proxy (requires --trusted-proxies)")
	trustedProxiesFlag := flag.String("trusted-proxies", "", "Comma-separated CIDR/IP allowlist of reverse proxies that may set X-Forwarded-* (required with --trust-proxy)")
	flag.IntVar(&cfg.RelayMaxConnsIP, "relay-max-conns-ip", cfg.RelayMaxConnsIP, "Max relay connections per IP (0 = unlimited)")
	flag.IntVar(&cfg.SignalRateLimitPerIP, "signal-rate-limit-per-ip", cfg.SignalRateLimitPerIP, "Max signal registrations per IP per minute (0 = unlimited; raise for large NAT deployments — issue #122)")
	flag.BoolVar(&cfg.SameNATRelay, "same-nat-relay", cfg.SameNATRelay, "Auto-fallback to relay when both peers share the same public IP (avoids NAT hairpin failures — issue #121)")
	flag.BoolVar(&cfg.LANRelay, "lan-relay", cfg.LANRelay, "Advertise the server LAN IP inside RequestRelay to the controlled peer (pre-1.5 clients without hairpin NAT; RustDesk 1.5.x rejects it — issue #549; default off)")
	flag.BoolVar(&cfg.AllowSharedNATInitiator, "allow-shared-nat-initiator", cfg.AllowSharedNATInitiator, "Allow PunchHole/RequestRelay when multiple live peers share the initiator public IP without token/udp_port (synthetic shared-nat-initiator — issue #399; default off)")
	flag.BoolVar(&cfg.LoggedInOnlyInitiator, "logged-in-only-initiator", cfg.LoggedInOnlyInitiator, "Require a valid BetterDesk client login token for stock PunchHole/RequestRelay initiators (issue #414; default off)")
	flag.BoolVar(&cfg.OperatorOnlyOutbound, "operator-only-outbound", cfg.OperatorOnlyOutbound, "Require a valid Admin/Operator client session for stock PunchHole/RequestRelay initiators (issue #425; default off)")
	flag.BoolVar(&cfg.P2PFirst, "p2p-first", cfg.P2PFirst, "Wait for the target's hole punch before answering the initiator so direct P2P can succeed (issue #157; disable to always answer immediately)")
	flag.IntVar(&cfg.P2PFallbackMs, "p2p-fallback-ms", cfg.P2PFallbackMs, "Grace period (ms) to wait for the target's PunchHoleSent before sending the relay fallback response (only with --p2p-first)")
	flag.StringVar(&cfg.InitAdminUser, "init-admin-user", cfg.InitAdminUser, "Initial admin username (default: admin)")
	flag.StringVar(&cfg.InitAdminPass, "init-admin-pass", cfg.InitAdminPass, "Initial admin password (auto-generated if empty)")
	flag.BoolVar(&cfg.TLSSignal, "tls-signal", cfg.TLSSignal, "Enable TLS on signal TCP/WS ports (requires --tls-cert and --tls-key)")
	flag.BoolVar(&cfg.TLSRelay, "tls-relay", cfg.TLSRelay, "Enable TLS on relay TCP/WS ports (requires --tls-cert and --tls-key)")
	flag.BoolVar(&cfg.TLSApi, "tls-api", cfg.TLSApi, "Enable TLS on HTTP API port (requires --tls-cert and --tls-key)")
	flag.IntVar(&cfg.CDAPPort, "cdap-port", cfg.CDAPPort, "CDAP WebSocket gateway port (default 21122)")
	flag.BoolVar(&cfg.CDAPEnabled, "cdap", cfg.CDAPEnabled, "Enable CDAP gateway for custom devices")
	flag.BoolVar(&cfg.CDAPTLS, "tls-cdap", cfg.CDAPTLS, "Enable TLS on CDAP gateway port (requires --tls-cert and --tls-key)")
	flag.IntVar(&cfg.PprofPort, "pprof-port", cfg.PprofPort, "Loopback-only Go profiler port (0 = disabled; for scripts/perf)")

	showVersion := flag.Bool("version", false, "Show version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("betterdesk-server %s (built %s)\n", Version, BuildDate)
		os.Exit(0)
	}

	// Override with environment variables
	cfg.LoadEnv()
	cfg.AuthDBPath = resolveAuthDBPath(cfg.AuthDBPath, cfg.DBPath)

	// CLI --trusted-proxies overrides env when set (LoadEnv already applied TRUSTED_PROXIES).
	if *trustedProxiesFlag != "" {
		nets, err := config.ParseTrustedProxies(*trustedProxiesFlag)
		if err != nil {
			log.Fatalf("Invalid --trusted-proxies: %v", err)
		}
		cfg.TrustedProxies = nets
	}
	cfg.WarnProxyTrustMisconfig()

	// Validate mode
	cfg.Mode = strings.ToLower(cfg.Mode)
	if cfg.Mode != "all" && cfg.Mode != "signal" && cfg.Mode != "relay" {
		log.Fatalf("Invalid mode: %s (must be: all, signal, relay)", cfg.Mode)
	}

	return cfg
}
