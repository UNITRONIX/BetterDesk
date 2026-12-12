package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostproto"
)

var testKey = bytes.Repeat([]byte{0xab}, 32)

func signEnvelope(t *testing.T, action string, payload map[string]any, mutate func(*hostproto.Envelope)) []byte {
	t.Helper()
	var raw json.RawMessage
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		raw = encoded
	}
	env := hostproto.Envelope{
		Proto: hostproto.ProtocolVersion, ID: "req-1", TS: time.Now().UnixMilli(),
		Nonce: fmt.Sprintf("n-%d", time.Now().UnixNano()), Action: action, Payload: raw,
	}
	canonical, err := hostproto.CanonicalRequest(env.ID, env.Action, env.TS, env.Nonce, env.Payload)
	if err != nil {
		t.Fatal(err)
	}
	env.Sig = hostproto.Sign(testKey, canonical)
	if mutate != nil {
		mutate(&env)
	}
	out, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func newDaemon() (*daemon, *[]string) {
	var calls []string
	cfg := &Config{
		ServiceUser: "betterdesk", ServiceUserUID: 996,
		AllowRestart:  []string{"betterdesk-server", "betterdesk-console"},
		AllowStop:     []string{"betterdesk-server"},
		SystemctlPath: "/usr/bin/systemctl",
	}
	d := &daemon{cfg: cfg, system: func(ctx context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return "", nil
	}}
	return d, &calls
}

func TestAuthenticateTable(t *testing.T) {
	nonces := hostproto.NewNonceSet(64)
	cases := []struct {
		name string
		buf  []byte
		code string
	}{
		{"valid", signEnvelope(t, "check", nil, nil), ""},
		{"garbage", []byte("not json"), "bad_envelope"},
		{"empty", nil, "bad_envelope"},
		{"wrong-proto", signEnvelope(t, "check", nil, func(e *hostproto.Envelope) { e.Proto = 42 }), "bad_envelope"},
		{"missing-nonce", signEnvelope(t, "check", nil, func(e *hostproto.Envelope) { e.Nonce = "" }), "bad_envelope"},
		{"stale", signEnvelope(t, "check", nil, func(e *hostproto.Envelope) { e.TS = time.Now().Add(-2 * time.Hour).UnixMilli() }), "stale_timestamp"},
		{"future", signEnvelope(t, "check", nil, func(e *hostproto.Envelope) { e.TS = time.Now().Add(2 * time.Hour).UnixMilli() }), "stale_timestamp"},
		{"bad-signature", signEnvelope(t, "check", nil, func(e *hostproto.Envelope) { e.Sig = strings.Repeat("0", 64) }), "bad_signature"},
		{"tampered-action", signEnvelope(t, "check", nil, func(e *hostproto.Envelope) { e.Action = "restart" }), "bad_signature"},
		{"tampered-payload", signEnvelope(t, "restart", map[string]any{"service": "betterdesk-console"},
			func(e *hostproto.Envelope) { e.Payload = json.RawMessage(`{"service":"evil"}`) }), "bad_signature"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := newDaemon()
			_, reply := authenticate(d, testKey, nonces, tc.buf)
			if tc.code == "" {
				if reply != nil {
					t.Fatalf("valid envelope refused: %+v", reply)
				}
				return
			}
			if reply == nil || reply.Code != tc.code {
				t.Fatalf("reply = %+v, want code %q", reply, tc.code)
			}
			if reply.Success {
				t.Fatal("failure reply marked success")
			}
		})
	}
}

func TestAuthenticateRejectsReplay(t *testing.T) {
	d, _ := newDaemon()
	nonces := hostproto.NewNonceSet(64)
	buf := signEnvelope(t, "daemon_reload", nil, nil)
	if _, reply := authenticate(d, testKey, nonces, buf); reply != nil {
		t.Fatalf("first use refused: %+v", reply)
	}
	_, reply := authenticate(d, testKey, nonces, buf)
	if reply == nil || reply.Code != "replayed" {
		t.Fatalf("replay reply = %+v, want code replayed", reply)
	}
}

