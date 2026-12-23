package conformance

import (
	"crypto/ed25519"
	"fmt"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestServer describes a locally launched BetterDesk server used by the
// server-dependent conformance tests.
type TestServer struct {
	SignalAddr  string // 127.0.0.1:port — TCP + UDP signal
	SignalWSURL string // ws://127.0.0.1:port+2/
	RelayAddr   string // 127.0.0.1:port — TCP relay
	RelayWSURL  string // ws://127.0.0.1:port+2/
	ServerKey   ed25519.PublicKey
	Dir         string
}

var (
	confServer     *TestServer
	confServerSkip string // explicit opt-out (BETTERDESK_CONFORMANCE_SKIP=1)
	confServerFail string // build/start failure: a real error, never a silent skip
	confServerOnce sync.Once
	confServerCmd  *exec.Cmd
)

// TestMain builds and starts one BetterDesk server for the whole package.
// An explicit opt-out (BETTERDESK_CONFORMANCE_SKIP=1) skips the server-dependent
// tests; any build or start failure FAILS them instead, because the suite runs
// automatically in CI via `go test ./...` and a silent skip would be a false
// green.
func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

// runTests keeps the shutdown deferred so a panic still kills the server
// process and removes the temp dir.
func runTests(m *testing.M) int {
	startConformanceServer()
	defer shutdownConformanceServer()
	return m.Run()
}

// requireServer skips the test on explicit opt-out and fails on build/start
// errors.
func requireServer(t *testing.T) *TestServer {
	t.Helper()
	if confServerSkip != "" {
		t.Skipf("conformance server disabled: %s", confServerSkip)
	}
	if confServerFail != "" {
		t.Fatalf("conformance server could not be built/started (set BETTERDESK_CONFORMANCE_SKIP=1 to opt out): %s", confServerFail)
	}
	if confServer == nil {
		t.Fatal("conformance server initialized without address or skip reason")
	}
	return confServer
}

func startConformanceServer() {
	confServerOnce.Do(func() {
		if os.Getenv("BETTERDESK_CONFORMANCE_SKIP") == "1" {
			confServerSkip = "BETTERDESK_CONFORMANCE_SKIP=1"
			return
		}
		dir, err := os.MkdirTemp("", "betterdesk-conformance-")
		if err != nil {
			confServerFail = fmt.Sprintf("temp dir: %v", err)
			return
		}

		bin := os.Getenv("BETTERDESK_CONFORMANCE_SERVER_BIN")
		if bin == "" {
			bin = filepath.Join(dir, "betterdesk-server")
			if runtime.GOOS == "windows" {
				bin += ".exe"
			}
			// The test runs with cwd = the conformance package dir; the module
			// root is its parent.
			wd, err := os.Getwd()
			if err != nil {
				confServerFail = fmt.Sprintf("getwd: %v", err)
				os.RemoveAll(dir)
				return
			}
			build := exec.Command("go", "build", "-o", bin, ".")
			build.Dir = filepath.Dir(wd)
			if out, err := build.CombinedOutput(); err != nil {
				confServerFail = fmt.Sprintf("server binary build failed: %v\n%s", err, tailLines(string(out), 5))
				os.RemoveAll(dir)
				return
			}
		}

		ports, err := reservePorts()
		if err != nil {
			confServerFail = fmt.Sprintf("port reservation: %v", err)
			os.RemoveAll(dir)
			return
		}
		signalPort, relayPort, apiPort := ports[0], ports[1], ports[2]

		keyPath := filepath.Join(dir, "key")
		args := []string{
			"-mode=all",
			"-port", fmt.Sprint(signalPort),
			"-relay-port", fmt.Sprint(relayPort),
			"-api-port", fmt.Sprint(apiPort),
			"-admin-port", "0",
			"-db", filepath.Join(dir, "conf.db"),
			"-key-file", keyPath,
			"-log-format", "json",
			"-log-level", "error",
		}
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"DATA_DIR="+dir,
			"ENROLLMENT_MODE=open",
			// Keep the surface minimal: the conformance suite exercises signal +
			// relay only. These panels bind extra fixed ports when left on.
			"HELPDESK_CLIENT_ENABLED=false",
			"CDAP_ENABLED=N",
			"MESH_ENABLED=N",
		)
		logPath := filepath.Join(dir, "server.log")
		logFile, err := os.Create(logPath)
		if err != nil {
			confServerFail = fmt.Sprintf("log file: %v", err)
			os.RemoveAll(dir)
			return
		}
		cmd.Stdout = logFile
		cmd.Stderr = logFile

		started := make(chan error, 1)
		if err := cmd.Start(); err != nil {
			logFile.Close()
			confServerFail = fmt.Sprintf("server start: %v", err)
			os.RemoveAll(dir)
			return
		}
		go func() { started <- cmd.Wait() }()

		serverKey, keyErr := loadServerKeyWithRetry(keyPath, 60*time.Second)
		ready := true
		for _, port := range []int{signalPort, signalPort + 2, relayPort, relayPort + 2} {
			if !waitForPort(port, 60*time.Second) {
				ready = false
				break
			}
		}
		body, _ := os.ReadFile(logPath)
		logFile.Close()
		if !ready || keyErr != nil {
			exited := ""
			select {
			case err := <-started:
				exited = fmt.Sprintf(" (process exited: %v)", err)
			default:
			}
			cmd.Process.Kill()
			<-started
			if keyErr != nil {
				confServerFail = fmt.Sprintf("server key unreadable: %v", keyErr)
			} else {
				confServerFail = fmt.Sprintf("ports not ready within 60s%s\n%s", exited, tailLines(string(body), 20))
			}
			os.RemoveAll(dir)
			return
		}

		confServerCmd = cmd
		confServer = &TestServer{
			SignalAddr:  fmt.Sprintf("127.0.0.1:%d", signalPort),
			SignalWSURL: fmt.Sprintf("ws://127.0.0.1:%d/", signalPort+2),
			RelayAddr:   fmt.Sprintf("127.0.0.1:%d", relayPort),
			RelayWSURL:  fmt.Sprintf("ws://127.0.0.1:%d/", relayPort+2),
			ServerKey:   serverKey,
			Dir:         dir,
		}
	})
}

