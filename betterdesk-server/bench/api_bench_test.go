package bench

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/api"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/metrics"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/ratelimit"
	"github.com/unitronix/betterdesk-server/relay"
)

const (
	benchAPIKey     = "bench-api-key-0123456789"
	consoleUser     = "bench-console"
	consolePassword = "bench-console-password"
	// peerCount is the fleet size used for the list benchmark. The list endpoint
	// is the panel's most frequently loaded screen, and the N+1 it used to carry
	// grew linearly with this number.
	peerCount = 500
)

// freePort reserves an ephemeral loopback port and immediately releases it so
// the API server started by a benchmark can bind a port nobody else holds.
func freePort(b *testing.B) int {
	b.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func benchDatabase(b *testing.B) db.Database {
	b.Helper()
	database, err := db.OpenSQLite(b.TempDir() + "/bench.db")
	if err != nil {
		b.Fatalf("open db: %v", err)
	}
	if err := database.Migrate(); err != nil {
		b.Fatalf("migrate: %v", err)
	}
	hash := sha256.Sum256([]byte(benchAPIKey))
	if err := database.CreateAPIKey(&db.APIKey{
		KeyHash:   hex.EncodeToString(hash[:]),
		KeyPrefix: benchAPIKey[:8],
		Name:      "bench",
		Role:      auth.RoleAdmin,
	}); err != nil {
		b.Fatalf("create api key: %v", err)
	}
	return database
}

// benchOptions customises the server a benchmark starts.
type benchOptions struct {
	// loginLimit widens the console sign-in limiter. The shipped default is 5
	// attempts per 5 minutes, which a benchmark would trip immediately; the
	// point of the measurement is the login handler, not the limiter.
	loginLimit int
	// withMetrics attaches a Prometheus collector so /metrics has something to
	// render.
	withMetrics bool
}

// startBenchServer brings up a real API server on loopback. The benchmark
// therefore measures the same path a panel request takes: mux, auth middleware,
// permission check, handler and database.
func startBenchServer(b *testing.B, prepare func(db.Database)) string {
	return startBenchServerOpts(b, benchOptions{}, prepare)
}

func startBenchServerOpts(b *testing.B, opts benchOptions, prepare func(db.Database)) string {
	b.Helper()
	database := benchDatabase(b)
	if prepare != nil {
		prepare(database)
	}

	cfg := config.DefaultConfig()
	cfg.APIPort = freePort(b)
	cfg.ConsoleUI = "go"

	srv := api.New(cfg, database, peer.NewMap(), nil, "bench")
	if opts.loginLimit > 0 {
		srv.SetLoginLimiter(ratelimit.NewIPLimiter(opts.loginLimit, time.Minute, 5*time.Minute))
	}
	if opts.withMetrics {
		srv.SetMetrics(metrics.NewCollector())
	}
	if err := srv.Start(b.Context()); err != nil {
		database.Close()
		b.Fatalf("start api: %v", err)
	}
	b.Cleanup(func() {
		srv.Stop()
		database.Close()
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", cfg.APIPort)
	// Wait for the listener to accept before the first measured request.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(base + "/api/health")
		if err == nil {
			resp.Body.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return base
}

// benchClient requests identity encoding. The API benchmarks measure the handler
// path (auth, permission, query, JSON), not the compressor; the compressed path
// has its own benchmark. Without this, Go's transport silently adds
// "Accept-Encoding: gzip" and the numbers describe compression instead.
var benchClient = &http.Client{
	Transport: &http.Transport{DisableCompression: true},
}

func apiRequest(b *testing.B, method, url string, body []byte) *http.Response {
	b.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		b.Fatalf("build request: %v", err)
	}
	req.Header.Set("X-API-Key", benchAPIKey)
	req.Header.Set("Accept-Encoding", "identity")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := benchClient.Do(req)
	if err != nil {
		b.Fatalf("%s %s: %v", method, url, err)
	}
	return resp
}

// apiRequestCompressed does the same but advertises gzip, so the compressor runs.
func apiRequestCompressed(b *testing.B, method, url string) *http.Response {
	b.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		b.Fatalf("build request: %v", err)
	}
	req.Header.Set("X-API-Key", benchAPIKey)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := benchClient.Do(req)
	if err != nil {
		b.Fatalf("%s %s: %v", method, url, err)
	}
	return resp
}

func seedPeers(database db.Database, count int) {
	for i := 0; i < count; i++ {
		status := "OFFLINE"
		if i%3 == 0 {
			status = "ONLINE"
		}
		database.UpsertPeer(&db.Peer{
			ID:         fmt.Sprintf("BENCHPEER%08d", i),
			Status:     status,
			User:       "bench",
			Hostname:   "bench-host",
			OS:         "Linux",
			Version:    "1.5.5",
			LastOnline: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		})
	}
}

// BenchmarkListPeers measures GET /api/peers, the panel device list backing
// endpoint, against a 500-device fleet.
func BenchmarkListPeers(b *testing.B) {
	base := startBenchServer(b, func(database db.Database) { seedPeers(database, peerCount) })
	url := base + "/api/peers"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp := apiRequest(b, http.MethodGet, url, nil)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
	}
}

// BenchmarkListPeersCompressed measures the same list with Accept-Encoding: gzip.
// It is the browser's path: the trade is CPU for wire bytes, and the wire saving
// is measured separately (scripts/perf/static-load.js, ~7.7x on the console JS).
func BenchmarkListPeersCompressed(b *testing.B) {
	base := startBenchServer(b, func(database db.Database) { seedPeers(database, peerCount) })
	url := base + "/api/peers"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp := apiRequestCompressed(b, http.MethodGet, url)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
		if resp.Header.Get("Content-Encoding") != "gzip" {
			b.Fatal("expected a gzip response")
		}
	}
}

