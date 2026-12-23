package hostexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

// fakeRunner captures the exact argv and stdin the client would pass to sudo.
func fakeRunner(t *testing.T, reply func(req hostops.Request) (any, error)) (*BrokerClient, *[]string, *[]hostops.Request) {
	t.Helper()
	var argv []string
	var payloads []hostops.Request
	return &BrokerClient{
		nodePath:   "/usr/bin/node",
		brokerPath: hostops.BrokerPath,
		command: func(_ context.Context, name string, args []string, stdin []byte) ([]byte, error) {
			argv = append(argv, strings.Join(append([]string{name}, args...), " "))
			var req hostops.Request
			if err := json.Unmarshal(stdin, &req); err != nil {
				return nil, fmt.Errorf("bad stdin json: %w", err)
			}
			payloads = append(payloads, req)
			out, err := reply(req)
			encoded, marshalErr := json.Marshal(out)
			if marshalErr != nil {
				return nil, marshalErr
			}
			if err != nil {
				// runCommand returns stdout even on exit-1 because the broker
				// prints structured refusals there.
				return encoded, err
			}
			return encoded, nil
		},
	}, &argv, &payloads
}

func ok(action string) map[string]any {
	return map[string]any{"success": true, "action": action, "version": hostops.BrokerProtocolVersion}
}

