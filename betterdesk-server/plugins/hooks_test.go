package plugins

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/webhooks"
)

type receivedHook struct {
	header http.Header
	body   []byte
}

func newHookReceiver(t *testing.T, status int) (*httptest.Server, <-chan receivedHook) {
	t.Helper()
	ch := make(chan receivedHook, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- receivedHook{header: r.Header.Clone(), body: body}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

func hookTestRegistry(t *testing.T, eventsList []string, url, secret string) *Registry {
	t.Helper()
	root := t.TempDir()
	m := baseManifest("hook-plugin")
	m.Pages = nil
	m.Hooks = &HookManifest{Events: eventsList, URL: url, Secret: secret}
	writePluginDir(t, root, "hook-plugin", m, nil)
	reg := Load(root)
	if reg.Count() != 1 {
		t.Fatalf("hook plugin failed to load: %#v", reg.Plugins())
	}
	return reg
}

func waitHook(t *testing.T, ch <-chan receivedHook, timeout time.Duration) receivedHook {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(timeout):
		t.Fatalf("no hook delivery within %s", timeout)
		return receivedHook{}
	}
}

func TestHookDeliveryIsSignedAndFiltered(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	srv, ch := newHookReceiver(t, http.StatusNoContent)
	reg := hookTestRegistry(t, []string{"peer_online"}, srv.URL+"/hook", secret)

	bus := events.NewBus()
	runner := reg.StartHooks(t.Context(), bus)
	if runner == nil {
		t.Fatal("StartHooks returned nil for a plugin with hooks")
	}
	defer runner.Stop()

	// An event outside the subscription list must not be delivered.
	bus.Publish(events.Event{Type: events.EventPeerOffline, Data: map[string]string{"peer_id": "0"}})
	select {
	case got := <-ch:
		t.Fatalf("unsubscribed event was delivered: %s", got.body)
	case <-time.After(150 * time.Millisecond):
	}

	bus.Publish(events.Event{Type: events.EventPeerOnline, Data: map[string]string{"peer_id": "12345", "hostname": "pc"}})
	got := waitHook(t, ch, 2*time.Second)

	if got.header.Get("X-BetterDesk-Plugin") != "hook-plugin" {
		t.Fatalf("plugin header = %q", got.header.Get("X-BetterDesk-Plugin"))
	}
	if got.header.Get("X-BetterDesk-Event") != "peer_online" {
		t.Fatalf("event header = %q", got.header.Get("X-BetterDesk-Event"))
	}
	sig := got.header.Get(webhooks.SignatureHeader)
	if !webhooks.VerifyHeader(secret, sig, got.body, time.Now(), 5*time.Minute) {
		t.Fatalf("signature header %q did not verify for body %s", sig, got.body)
	}

	var payload webhooks.Payload
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatalf("payload is not JSON: %v (%s)", err, got.body)
	}
	if payload.Event != "peer_online" || payload.ID == "" || payload.OccurredAt == "" {
		t.Fatalf("payload = %#v", payload)
	}
	var data map[string]string
	if err := json.Unmarshal(payload.Data, &data); err != nil {
		t.Fatalf("payload data: %v", err)
	}
	if data["peer_id"] != "12345" {
		t.Fatalf("payload data = %#v", data)
	}

	runner.Stop()
	if count := bus.Count(); count != 0 {
		t.Fatalf("bus still has %d subscriber(s) after Stop", count)
	}
	runner.Stop() // idempotent
}

func TestHookWildcardReceivesEveryEvent(t *testing.T) {
	const secret = "abcdef0123456789abcdef0123456789"
	srv, ch := newHookReceiver(t, http.StatusOK)
	reg := hookTestRegistry(t, []string{"*"}, srv.URL+"/hook", secret)

	bus := events.NewBus()
	runner := reg.StartHooks(t.Context(), bus)
	if runner == nil {
		t.Fatal("StartHooks returned nil")
	}
	defer runner.Stop()

	bus.Publish(events.Event{Type: events.EventTicketCreated, Data: map[string]string{"ticket": "1"}})
	first := waitHook(t, ch, 2*time.Second)
	if first.header.Get("X-BetterDesk-Event") != "ticket_created" {
		t.Fatalf("event header = %q", first.header.Get("X-BetterDesk-Event"))
	}
	bus.Publish(events.Event{Type: events.EventType("custom_event")})
	second := waitHook(t, ch, 2*time.Second)
	if second.header.Get("X-BetterDesk-Event") != "custom_event" {
		t.Fatalf("event header = %q", second.header.Get("X-BetterDesk-Event"))
	}
	var payload webhooks.Payload
	if err := json.Unmarshal(second.body, &payload); err != nil {
		t.Fatalf("payload JSON: %v", err)
	}
	if string(payload.Data) != "{}" {
		t.Fatalf("nil event data should serialize as {}, got %s", payload.Data)
	}
}

func TestHookFailureDoesNotStopDelivery(t *testing.T) {
	const secret = "abcdef0123456789abcdef0123456789"
	srv, ch := newHookReceiver(t, http.StatusInternalServerError)
	reg := hookTestRegistry(t, []string{"peer_online"}, srv.URL+"/hook", secret)

	bus := events.NewBus()
	runner := reg.StartHooks(t.Context(), bus)
	if runner == nil {
		t.Fatal("StartHooks returned nil")
	}
	defer runner.Stop()

	for i := 0; i < 3; i++ {
		bus.Publish(events.Event{Type: events.EventPeerOnline})
	}
	for i := 0; i < 3; i++ {
		waitHook(t, ch, 2*time.Second)
	}
}

func TestStartHooksWithoutHooks(t *testing.T) {
	root := t.TempDir()
	writePluginDir(t, root, "plain", baseManifest("plain-plugin"), map[string]string{"page.html": "<p>plain</p>"})
	reg := Load(root)
	if runner := reg.StartHooks(t.Context(), events.NewBus()); runner != nil {
		t.Fatal("StartHooks returned a runner for a registry without hooks")
	}
}
