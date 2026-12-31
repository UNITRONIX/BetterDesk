package hostexec

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
	"github.com/unitronix/betterdesk-server/internal/hostproto"
)

var _ InstanceManager = (*HostdClient)(nil)

func testHostexecTLSPair(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "desk.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"desk.example.com"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}

// perCallHostd dials an in-memory fake daemon for every invoke, exercising the
// real signing/framing pipeline for each managed-instance method.
func perCallHostd(t *testing.T, replyFor func(env *hostproto.Envelope) *hostproto.Reply) *HostdClient {
	t.Helper()
	return &HostdClient{
		key:    hostdTestKey,
		socket: "test",
		command: func(ctx context.Context, socket string) (net.Conn, error) {
			client, server := net.Pipe()
			fakeHostd(t, server, replyFor)
			return client, nil
		},
	}
}

func TestHostdInstanceClientRejectsBadInputBeforeDial(t *testing.T) {
	client := &HostdClient{
		key:    hostdTestKey,
		socket: "test",
		command: func(ctx context.Context, socket string) (net.Conn, error) {
			t.Fatal("invalid input must be refused before dialing hostd")
			return nil, nil
		},
	}
	ctx := context.Background()
	dir := t.TempDir()
	base := filepath.Join(dir, ".env")
	traversal := dir + string(filepath.Separator) + ".." + string(filepath.Separator) + filepath.Base(dir) + string(filepath.Separator) + ".env"
	certPEM, keyPEM := testHostexecTLSPair(t)
	_, otherKey := testHostexecTLSPair(t)

	if _, err := client.InstanceReadConfig(ctx, "relative/.env"); err == nil {
		t.Fatal("relative read path accepted")
	}
	if _, err := client.InstanceReadConfig(ctx, traversal); err == nil {
		t.Fatal("uncleaned traversal read path accepted")
	}
	if _, err := client.InstanceWriteConfig(ctx, base, map[string]string{"SIGNAL_PORT": "70000"}); err == nil {
		t.Fatal("out-of-range port accepted")
	}
	if _, err := client.InstanceWriteConfig(ctx, base, map[string]string{"DATABASE_URL": "postgres://x"}); err == nil {
		t.Fatal("non-allowlisted key accepted")
	}
	if _, err := client.InstanceWriteConfig(ctx, base, map[string]string{}); err == nil {
		t.Fatal("empty vars accepted")
	}
	if _, err := client.InstanceWriteTLS(ctx, hostops.InstanceTLSRequest{
		CertPath: filepath.Join(dir, "cert.pem"), KeyPath: filepath.Join(dir, "key.pem"),
		CertPEM: certPEM, KeyPEM: otherKey,
	}); err == nil {
		t.Fatal("mismatched PEM pair accepted")
	}
	same := filepath.Join(dir, "both.pem")
	if _, err := client.InstanceWriteTLS(ctx, hostops.InstanceTLSRequest{CertPath: same, KeyPath: same, CertPEM: certPEM, KeyPEM: keyPEM}); err == nil {
		t.Fatal("same cert/key path accepted")
	}
	if _, err := client.InstanceRestore(ctx, hostops.InstanceRestore{Target: "relative", BackupPath: "/tmp/x"}); err == nil {
		t.Fatal("relative restore target accepted")
	}
	if _, err := client.InstanceRestore(ctx, hostops.InstanceRestore{Target: base, BackupPath: traversal}); err == nil {
		t.Fatal("traversal restore backup accepted")
	}
}

func TestHostdInstanceRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	base := filepath.Join(dir, ".env")
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")
	backup := base + ".bak-1"
	certPEM, keyPEM := testHostexecTLSPair(t)

	var actions []string
	replyFor := func(env *hostproto.Envelope) *hostproto.Reply {
		actions = append(actions, env.Action)
		switch env.Action {
		case hostops.ActionInstanceCapabilities:
			res, _ := json.Marshal(map[string]any{
				"configPaths": []string{base},
				"tlsCertPath": certPath, "tlsKeyPath": keyPath,
				"services": []string{"betterdesk-console", "betterdesk-server"},
			})
			return &hostproto.Reply{Success: true, Result: res}
		case hostops.ActionInstanceReadConfig:
			var payload struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.Path != base {
				t.Errorf("read payload = %s", env.Payload)
			}
			res, _ := json.Marshal(map[string]any{
				"path": base, "exists": true,
				"values": map[string]string{"PUBLIC_SERVER_ID": "desk.example.com"},
			})
			return &hostproto.Reply{Success: true, Result: res}
		case hostops.ActionInstanceWriteConfig:
			var payload struct {
				Path string            `json:"path"`
				Vars map[string]string `json:"vars"`
			}
			if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.Path != base {
				t.Errorf("write payload = %s", env.Payload)
			}
			if payload.Vars["PUBLIC_SERVER_ID"] != "new.example.com" || payload.Vars["SIGNAL_PORT"] != "21117" {
				t.Errorf("write vars = %v", payload.Vars)
			}
			res, _ := json.Marshal(map[string]any{
				"path": base, "backupPath": backup,
				"keys": []string{"PUBLIC_SERVER_ID", "SIGNAL_PORT"}, "changed": true,
			})
			return &hostproto.Reply{Success: true, Result: res}
		case hostops.ActionInstanceRestore:
			var payload struct {
				Target     string `json:"target"`
				BackupPath string `json:"backupPath"`
				Remove     bool   `json:"remove"`
			}
			if err := json.Unmarshal(env.Payload, &payload); err != nil || payload.Target != base {
				t.Errorf("restore payload = %s", env.Payload)
			}
			res, _ := json.Marshal(map[string]any{"target": base, "restoredFrom": backup})
			return &hostproto.Reply{Success: true, Result: res}
		case hostops.ActionInstanceWriteTLS:
			var payload struct {
				CertPath string `json:"certPath"`
				KeyPath  string `json:"keyPath"`
				CertPEM  string `json:"certPem"`
				KeyPEM   string `json:"keyPem"`
			}
			if err := json.Unmarshal(env.Payload, &payload); err != nil {
				t.Errorf("tls payload decode: %v", err)
			}
			if payload.CertPath != certPath || payload.KeyPath != keyPath || payload.CertPEM != certPEM || payload.KeyPEM != keyPEM {
				t.Errorf("tls payload mismatch")
			}
			res, _ := json.Marshal(map[string]any{
				"certPath": certPath, "keyPath": keyPath,
				"certBackupPath": certPath + ".bak-1", "keyBackupPath": keyPath + ".bak-1",
			})
			return &hostproto.Reply{Success: true, Result: res}
		default:
			t.Errorf("unexpected action %s", env.Action)
			return &hostproto.Reply{Success: false, Code: "action_not_allowlisted"}
		}
	}
	client := perCallHostd(t, replyFor)

	caps, err := client.InstanceCapabilities(ctx)
	if err != nil || len(caps.ConfigPaths) != 1 || caps.TLSCertPath != certPath || len(caps.Services) != 2 {
		t.Fatalf("capabilities = %+v err=%v", caps, err)
	}
	read, err := client.InstanceReadConfig(ctx, base)
	if err != nil || !read.Exists || read.Values["PUBLIC_SERVER_ID"] != "desk.example.com" {
		t.Fatalf("read = %+v err=%v", read, err)
	}
	write, err := client.InstanceWriteConfig(ctx, base, map[string]string{"PUBLIC_SERVER_ID": "new.example.com", "SIGNAL_PORT": "21117"})
	if err != nil || !write.Changed || write.BackupPath != backup || len(write.Keys) != 2 {
		t.Fatalf("write = %+v err=%v", write, err)
	}
	restore, err := client.InstanceRestore(ctx, hostops.InstanceRestore{Target: base, BackupPath: backup})
	if err != nil || restore.RestoredFrom != backup {
		t.Fatalf("restore = %+v err=%v", restore, err)
	}
	tlsRes, err := client.InstanceWriteTLS(ctx, hostops.InstanceTLSRequest{
		CertPath: certPath, KeyPath: keyPath, CertPEM: certPEM, KeyPEM: keyPEM,
	})
	if err != nil || tlsRes.CertBackupPath != certPath+".bak-1" {
		t.Fatalf("tls = %+v err=%v", tlsRes, err)
	}
	if len(actions) != 5 {
		t.Fatalf("actions = %v", actions)
	}
}