// loadServerKeyWithRetry polls the key file until it appears: the server writes
// it during startup, after the process has already been launched.
func loadServerKeyWithRetry(keyPath string, timeout time.Duration) (ed25519.PublicKey, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		key, err := LoadServerKeyPair(keyPath)
		if err == nil {
			return key, nil
		}
		lastErr = err
		time.Sleep(250 * time.Millisecond)
	}
	return nil, lastErr
}

func shutdownConformanceServer() {
	if confServerCmd != nil && confServerCmd.Process != nil {
		// The TestMain goroutine's cmd.Wait reaps the process after Kill.
		_ = confServerCmd.Process.Kill()
	}
	if confServer != nil {
		_ = os.RemoveAll(confServer.Dir)
	}
}

// reservePorts returns three free TCP ports whose +2 neighbors (the WebSocket
// ports derived from them) are also free. Candidates are validated by holding
// TCP listeners on every port of all three blocks — plus a UDP listener on each
// signal port (the signal server binds TCP and UDP on the same port number) —
// open simultaneously, then closing them all only immediately before the server
// is launched.
//
// Residual TOCTOU: the listeners must be closed for the server to bind them,
// so another process could theoretically grab a port in that window. The
// random base below the ephemeral range makes this unlikely; a lost race now
// fails loudly (ports-not-ready) instead of skipping.
func reservePorts() ([]int, error) {
	for attempt := 0; attempt < 20; attempt++ {
		base := 20000 + rand.Intn(40000) // 20000..59999, below the ephemeral range
		ports := []int{base, base + 100, base + 200}
		var closers []func() error
		fail := false
		for i, p := range ports {
			// Each server block uses p (TCP+UDP) and p+2 (WebSocket, TCP).
			for _, delta := range []int{0, 1, 2} {
				ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p+delta))
				if err != nil {
					fail = true
					break
				}
				closers = append(closers, ln.Close)
			}
			if fail {
				break
			}
			// Only the signal port carries UDP.
			if i == 0 {
				pc, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", p))
				if err != nil {
					fail = true
					break
				}
				closers = append(closers, func() error { return pc.Close() })
			}
		}
		// Close every held listener at the last practical moment.
		for _, close := range closers {
			close()
		}
		if !fail {
			return ports, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("no free port block found after 20 attempts")
}

// waitForPort polls a TCP port until it accepts connections or the deadline hits.
func waitForPort(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