func TestHandleActions(t *testing.T) {
	t.Run("check", func(t *testing.T) {
		d, _ := newDaemon()
		res, code, _ := d.handle("check", nil)
		if code != "" {
			t.Fatalf("check refused: %s", code)
		}
		if res["hostdVersion"] == "" || res["hostdVersion"] != hostdVersion() {
			t.Fatalf("check version = %v", res["hostdVersion"])
		}
		acts, _ := res["actions"].([]string)
		if len(acts) != 4 {
			t.Fatalf("actions = %v", acts)
		}
	})
	t.Run("restart-allowlisted", func(t *testing.T) {
		d, calls := newDaemon()
		payload := json.RawMessage(`{"service":"betterdesk-console"}`)
		if _, code, _ := d.handle("restart", payload); code != "" {
			t.Fatalf("allowed restart refused: %s", code)
		}
		if len(*calls) != 1 || (*calls)[0] != "restart betterdesk-console" {
			t.Fatalf("systemctl calls = %v", *calls)
		}
	})
	t.Run("restart-not-allowlisted", func(t *testing.T) {
		d, calls := newDaemon()
		if _, code, _ := d.handle("restart", json.RawMessage(`{"service":"ssh"}`)); code != codeNotAllowlisted {
			t.Fatalf("code = %s", code)
		}
		if len(*calls) != 0 {
			t.Fatalf("systemctl ran for a denied service: %v", *calls)
		}
	})
	t.Run("stop-uses-its-own-list", func(t *testing.T) {
		d, calls := newDaemon()
		if _, code, _ := d.handle("stop", json.RawMessage(`{"service":"betterdesk-console"}`)); code != codeNotAllowlisted {
			t.Fatalf("console stop code = %s, want not allowlisted", code)
		}
		if _, code, _ := d.handle("stop", json.RawMessage(`{"service":"betterdesk-server"}`)); code != "" {
			t.Fatalf("server stop refused: %s", code)
		}
		if len(*calls) != 1 || (*calls)[0] != "stop betterdesk-server" {
			t.Fatalf("calls = %v", *calls)
		}
	})
	t.Run("bad-payload", func(t *testing.T) {
		d, _ := newDaemon()
		if _, code, _ := d.handle("restart", json.RawMessage(`"x"`)); code != codeBadPayload {
			t.Fatalf("code = %s", code)
		}
	})
	t.Run("unknown-action", func(t *testing.T) {
		d, calls := newDaemon()
		if _, code, _ := d.handle("write_env", nil); code != codeUnknownAction {
			t.Fatalf("code = %s", code)
		}
		if len(*calls) != 0 {
			t.Fatal("unknown action reached systemctl")
		}
	})
	t.Run("systemctl-failure", func(t *testing.T) {
		d, _ := newDaemon()
		d.system = func(ctx context.Context, args ...string) (string, error) {
			return "Failed to restart", fmt.Errorf("exit status 1")
		}
		_, code, reason := d.handle("restart", json.RawMessage(`{"service":"betterdesk-server"}`))
		if code != codeCommandFailed {
			t.Fatalf("code = %s", code)
		}
		if !strings.Contains(reason, "Failed to restart") {
			t.Fatalf("reason = %q", reason)
		}
	})
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("good.json", `{"serviceUser":"betterdesk","serviceUserUid":996,
		"allowRestart":["betterdesk-server"],"allowStop":["betterdesk-server"]}`)
	cfg, err := loadConfig(good)
	if err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	if cfg.KeyPath != "/etc/betterdesk/hostd.key" || cfg.SystemctlPath == "" {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	for _, tc := range []struct{ name, body string }{
		{"no-user", `{"serviceUserUid":996,"allowRestart":["a"]}`},
		{"root-only-uid", `{"serviceUser":"betterdesk","serviceUserUid":0,"allowRestart":["a"]}`},
		{"empty-restart", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":[]}`},
		{"unsafe-unit", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a b"]}`},
		{"flag-unit", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["-all"]}`},
		{"unsafe-stop", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"],"allowStop":["rm;rf"]}`},
		{"trailing", `{"serviceUser":"betterdesk","serviceUserUid":996,"allowRestart":["a"]} {}`},
		{"not-json", `nope`},
		{"array", `[1,2]`},
	} {
		p := write(tc.name+".json", tc.body)
		if _, err := loadConfig(p); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
	// A SID-bearing config is valid on hosts without a numeric uid (Windows).
	sid := write("sid.json", `{"serviceUser":"NT AUTHORITY\\SYSTEM","serviceUserSid":"S-1-5-18","allowRestart":["a"]}`)
	if _, err := loadConfig(sid); err != nil {
		t.Fatalf("sid config refused: %v", err)
	}
	if _, err := loadConfig(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestValidUnitName(t *testing.T) {
	for _, name := range []string{"betterdesk-server", "bd@1.service", "a_b-c.9"} {
		if !validUnitName(name) {
			t.Fatalf("%q rejected", name)
		}
	}
	for _, name := range []string{"", "-x", "a b", "a;b", "a|b", "a/b", "a\nb", strings.Repeat("x", 129)} {
		if validUnitName(name) {
			t.Fatalf("%q accepted", name)
		}
	}
}

func TestSecretRedaction(t *testing.T) {
	raw := `{"password":"hunter2","keep":"ok","DB_URL":"postgres://x"}`
	got := trimAudit(raw)
	if !strings.Contains(got, `"<redacted>"`) || strings.Contains(got, "hunter2") || strings.Contains(got, "postgres://x") {
		t.Fatalf("redaction failed: %s", got)
	}
	if !strings.Contains(got, `"keep":"ok"`) {
		t.Fatalf("benign field dropped: %s", got)
	}
	long := trimAudit(strings.Repeat("z", 500))
	if len(long) != 240 {
		t.Fatalf("trim length = %d", len(long))
	}
}
