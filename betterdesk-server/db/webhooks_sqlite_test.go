package db

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func webhookTestDB(t *testing.T) *SQLiteDB {
	t.Helper()
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "webhooks.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

func TestWebhookEndpointCRUDSQLite(t *testing.T) {
	database := webhookTestDB(t)
	now := time.Now().UTC().Format(time.RFC3339)
	endpoint := &WebhookEndpoint{
		ID: "wh-1", CompanyGUID: "comp-a", Name: "Ops hook", URL: "https://sink.example/hook",
		Secret: "whsec_1", Events: []string{EventDeviceOnlineName, EventTicketCreatedName}, Enabled: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := database.CreateWebhookEndpoint(endpoint); err != nil {
		t.Fatal(err)
	}
	got, err := database.GetWebhookEndpoint("wh-1")
	if err != nil || got == nil {
		t.Fatalf("get: %v (%v)", got, err)
	}
	if got.Name != "Ops hook" || got.Secret != "whsec_1" || !got.Enabled {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	if len(got.Events) != 2 || got.Events[0] != "device.online" {
		t.Fatalf("events round-trip: %+v", got.Events)
	}
	missing, err := database.GetWebhookEndpoint("nope")
	if err != nil || missing != nil {
		t.Fatalf("missing endpoint = %+v err = %v", missing, err)
	}

	got.Enabled = false
	got.ConsecutiveFail = 3
	got.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := database.UpdateWebhookEndpoint(got); err != nil {
		t.Fatal(err)
	}
	again, err := database.GetWebhookEndpoint("wh-1")
	if err != nil || again.Enabled || again.ConsecutiveFail != 3 {
		t.Fatalf("update round-trip: %+v err=%v", again, err)
	}

	second := &WebhookEndpoint{ID: "wh-2", CompanyGUID: "comp-b", Name: "B", URL: "https://sink.example/b", Secret: "s2", Events: []string{}, Enabled: true, CreatedAt: now, UpdatedAt: now}
	if err := database.CreateWebhookEndpoint(second); err != nil {
		t.Fatal(err)
	}
	list, err := database.ListWebhookEndpoints()
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %d err = %v", len(list), err)
	}
	if err := database.DeleteWebhookEndpoint("wh-2"); err != nil {
		t.Fatal(err)
	}
	list, _ = database.ListWebhookEndpoints()
	if len(list) != 1 {
		t.Fatalf("after delete list = %d", len(list))
	}
}

func TestWebhookDeliveriesAndOutcomeSQLite(t *testing.T) {
	database := webhookTestDB(t)
	now := time.Now().UTC()
	endpoint := &WebhookEndpoint{ID: "wh-1", Name: "A", URL: "https://sink.example", Secret: "s", Events: []string{"device.online"}, Enabled: true, CreatedAt: now.Format(time.RFC3339), UpdatedAt: now.Format(time.RFC3339)}
	if err := database.CreateWebhookEndpoint(endpoint); err != nil {
		t.Fatal(err)
	}
	past := now.Add(-time.Hour).Format(time.RFC3339)
	future := now.Add(24 * time.Hour).Format(time.RFC3339)
	if err := database.InsertWebhookDelivery(&WebhookDelivery{ID: "d-past", EndpointID: "wh-1", EventID: "e1", Event: "device.online", Payload: "{}", Status: "pending", NextAt: past, CreatedAt: past}); err != nil {
		t.Fatal(err)
	}
	if err := database.InsertWebhookDelivery(&WebhookDelivery{ID: "d-future", EndpointID: "wh-1", EventID: "e2", Event: "device.online", Payload: "{}", Status: "pending", NextAt: future, CreatedAt: past}); err != nil {
		t.Fatal(err)
	}
	due, err := database.DueWebhookDeliveries(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != "d-past" {
		t.Fatalf("due = %+v, want only d-past", due)
	}
	due[0].Status = "delivered"
	due[0].Attempts = 1
	due[0].DeliveredAt = now.Format(time.RFC3339)
	due[0].ResponseCode = 200
	if err := database.CompleteWebhookDelivery(due[0]); err != nil {
		t.Fatal(err)
	}
	recent, err := database.RecentWebhookDeliveries("wh-1", 5)
	if err != nil || len(recent) != 2 {
		t.Fatalf("recent = %d err = %v", len(recent), err)
	}
	pending, delivered, failed, err := database.WebhookDeliveryCounts("wh-1")
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 || delivered != 1 || failed != 0 {
		t.Fatalf("counts = %d/%d/%d", pending, delivered, failed)
	}

	// Outcome bookkeeping: failures accumulate, success resets, threshold disables.
	for i := 0; i < 2; i++ {
		disabled, err := database.ApplyWebhookOutcome("wh-1", false, now.Format(time.RFC3339), 3)
		if err != nil || disabled {
			t.Fatalf("failure %d: disabled=%v err=%v", i, disabled, err)
		}
	}
	if _, err := database.ApplyWebhookOutcome("wh-1", true, now.Format(time.RFC3339), 3); err != nil {
		t.Fatal(err)
	}
	after, _ := database.GetWebhookEndpoint("wh-1")
	if after.ConsecutiveFail != 0 || !after.Enabled || after.LastSuccessAt == "" {
		t.Fatalf("success did not reset: %+v", after)
	}
	for i := 0; i < 3; i++ {
		disabled, err := database.ApplyWebhookOutcome("wh-1", false, now.Format(time.RFC3339), 3)
		if err != nil {
			t.Fatal(err)
		}
		if disabled != (i == 2) {
			t.Fatalf("disable threshold at %d: %v", i, disabled)
		}
	}
	after, _ = database.GetWebhookEndpoint("wh-1")
	if after.Enabled || after.DisabledReason != "auto_disabled_failures" {
		t.Fatalf("auto-disable state: %+v", after)
	}

	// Deleting the endpoint cascades to its delivery rows.
	if err := database.DeleteWebhookEndpoint("wh-1"); err != nil {
		t.Fatal(err)
	}
	recent, _ = database.RecentWebhookDeliveries("wh-1", 5)
	if len(recent) != 0 {
		t.Fatalf("deliveries survived endpoint delete: %d", len(recent))
	}
}

// TestWebhookPruneDeliveriesSQLite pins the retention sweep (review #6): the
// newest keep-per-endpoint rows survive, everything older is deleted, per
// endpoint independently.
func TestWebhookPruneDeliveriesSQLite(t *testing.T) {
	database := webhookTestDB(t)
	base := time.Now().UTC().Add(-time.Hour)
	for _, endpointID := range []string{"wh-a", "wh-b"} {
		if err := database.CreateWebhookEndpoint(&WebhookEndpoint{ID: endpointID, Name: endpointID, URL: "https://sink.example", Secret: "s", Events: []string{"device.online"}, Enabled: true, CreatedAt: base.Format(time.RFC3339), UpdatedAt: base.Format(time.RFC3339)}); err != nil {
			t.Fatal(err)
		}
	}
	// 5 rows for wh-a, 3 for wh-b, distinct created_at timestamps.
	for i := 0; i < 5; i++ {
		at := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		if err := database.InsertWebhookDelivery(&WebhookDelivery{ID: "a-" + strconv.Itoa(i), EndpointID: "wh-a", EventID: "e", Event: "device.online", Payload: "{}", Status: "delivered", NextAt: at, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		at := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		if err := database.InsertWebhookDelivery(&WebhookDelivery{ID: "b-" + strconv.Itoa(i), EndpointID: "wh-b", EventID: "e", Event: "device.online", Payload: "{}", Status: "delivered", NextAt: at, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}

	pruned, err := database.PruneWebhookDeliveries(2)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 4 { // 3 excess for wh-a + 1 excess for wh-b
		t.Fatalf("pruned = %d, want 4", pruned)
	}
	recent, _ := database.RecentWebhookDeliveries("wh-a", 10)
	if len(recent) != 2 || recent[0].ID != "a-4" || recent[1].ID != "a-3" {
		t.Fatalf("wh-a survivors = %+v, want a-4 and a-3", recent)
	}
	recent, _ = database.RecentWebhookDeliveries("wh-b", 10)
	if len(recent) != 2 || recent[0].ID != "b-2" || recent[1].ID != "b-1" {
		t.Fatalf("wh-b survivors = %+v, want b-2 and b-1", recent)
	}
	// Pruning below the floor is a no-op sweep.
	if pruned, err := database.PruneWebhookDeliveries(2); err != nil || pruned != 0 {
		t.Fatalf("second sweep = %d err = %v, want 0/no-op", pruned, err)
	}
	if pruned, err := database.PruneWebhookDeliveries(0); err != nil || pruned != 0 {
		t.Fatalf("zero keep = %d err = %v, want no-op", pruned, err)
	}
}

const (
	EventDeviceOnlineName  = "device.online"
	EventTicketCreatedName = "ticket.created"
)
