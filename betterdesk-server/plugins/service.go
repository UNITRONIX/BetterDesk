package plugins

// Plugin services: a plugin's backend. An external service names its URL and
// is proxied as-is; a managed service is a child process the server starts in
// the plugin directory, assigns a loopback port (BD_PLUGIN_LISTEN), waits for
// an optional health path and restarts with backoff until shutdown. The
// backend is reached through /api/plugins/{id}/... on the API listener.

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultServicePermission gates the plugin service proxy when the manifest
// does not declare service.permission.
const DefaultServicePermission = "server.config"

const (
	serviceHealthInterval = 200 * time.Millisecond
	serviceRestartMin     = time.Second
	serviceRestartMax     = 30 * time.Second
)

// ServiceStatus is the runtime state of one plugin backend.
type ServiceStatus struct {
	Mode       string // "managed" or "external"
	Permission string
	Running    bool
	URL        string
	PID        int
	Restarts   int
	Error      string
}

type serviceEntry struct {
	pluginID   string
	pluginName string
	version    string
	dir        string
	dataDir    string
	spec       ServiceManifest

	mu       sync.Mutex
	endpoint string
	running  bool
	pid      int
	restarts int
	errMsg   string
}

func (e *serviceEntry) setStarting(endpoint string) {
	e.mu.Lock()
	e.endpoint = endpoint
	e.running = false
	e.pid = 0
	e.errMsg = ""
	e.mu.Unlock()
}

func (e *serviceEntry) setRunning(pid, restarts int) {
	e.mu.Lock()
	e.running = true
	e.pid = pid
	e.restarts = restarts
	e.errMsg = ""
	e.mu.Unlock()
}

func (e *serviceEntry) setStopped(msg string) {
	e.mu.Lock()
	e.running = false
	e.pid = 0
	e.errMsg = msg
	e.mu.Unlock()
}

func (e *serviceEntry) setError(msg string) {
	e.mu.Lock()
	e.running = false
	e.pid = 0
	e.errMsg = msg
	e.mu.Unlock()
}

// ServiceManager supervises the managed services of a registry and answers
// endpoint lookups for the proxy.
type ServiceManager struct {
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	entries map[string]*serviceEntry
	client  *http.Client
}

