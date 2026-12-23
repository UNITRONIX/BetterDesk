package api

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/events"
)

// drainBus counts event types that arrived since the last call. Poll-based to
// absorb the async bus hand-off; returns immediately once quiet.
func waitBusCount(t *testing.T, ch chan events.Event, want map[string]int, timeout time.Duration) map[string]int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	counts := map[string]int{}
	for len(counts) < len(want) || time.Now().Before(deadline) {
		select {
		case evt, ok := <-ch:
			if !ok {
				return counts
			}
			counts[string(evt.Type)]++
		case <-time.After(60 * time.Millisecond):
			if allReached(counts, want) {
				return counts
			}
		}
		if time.Now().After(deadline) {
			break
		}
	}
	return counts
}

func allReached(counts, want map[string]int) bool {
	for typ, n := range want {
		if counts[typ] < n {
			return false
		}
	}
	return true
}

// TestTicketWorkflowBusEmissions proves the chokepoint mapping end to end on
// the panel routes, including the conflict rule: a rejected mutation (409)
// must not announce anything on the bus.
func TestTicketWorkflowBusEmissions(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19971)
	bus := events.NewBus()
	srv.SetEventBus(bus)
	sub := bus.Subscribe("")
	defer bus.Unsubscribe(sub)

	create := func(title string) int64 {
		resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/tickets", map[string]any{
			"title": title, "description": "d", "priority": "low", "category": "other",
		})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d %#v", title, resp.StatusCode, body)
		}
		return int64(body["ticket"].(map[string]any)["id"].(float64))
	}
	for _, seed := range []struct{ name, level string }{
		{"emit-writer-a", "write"},
		{"emit-writer-b", "write"},
	} {
		createTrustUser(t, srv, seed.name, auth.RoleUser, seed.level)
	}

	create("Quiet probe") // drain any startup chatter
	waitBusCount(t, sub.Ch, map[string]int{}, 300*time.Millisecond)

	id := create("Emitter ticket")
	counts := waitBusCount(t, sub.Ch, map[string]int{"ticket_created": 1}, 2*time.Second)
	if counts["ticket_created"] != 1 {
		t.Fatalf("create emissions = %#v, want one ticket_created", counts)
	}

	// Start (lead takeover) → one ticket_assigned, no status event (no explicit
	// status field in the mutation).
	path := fmt.Sprintf("/api/panel/tickets/%d/start", id)
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, path, "emit-writer-a", auth.RoleUser, "emit-a-start", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("start A = %d", resp.StatusCode)
	}
	counts = waitBusCount(t, sub.Ch, map[string]int{"ticket_assigned": 1}, 2*time.Second)
	if counts["ticket_assigned"] != 1 || counts["ticket_status_changed"] != 0 {
		t.Fatalf("start emissions = %#v", counts)
	}

	// Public comment rides the ticket_chat stream; internal notes use their own
	// type and must not appear as ticket_chat.
	commentPath := fmt.Sprintf("/api/panel/tickets/%d/comments", id)
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, commentPath, "emit-writer-a", auth.RoleUser, "emit-a-c1", map[string]any{"body": "public note"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("public comment = %d", resp.StatusCode)
	}
	counts = waitBusCount(t, sub.Ch, map[string]int{"ticket_chat": 1}, 2*time.Second)
	if counts["ticket_chat"] != 1 {
		t.Fatalf("comment emissions = %#v", counts)
	}

	// Conflict: second writer tries to take the ticket → 409 and zero new
	// events (this is the no-double-emit-on-rejection property).
	quiet := drainMap(sub.Ch)
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, path, "emit-writer-b", auth.RoleUser, "emit-b-start", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("start B = %d, want 409", resp.StatusCode)
	}
	time.Sleep(400 * time.Millisecond)
	if resp2, _ := doTrustJSON(t, srv, base, http.MethodPatch, fmt.Sprintf("/api/panel/tickets/%d", id), "emit-writer-b", auth.RoleUser, "emit-b-status", map[string]any{"status": "closed"}); resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign patch = %d, want 403", resp2.StatusCode)
	}
	time.Sleep(400 * time.Millisecond)
	if leaked := drainMap(sub.Ch); len(leaked) != 0 {
		t.Fatalf("rejected mutations emitted on the bus: %#v (baseline %#v)", leaked, quiet)
	}

	// Status transition by the lead → exactly one ticket_status_changed.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPatch, fmt.Sprintf("/api/panel/tickets/%d", id), "emit-writer-a", auth.RoleUser, "emit-a-status", map[string]any{"status": "resolved"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("lead patch = %d", resp.StatusCode)
	}
	counts = waitBusCount(t, sub.Ch, map[string]int{"ticket_status_changed": 1}, 2*time.Second)
	if counts["ticket_status_changed"] != 1 {
		t.Fatalf("status emissions = %#v", counts)
	}
}

func drainMap(ch chan events.Event) map[string]int {
	out := map[string]int{}
	for {
		select {
		case evt, ok := <-ch:
			if !ok {
				return out
			}
			out[string(evt.Type)]++
		default:
			return out
		}
	}
}