func TestHostdInstanceNotConfiguredError(t *testing.T) {
	client := perCallHostd(t, func(env *hostproto.Envelope) *hostproto.Reply {
		return &hostproto.Reply{Success: false, Code: "instance_not_configured", Reason: "managed instance operations are not configured on this host"}
	})
	_, err := client.InstanceCapabilities(context.Background())
	if !errors.Is(err, ErrInstanceNotConfigured) {
		t.Fatalf("err = %v, want ErrInstanceNotConfigured", err)
	}
	if !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err text = %v", err)
	}
	_, err = client.InstanceWriteConfig(context.Background(), filepath.Join(t.TempDir(), ".env"), map[string]string{"SIGNAL_PORT": "21117"})
	if !errors.Is(err, ErrInstanceNotConfigured) {
		t.Fatalf("write err = %v, want ErrInstanceNotConfigured", err)
	}
}

func TestBrokerClientDoesNotProvideInstanceManager(t *testing.T) {
	if _, ok := any(&BrokerClient{}).(InstanceManager); ok {
		t.Fatal("the JS broker predates managed-instance actions and must not be treated as an InstanceManager")
	}
	// Sanity: absolute path validation accepts a real OS-absolute path.
	if err := checkInstancePath("path", filepath.Join(os.TempDir(), ".env")); err != nil {
		t.Fatalf("valid absolute path refused: %v", err)
	}
}