// StartServices starts the managed plugin services and returns the manager.
// It returns nil when no loaded plugin declares a service. External services
// are recorded without starting anything. The manager stops its children when
// parent is cancelled or Stop is called.
func (r *Registry) StartServices(parent context.Context) *ServiceManager {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	m := &ServiceManager{
		ctx:     ctx,
		cancel:  cancel,
		entries: make(map[string]*serviceEntry),
		client: &http.Client{
			Timeout: 2 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	for _, p := range r.plugins {
		if p.Status != StatusLoaded || p.Manifest.Service == nil {
			continue
		}
		entry := &serviceEntry{
			pluginID:   p.Manifest.ID,
			pluginName: p.Manifest.Name,
			version:    p.Manifest.Version,
			dir:        p.Dir,
			dataDir:    filepath.Join(r.dir, ".data", p.Manifest.ID),
			spec:       *p.Manifest.Service,
		}
		if entry.spec.URL != "" {
			entry.endpoint = entry.spec.URL
			entry.running = true
		}
		m.entries[p.Manifest.ID] = entry
	}
	if len(m.entries) == 0 {
		cancel()
		return nil
	}
	r.svcMu.Lock()
	r.services = m
	r.svcMu.Unlock()
	for _, entry := range m.entries {
		if entry.spec.URL != "" {
			log.Printf("[plugin:%s] external service %s", entry.pluginID, entry.spec.URL)
			continue
		}
		m.wg.Add(1)
		go func(e *serviceEntry) {
			defer m.wg.Done()
			m.supervise(e)
		}(entry)
	}
	return m
}

// Stop cancels in-flight process contexts, waits for the supervisors and is
// safe to call more than once.
func (m *ServiceManager) Stop() {
	m.cancel()
	m.wg.Wait()
}

// Endpoint returns the base URL of a running plugin service, or "".
func (m *ServiceManager) Endpoint(pluginID string) string {
	entry, ok := m.entries[pluginID]
	if !ok {
		return ""
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if !entry.running {
		return ""
	}
	return entry.endpoint
}

// Status reports the current state of one plugin service.
func (m *ServiceManager) Status(pluginID string) (ServiceStatus, bool) {
	entry, ok := m.entries[pluginID]
	if !ok {
		return ServiceStatus{}, false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	mode := "managed"
	if entry.spec.URL != "" {
		mode = "external"
	}
	permission := entry.spec.Permission
	if permission == "" {
		permission = DefaultServicePermission
	}
	url := ""
	if entry.running {
		url = entry.endpoint
	}
	return ServiceStatus{
		Mode:       mode,
		Permission: permission,
		Running:    entry.running,
		URL:        url,
		PID:        entry.pid,
		Restarts:   entry.restarts,
		Error:      entry.errMsg,
	}, true
}

// ServiceEndpoint returns the base URL of a running plugin service, or "".
func (r *Registry) ServiceEndpoint(pluginID string) string {
	r.svcMu.Lock()
	m := r.services
	r.svcMu.Unlock()
	if m == nil {
		return ""
	}
	return m.Endpoint(pluginID)
}

// ServiceStatus reports the runtime state of one plugin service.
func (r *Registry) ServiceStatus(pluginID string) (ServiceStatus, bool) {
	r.svcMu.Lock()
	m := r.services
	r.svcMu.Unlock()
	if m == nil {
		return ServiceStatus{}, false
	}
	return m.Status(pluginID)
}

func (m *ServiceManager) supervise(e *serviceEntry) {
	prefix := "[plugin:" + e.pluginID + "]"
	backoff := serviceRestartMin
	starts := 0
	for {
		if m.ctx.Err() != nil {
			return
		}
		port, err := freeLoopbackPort()
		if err != nil {
			e.setError(fmt.Sprintf("allocate loopback port: %v", err))
			if !m.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		listen := fmt.Sprintf("127.0.0.1:%d", port)
		endpoint := "http://" + listen
		e.setStarting(endpoint)

		cmd, err := m.buildCommand(e, listen)
		if err != nil {
			e.setError(err.Error())
			log.Printf("%s service setup failed: %v", prefix, err)
			if !m.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		cmd.Stdout = serviceLogWriter{prefix: prefix}
		cmd.Stderr = serviceLogWriter{prefix: prefix}
		if err := cmd.Start(); err != nil {
			e.setError(fmt.Sprintf("start: %v", err))
			log.Printf("%s service start failed: %v", prefix, err)
			if !m.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		starts++
		pid := cmd.Process.Pid
		started := time.Now()
		if e.spec.HealthPath != "" {
			if !m.waitHealthy(e, endpoint) {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				e.setStopped("service did not become healthy")
				log.Printf("%s service %s failed health check at %s", prefix, e.spec.Command[0], e.spec.HealthPath)
				if !m.sleep(backoff) {
					return
				}
				backoff = nextBackoff(backoff)
				continue
			}
		}
		e.setRunning(pid, starts-1)
		waitErr := cmd.Wait()
		if m.ctx.Err() != nil {
			e.setStopped("")
			return
		}
		if time.Since(started) > time.Minute {
			backoff = serviceRestartMin
		}
		msg := "service exited"
		if waitErr != nil {
			msg = fmt.Sprintf("service exited: %v", waitErr)
		}
		e.setStopped(msg)
		log.Printf("%s %s; restarting in %s", prefix, msg, backoff)
		if !m.sleep(backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

func (m *ServiceManager) waitHealthy(e *serviceEntry, endpoint string) bool {
	timeout := time.Duration(e.spec.StartupTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultStartupTimeoutSeconds * time.Second
	}
	deadline := time.Now().Add(timeout)
	healthURL := endpoint + e.spec.HealthPath
	for {
		if m.ctx.Err() != nil {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		reqCtx, cancel := context.WithTimeout(m.ctx, minDuration(remaining, 2*time.Second))
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, healthURL, nil)
		if err == nil {
			if resp, err := m.client.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
				resp.Body.Close()
				cancel()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					return true
				}
			} else {
				cancel()
			}
		} else {
			cancel()
		}
		if m.ctx.Err() != nil {
			return false
		}
		if !m.sleep(serviceHealthInterval) {
			return false
		}
	}
}

func (m *ServiceManager) buildCommand(e *serviceEntry, listen string) (*exec.Cmd, error) {
	workdir := e.dir
	if e.spec.Workdir != "" && e.spec.Workdir != "." {
		full, err := SafeJoin(e.dir, e.spec.Workdir)
		if err != nil {
			return nil, err
		}
		workdir = full
	}
	if err := os.MkdirAll(e.dataDir, 0o750); err != nil {
		return nil, fmt.Errorf("plugin data dir: %w", err)
	}
	cmd := exec.CommandContext(m.ctx, e.spec.Command[0], e.spec.Command[1:]...)
	cmd.Dir = workdir
	env := serviceBaseEnv(e.spec.Env)
	for key, value := range e.spec.Env {
		env = append(env, key+"="+value)
	}
	env = append(env,
		"BD_PLUGIN_ID="+e.pluginID,
		"BD_PLUGIN_NAME="+e.pluginName,
		"BD_PLUGIN_VERSION="+e.version,
		"BD_PLUGIN_DATA_DIR="+e.dataDir,
		"BD_PLUGIN_LISTEN="+listen,
		"BD_PLUGIN_API_BASE=/api/plugins/"+e.pluginID,
	)
	cmd.Env = env
	return cmd, nil
}

// serviceBaseEnv keeps only the variables a child process needs to run
// binaries and scripts. The server's own environment (JWT secret, database
// DSNs, vault keys) is deliberately not inherited.
func serviceBaseEnv(overridden map[string]string) []string {
	allowed := map[string]bool{
		"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true,
		"COMSPEC": true, "TEMP": true, "TMP": true, "TMPDIR": true,
		"HOME": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"LANG": true, "LC_ALL": true, "TZ": true, "OS": true,
		"PROCESSOR_ARCHITECTURE": true, "NUMBER_OF_PROCESSORS": true,
		"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true,
	}
	skip := make(map[string]bool, len(overridden))
	for key := range overridden {
		skip[strings.ToUpper(key)] = true
	}
	seen := make(map[string]bool, len(allowed))
	out := make([]string, 0, len(allowed))
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(name)
		if !allowed[upper] || seen[upper] || skip[upper] {
			continue
		}
		seen[upper] = true
		out = append(out, kv)
	}
	return out
}

func freeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected listener address %s", ln.Addr())
	}
	return addr.Port, nil
}

func (m *ServiceManager) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-m.ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > serviceRestartMax {
		d = serviceRestartMax
	}
	return d
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

type serviceLogWriter struct {
	prefix string
}

func (w serviceLogWriter) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\r\n"), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && len(line) <= 4000 {
			log.Printf("%s %s", w.prefix, line)
		}
	}
	return len(p), nil
}
