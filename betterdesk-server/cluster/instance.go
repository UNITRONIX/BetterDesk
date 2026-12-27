package cluster

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

var instanceIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ValidInstanceID reports whether id is a safe instance identifier.
func ValidInstanceID(id string) bool {
	return instanceIDPattern.MatchString(strings.TrimSpace(id))
}

func newInstanceUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// ResolveInstanceID returns the stable instance identifier: the explicit env
// value when set, otherwise a UUID persisted beside the key file.
func ResolveInstanceID(keyFile, envID string) (string, error) {
	if id := strings.TrimSpace(envID); id != "" {
		if !ValidInstanceID(id) {
			return "", fmt.Errorf("cluster: invalid INSTANCE_ID %q (allowed: letters, digits, . _ -; max 64 chars)", id)
		}
		return id, nil
	}
	path := filepath.Join(keyDir(keyFile), "instance-id")
	if data, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(data)); ValidInstanceID(id) {
			return id, nil
		}
	}
	id, err := newInstanceUUID()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(keyDir(keyFile), 0o700); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(id+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return id, nil
}

// DefaultInstanceName picks the initial operator-facing name: INSTANCE_NAME,
// then the host name, then "server".
func DefaultInstanceName(envName string) string {
	name := strings.TrimSpace(envName)
	if name == "" {
		if h, err := os.Hostname(); err == nil {
			name = strings.TrimSpace(h)
		}
	}
	if name == "" {
		name = "server"
	}
	if len([]rune(name)) > 80 {
		name = string([]rune(name)[:80])
	}
	return name
}

// LocalInstance describes the registration of the running process.
type LocalInstance struct {
	ID              string
	Name            string
	Role            string
	Status          string
	ServerPublicKey string
	OpPublicKey     string
}

// RegisterLocalInstance registers or refreshes this process in the shared
// instance registry. Existing operator state (name, role, capabilities) is
// preserved by the store.
func RegisterLocalInstance(database db.Database, cfg *config.Config, local LocalInstance, version string) error {
	store, ok := database.(db.ClusterStore)
	if !ok {
		return nil
	}
	hostname, _ := os.Hostname()
	role := local.Role
	if role == "" {
		role = db.InstanceRoleMember
	}
	status := local.Status
	if status == "" {
		status = db.InstanceStatusActive
	}
	inst := &db.ServerInstance{
		ID:              local.ID,
		Name:            local.Name,
		Hostname:        hostname,
		Version:         version,
		Mode:            cfg.Mode,
		InternalURL:     cfg.ClusterAdvertiseURL,
		PublicURL:       cfg.PublicAPIURL,
		Role:            role,
		Status:          status,
		ServerPublicKey: local.ServerPublicKey,
		OpPublicKey:     local.OpPublicKey,
		CredentialEpoch: 1,
	}
	if role == db.InstanceRolePrimary {
		inst.Capabilities = append([]string{}, db.AllClusterCapabilities...)
	} else {
		inst.Capabilities = append([]string{}, db.DefaultMemberCapabilities...)
	}
	_, err := store.RegisterServerInstance(inst)
	return err
}

// StartHeartbeat refreshes this instance's last_heartbeat_at until ctx ends
// or the instance is no longer active (for example after remote revocation).
func StartHeartbeat(ctx context.Context, database db.Database, cfg *config.Config, id, version string, onRevoked func()) {
	store, ok := database.(db.ClusterStore)
	if !ok || id == "" {
		return
	}
	interval := cfg.ClusterHeartbeatInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	hostname, _ := os.Hostname()
	beat := func() bool {
		err := store.HeartbeatServerInstance(id, version, hostname, cfg.Mode, cfg.ClusterAdvertiseURL, cfg.PublicAPIURL)
		if err == nil {
			return true
		}
		if errors.Is(err, db.ErrInstanceNotActive) {
			log.Printf("cluster: instance %s is no longer active (revoked); heartbeat stopped", id)
			if onRevoked != nil {
				onRevoked()
			}
			return false
		}
		log.Printf("cluster: heartbeat failed: %v", err)
		return true
	}
	beat()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !beat() {
				return
			}
		}
	}
}

// MarkInstanceStopped records a graceful shutdown so other instances can tell
// a planned stop from a crash.
func MarkInstanceStopped(database db.Database, id string) {
	if id == "" {
		return
	}
	if store, ok := database.(db.ClusterStore); ok {
		_ = store.MarkServerInstanceStopped(id)
	}
}