// BenchmarkPeersListClientGroup measures the RustDesk client group-model variant
// of the same route (?accessible=&pageSize=), which returns a different envelope.
func BenchmarkPeersListClientGroup(b *testing.B) {
	base := startBenchServer(b, func(database db.Database) { seedPeers(database, peerCount) })
	url := base + "/api/peers?accessible=&status=1&pageSize=100"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp := apiRequest(b, http.MethodGet, url, nil)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
	}
}

// BenchmarkPanelCatalog measures the permission catalog read that every signed-in
// principal loads on console start.
func BenchmarkPanelCatalog(b *testing.B) {
	base := startBenchServer(b, nil)
	url := base + "/api/panel/catalog"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp := apiRequest(b, http.MethodGet, url, nil)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
	}
}

// BenchmarkPanelSession measures browser console sign-in, the most expensive
// request in the panel because it verifies a password hash.
func BenchmarkPanelSession(b *testing.B) {
	hash, err := auth.HashPassword(consolePassword)
	if err != nil {
		b.Fatalf("hash: %v", err)
	}
	base := startBenchServerOpts(b, benchOptions{loginLimit: 1_000_000}, func(database db.Database) {
		if err := database.CreateUser(&db.User{
			Username:     consoleUser,
			PasswordHash: hash,
			Role:         auth.RoleSuperAdmin,
			AuthProvider: db.AuthProviderLocal,
		}); err != nil {
			b.Fatalf("create user: %v", err)
		}
	})
	payload, err := json.Marshal(map[string]string{
		"username": consoleUser,
		"password": consolePassword,
	})
	if err != nil {
		b.Fatalf("marshal: %v", err)
	}
	url := base + "/api/panel/session"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp := apiRequest(b, http.MethodPost, url, payload)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
	}
}

// BenchmarkMetrics measures the Prometheus scrape, which walks the whole peer
// map on every call.
func BenchmarkMetrics(b *testing.B) {
	base := startBenchServerOpts(b, benchOptions{withMetrics: true}, func(database db.Database) { seedPeers(database, peerCount) })
	url := base + "/metrics"

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp := apiRequest(b, http.MethodGet, url, nil)
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
	}
}

// BenchmarkAuthorizationRegistry measures the relay pair authorization lookup
// that runs once per relay connection.
func BenchmarkAuthorizationRegistry(b *testing.B) {
	registry := relay.NewAuthorizationRegistry()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		uuid := fmt.Sprintf("bench-uuid-%d", i)
		if !registry.Authorize(uuid, "initiator", "target") {
			b.Fatal("authorize failed")
		}
		if !registry.Claim(uuid) {
			b.Fatal("claim failed")
		}
	}
}

// BenchmarkAuthorizationRegistryParallel measures the same path under concurrent
// relay connections, which is how it is actually used.
func BenchmarkAuthorizationRegistryParallel(b *testing.B) {
	registry := relay.NewAuthorizationRegistry()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			uuid := fmt.Sprintf("bench-par-%d-%d", i, time.Now().UnixNano())
			registry.Authorize(uuid, "initiator", "target")
			registry.Claim(uuid)
			i++
		}
	})
}