func TestModeFromEnv(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"", ModeOff}, {"broker", ModeBroker}, {" HOSTD ", ModeHostd}, {"nonsense", ModeOff},
	} {
		t.Setenv(ModeEnv, tc.raw)
		if got := Mode(); got != tc.want {
			t.Fatalf("Mode(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestNewForModeOff(t *testing.T) {
	t.Setenv(ModeEnv, "")
	if _, err := NewForMode(ModeOff); !errors.Is(err, ErrModeOff) {
		t.Fatalf("off mode error = %v, want ErrModeOff", err)
	}
	// The hostd path is only unavailable when the key is missing, and a host
	// that runs the daemon has one installed. Point the lookup at a path that
	// cannot exist so the assertion holds on a checkout and on a deployed host
	// alike.
	t.Setenv("HOSTD_KEY", filepath.Join(t.TempDir(), "absent.key"))
	if _, err := NewForMode(ModeHostd); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("hostd without an installed key = %v, want ErrUnavailable", err)
	}
}

func TestBrokerArgvMatchesSudoers(t *testing.T) {
	client, argv, payloads := fakeRunner(t, func(req hostops.Request) (any, error) { return ok(req.Action), nil })
	if err := client.Restart(context.Background(), "betterdesk-console"); err != nil {
		t.Fatal(err)
	}
	// sudoers matches this argv byte for byte (linux-ensure-console-user.js).
	want := "sudo -n /usr/bin/node " + hostops.BrokerPath
	if len(*argv) != 1 || (*argv)[0] != want {
		t.Fatalf("argv = %q, want %q", *argv, want)
	}
	if len(*payloads) != 1 || (*payloads)[0].Action != "restart" || (*payloads)[0].Service != "betterdesk-console" {
		t.Fatalf("payload = %+v", *payloads)
	}
}

func TestBrokerServiceAllowlists(t *testing.T) {
	client, _, payloads := fakeRunner(t, func(req hostops.Request) (any, error) { return ok(req.Action), nil })
	if err := client.Restart(context.Background(), "ssh"); err == nil || !strings.Contains(err.Error(), "not allowlisted") {
		t.Fatalf("restart ssh = %v, want allowlist error", err)
	}
	if err := client.Stop(context.Background(), "betterdesk-console"); err == nil || !strings.Contains(err.Error(), "not allowlisted for stop") {
		t.Fatalf("stop console = %v, want stop-allowlist error", err)
	}
	if len(*payloads) != 0 {
		t.Fatalf("allowlist rejections must not reach sudo: %+v", *payloads)
	}
}

func TestBrokerRefusalJSONOnExitOne(t *testing.T) {
	// The broker prints {success:false,error} on stdout with exit code 1.
	client, _, _ := fakeRunner(t, func(_ hostops.Request) (any, error) {
		return map[string]any{"success": false, "error": "Service is not allowlisted"},
			errors.New("exit status 1")
	})
	err := client.Stop(context.Background(), "betterdesk-server")
	if err == nil || err.Error() != "Service is not allowlisted" {
		t.Fatalf("refusal surfaced as %v, want broker error text", err)
	}
}

func TestBrokerTransportErrorMapsToUnavailable(t *testing.T) {
	client, _, _ := fakeRunner(t, func(_ hostops.Request) (any, error) {
		return nil, errors.New("sudo: command not found")
	})
	if _, err := client.Availability(context.Background()); !errors.Is(err, ErrNotApplicable) && !errors.Is(err, ErrUnavailable) {
		// On non-linux CI Availability short-circuits with ErrNotApplicable,
		// which is also acceptable here.
		t.Fatalf("availability error = %v, want ErrUnavailable or ErrNotApplicable", err)
	}
	if err := client.DaemonReload(context.Background()); !strings.Contains(err.Error(), "command not found") {
		t.Fatalf("reload error = %v, want broker reason text", err)
	}
}

func TestBrokerStaleVersion(t *testing.T) {
	if !BrokerApplicable() {
		t.Skip("stale-broker negotiation is a Linux path")
	}
	client, _, _ := fakeRunner(t, func(req hostops.Request) (any, error) {
		return map[string]any{"success": true, "action": req.Action, "version": 4}, nil
	})
	info, err := client.Availability(context.Background())
	if !errors.Is(err, ErrStaleBroker) || !info.Stale || info.Version != 4 {
		t.Fatalf("stale negotiation: info=%+v err=%v", info, err)
	}
}

func TestDeployCheckDecodesGate(t *testing.T) {
	client, _, _ := fakeRunner(t, func(req hostops.Request) (any, error) {
		return map[string]any{
			"success": true, "action": req.Action, "version": hostops.BrokerProtocolVersion,
			"allowed": false, "reason": "Go server runs as root",
		}, nil
	})
	check, err := client.InspectDeploy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if check.Allowed || check.Reason != "Go server runs as root" {
		t.Fatalf("deploy check = %+v", check)
	}
}

func TestDeployRequiresAbsoluteSource(t *testing.T) {
	client, _, payloads := fakeRunner(t, func(req hostops.Request) (any, error) { return ok(req.Action), nil })
	if _, err := client.DeployServerBinary(context.Background(), "relative/path", "abc", 10); err == nil {
		t.Fatal("relative source accepted")
	}
	if _, err := client.DeployServerBinary(context.Background(), "/tmp/x", "", 10); err == nil {
		t.Fatal("missing checksum accepted")
	}
	if _, err := client.DeployServerBinary(context.Background(), "/tmp/x", "abc", 0); err == nil {
		t.Fatal("missing size accepted")
	}
	if len(*payloads) != 0 {
		t.Fatalf("invalid source reached sudo: %+v", *payloads)
	}
}

func TestDeployCarriesChecksumIdentity(t *testing.T) {
	client, _, payloads := fakeRunner(t, func(req hostops.Request) (any, error) {
		return map[string]any{
			"success": true, "action": req.Action, "version": hostops.BrokerProtocolVersion,
			"targetPath": "/usr/local/bin/betterdesk-server", "backupPath": "/usr/local/bin/betterdesk-server.bak-1",
		}, nil
	})
	res, err := client.DeployServerBinary(context.Background(), "/tmp/staged", "deadbeef", 42)
	if err != nil {
		t.Fatal(err)
	}
	if res.TargetPath != "/usr/local/bin/betterdesk-server" {
		t.Fatalf("deploy result = %+v", res)
	}
	if len(*payloads) != 1 || (*payloads)[0].SHA256 != "deadbeef" || (*payloads)[0].Size != 42 {
		t.Fatalf("payload must carry the checksum identity: %+v", *payloads)
	}
}

func TestPayloadCap(t *testing.T) {
	client, _, _ := fakeRunner(t, func(req hostops.Request) (any, error) { return ok(req.Action), nil })
	huge := strings.Repeat("x", hostops.MaxPayloadBytes)
	if _, err := client.DeployServerBinary(context.Background(), "/tmp/"+huge, "abc", 10); err == nil ||
		!strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized payload error = %v, want cap message", err)
	}
}
