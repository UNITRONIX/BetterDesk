package webhooks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

// fakeStore is an in-memory Store for worker tests.
type fakeStore struct {
	mu        sync.Mutex
	endpoints map[string]*db.WebhookEndpoint
	order     []string
	delivery  map[string]*db.WebhookDelivery
	dlvOrder  []string
	inserts   int
	outcomes  []string // "id:ok" / "id:fail"
	now       time.Time
}

func newFakeStore(endpoints ...*db.WebhookEndpoint) *fakeStore {
	s := &fakeStore{
		endpoints: map[string]*db.WebhookEndpoint{},
		delivery:  map[string]*db.WebhookDelivery{},
		now:       time.Now().UTC(),
	}
	for _, e := range endpoints {
		s.AddEndpoint(e)
	}
	return s
}

func (s *fakeStore) AddEndpoint(e *db.WebhookEndpoint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endpoints[e.ID] = e
	s.order = append(s.order, e.ID)
}

func (s *fakeStore) ListWebhookEndpoints() ([]*db.WebhookEndpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*db.WebhookEndpoint, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.endpoints[id])
	}
	return out, nil
}

func (s *fakeStore) GetWebhookEndpoint(id string) (*db.WebhookEndpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.endpoints[id], nil
}

func (s *fakeStore) InsertWebhookDelivery(d *db.WebhookDelivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inserts++
	if _, exists := s.delivery[d.ID]; !exists {
		s.dlvOrder = append(s.dlvOrder, d.ID)
	}
	cp := *d
	s.delivery[d.ID] = &cp
	return nil
}

func (s *fakeStore) DueWebhookDeliveries(limit int) ([]*db.WebhookDelivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	due := s.now.Add(time.Minute)
	var ids []string
	for _, id := range s.dlvOrder {
		d := s.delivery[id]
		if d == nil { // pruned by the retention sweep
			continue
		}
		if d.Status != "pending" {
			continue
		}
		at, err := time.Parse(time.RFC3339, d.NextAt)
		if err == nil && at.After(due) {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) > limit {
		ids = ids[:limit]
	}
	out := make([]*db.WebhookDelivery, 0, len(ids))
	for _, id := range ids {
		cp := *s.delivery[id]
		out = append(out, &cp)
	}
	return out, nil
}

func (s *fakeStore) CompleteWebhookDelivery(d *db.WebhookDelivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *d
	s.delivery[d.ID] = &cp
	return nil
}

func (s *fakeStore) ApplyWebhookOutcome(endpointID string, success bool, at string, maxFailures int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	verdict := "fail"
	if success {
		verdict = "ok"
	}
	s.outcomes = append(s.outcomes, endpointID+":"+verdict)
	e := s.endpoints[endpointID]
	if e == nil {
		return false, nil
	}
	if success {
		e.ConsecutiveFail = 0
		return false, nil
	}
	e.ConsecutiveFail++
	if e.ConsecutiveFail >= maxFailures {
		e.Enabled = false
		e.DisabledReason = "auto_disabled_failures"
		return true, nil
	}
	return false, nil
}

// PruneWebhookDeliveries mirrors the SQL retention sweep: keep the newest
// keepPerEndpoint rows per endpoint (insertion order in this fake equals
// creation order), delete the rest.
func (s *fakeStore) PruneWebhookDeliveries(keepPerEndpoint int) (int64, error) {
	if keepPerEndpoint <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	perEndpoint := map[string][]string{}
	for _, id := range s.dlvOrder {
		d := s.delivery[id]
		perEndpoint[d.EndpointID] = append(perEndpoint[d.EndpointID], id)
	}
	var pruned int64
	for _, ids := range perEndpoint {
		if len(ids) <= keepPerEndpoint {
			continue
		}
		// ids are in insertion (oldest→newest) order; drop the oldest excess.
		for _, id := range ids[:len(ids)-keepPerEndpoint] {
			delete(s.delivery, id)
			pruned++
		}
	}
	return pruned, nil
}

func (s *fakeStore) deliveryRow(id string) *db.WebhookDelivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delivery[id]
}

func (s *fakeStore) allDeliveries() []*db.WebhookDelivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*db.WebhookDelivery, 0, len(s.dlvOrder))
	for _, id := range s.dlvOrder {
		d := s.delivery[id]
		if d == nil { // pruned by the retention sweep
			continue
		}
		cp := *d
		out = append(out, &cp)
	}
	return out
}

func (s *fakeStore) insertCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inserts
}

func testWorker(store Store, allowPrivate bool) *Worker {
	w := NewWorker(store, func() bool { return allowPrivate })
	w.Now = func() time.Time { return time.Now().UTC() }
	w.Logf = func(string, ...any) {}
	return w
}

func TestQueueEventSelectionAndNoDoubleEmit(t *testing.T) {
	subA := &db.WebhookEndpoint{ID: "a", Name: "A", URL: "https://sink.example/", Secret: "whsec_a", Events: []string{EventDeviceOnline}, Enabled: true}
	subB := &db.WebhookEndpoint{ID: "b", Name: "B", URL: "https://sink.example/", Secret: "whsec_b", Events: []string{EventDeviceOnline, EventTicketCreated}, Enabled: true}
	off := &db.WebhookEndpoint{ID: "c", Name: "C", URL: "https://sink.example/", Secret: "whsec_c", Events: []string{EventDeviceOnline}, Enabled: false}
	unsubscribed := &db.WebhookEndpoint{ID: "d", Name: "D", URL: "https://sink.example/", Secret: "whsec_d", Events: []string{EventOrgUpdated}, Enabled: true}
	store := newFakeStore(subA, subB, off, unsubscribed)
	w := testWorker(store, false)

	queued, err := w.QueueEvent(EventDeviceOnline, map[string]string{"peer_id": "P1"})
	if err != nil {
		t.Fatal(err)
	}
	if queued != 2 {
		t.Fatalf("queued = %d, want 2 (enabled + subscribed only)", queued)
	}
	if store.insertCount() != 2 {
		t.Fatalf("inserts = %d, want 2", store.insertCount())
	}

	// Retry processing must never re-queue: one pass against a failing sink
	// updates the two existing rows and inserts nothing new.
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer sink.Close()
	subA.URL = sink.URL
	subB.URL = sink.URL
	w2 := testWorker(store, true)
	w2.ProcessOnce(context.Background())
	if store.insertCount() != 2 {
		t.Fatalf("inserts after retry = %d, want 2 (retries never re-emit)", store.insertCount())
	}
	rows := store.allDeliveries()
	if len(rows) != 2 {
		t.Fatalf("delivery rows = %d, want 2", len(rows))
	}
	for _, d := range rows {
		if d.Status != "pending" || d.Attempts != 1 {
			t.Fatalf("row %s: status=%s attempts=%d, want pending/1", d.ID, d.Status, d.Attempts)
		}
	}
}

func TestQueueEventUnknownEvent(t *testing.T) {
	w := testWorker(newFakeStore(), false)
	if _, err := w.QueueEvent("nope.nope", nil); err == nil {
		t.Fatal("unknown event accepted")
	}
}

func TestProcessDeliveredWithSignature(t *testing.T) {
	type capture struct {
		header string
		body   []byte
		ctype  string
		ua     string
	}
	var mu sync.Mutex
	var got []capture
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, capture{
			header: r.Header.Get(SignatureHeader),
			body:   body,
			ctype:  r.Header.Get("Content-Type"),
			ua:     r.Header.Get("User-Agent"),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer sink.Close()

	endpoint := &db.WebhookEndpoint{ID: "e1", Name: "E", URL: sink.URL, Secret: "whsec_test", Events: []string{EventDeviceOnline}, Enabled: true}
	store := newFakeStore(endpoint)
	w := testWorker(store, true)
	if _, err := w.QueueEvent(EventDeviceOnline, map[string]string{"peer_id": "P1", "ip": "1.2.3.4"}); err != nil {
		t.Fatal(err)
	}
	if handled := w.ProcessOnce(context.Background()); handled != 1 {
		t.Fatalf("handled = %d, want 1", handled)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("sink posts = %d, want 1", len(got))
	}
	c := got[0]
	if c.ctype != "application/json" || c.ua != "BetterDesk-Webhooks/1" {
		t.Fatalf("headers: ctype=%q ua=%q", c.ctype, c.ua)
	}
	if !VerifyHeader(endpoint.Secret, c.header, c.body, time.Now(), 5*time.Minute) {
		t.Fatalf("signature verification failed for %q", c.header)
	}
	var p Payload
	if err := json.Unmarshal(c.body, &p); err != nil {
		t.Fatal(err)
	}
	if p.Event != EventDeviceOnline || !strings.HasPrefix(p.ID, "evt_") {
		t.Fatalf("payload envelope wrong: %+v", p)
	}
	var data map[string]string
	if err := json.Unmarshal(p.Data, &data); err != nil || data["peer_id"] != "P1" {
		t.Fatalf("payload data: %s (err %v)", p.Data, err)
	}
	row := store.deliveryRow("dlv_" + p.ID + "_e1")
	if row == nil || row.Status != "delivered" || row.DeliveredAt == "" || row.ResponseCode != http.StatusAccepted {
		t.Fatalf("row = %+v, want delivered", row)
	}
	for _, o := range store.outcomes {
		if o != "e1:ok" {
			t.Fatalf("outcome = %q, want e1:ok", o)
		}
	}
}

func TestProcessBackoffUntilExhausted(t *testing.T) {
	var hits int
	var mu sync.Mutex
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		http.Error(w, "nope", http.StatusBadGateway)
	}))
	defer sink.Close()

	endpoint := &db.WebhookEndpoint{ID: "e1", Name: "E", URL: sink.URL, Secret: "whsec_x", Events: []string{EventDeviceOffline}, Enabled: true}
	store := newFakeStore(endpoint)
	w := testWorker(store, true)
	w.Now = func() time.Time { return store.now }
	if _, err := w.QueueEvent(EventDeviceOffline, map[string]string{"peer_id": "P9"}); err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, d := range store.allDeliveries() {
		id = d.ID
	}
	wantBackoff := append(append([]time.Duration{}, BackoffSchedule...), 0)
	for attempt := 1; attempt <= len(BackoffSchedule)+1; attempt++ {
		if handled := w.ProcessOnce(context.Background()); handled != 1 {
			t.Fatalf("pass %d: handled = %d", attempt, handled)
		}
		row := store.deliveryRow(id)
		if row.Attempts != attempt {
			t.Fatalf("attempt %d: row.Attempts = %d", attempt, row.Attempts)
		}
		if attempt == len(BackoffSchedule)+1 {
			if row.Status != "exhausted" {
				t.Fatalf("final status = %q, want exhausted", row.Status)
			}
			break
		}
		if row.Status != "pending" {
			t.Fatalf("attempt %d: status = %q, want pending", attempt, row.Status)
		}
		next, err := time.Parse(time.RFC3339, row.NextAt)
		if err != nil {
			t.Fatal(err)
		}
		// NextAt is RFC3339-second precision; compare with a small tolerance.
		if want := store.now.Add(wantBackoff[attempt-1]); next.Sub(want) > 2*time.Second || want.Sub(next) > 2*time.Second {
			t.Fatalf("attempt %d: next = %s, want %s", attempt, next, want)
		}
		store.now = store.now.Add(7 * time.Hour)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != len(BackoffSchedule)+1 {
		t.Fatalf("sink hits = %d, want %d", hits, len(BackoffSchedule)+1)
	}
	// No further processing after exhaustion.
	if handled := w.ProcessOnce(context.Background()); handled != 0 {
		t.Fatalf("processed exhausted row: %d", handled)
	}
}

func TestProcessSkipsMissingOrDisabledEndpoint(t *testing.T) {
	ghost := &db.WebhookEndpoint{ID: "g", Name: "G", URL: "https://sink.example/", Secret: "whsec_g", Events: []string{EventOrgUpdated}, Enabled: true}
	off := &db.WebhookEndpoint{ID: "o", Name: "O", URL: "https://sink.example/", Secret: "whsec_o", Events: []string{EventOrgUpdated}, Enabled: true}
	store := newFakeStore(ghost, off)
	w := testWorker(store, false)
	if _, err := w.QueueEvent(EventOrgUpdated, map[string]string{"org_id": "1"}); err != nil {
		t.Fatal(err)
	}
	// Endpoint deleted before the worker got to it.
	store.mu.Lock()
	delete(store.endpoints, "g")
	store.order = []string{"o"}
	off.Enabled = false
	store.mu.Unlock()
	if handled := w.ProcessOnce(context.Background()); handled != 2 {
		t.Fatalf("handled = %d, want 2", handled)
	}
	for _, d := range store.allDeliveries() {
		if d.Status != "skipped" {
			t.Fatalf("row %s: status = %q, want skipped", d.ID, d.Status)
		}
	}
}

func TestProcessRevalidatesSSRFPerAttempt(t *testing.T) {
	// Stored endpoint points at loopback; the policy default (private targets
	// refused) must block it even though it was saved earlier.
	endpoint := &db.WebhookEndpoint{ID: "e1", Name: "E", URL: "http://127.0.0.1:9/hook", Secret: "whsec_x", Events: []string{EventDeviceOnline}, Enabled: true}
	store := newFakeStore(endpoint)
	w := testWorker(store, false)
	if _, err := w.QueueEvent(EventDeviceOnline, map[string]string{"peer_id": "P"}); err != nil {
		t.Fatal(err)
	}
	w.ProcessOnce(context.Background())
	row := store.allDeliveries()[0]
	if row.Status != "pending" || !strings.Contains(row.LastError, "target refused") {
		t.Fatalf("row = %+v, want pending with target refused", row)
	}
}

func TestAutoDisableAfterConsecutiveFailures(t *testing.T) {
	store := newFakeStore(&db.WebhookEndpoint{ID: "e1", Name: "E", URL: "http://127.0.0.1:9/x", Secret: "whsec_x", Events: []string{EventDeviceOnline}, Enabled: true})
	for i := 0; i < MaxConsecutiveFailures; i++ {
		e := store.endpoints["e1"]
		if !e.Enabled {
			t.Fatalf("disabled early at %d", i)
		}
		if disabled, err := store.ApplyWebhookOutcome("e1", false, store.now.Format(time.RFC3339), MaxConsecutiveFailures); err != nil {
			t.Fatal(err)
		} else if disabled != (i == MaxConsecutiveFailures-1) {
			t.Fatalf("iteration %d: disabled = %v", i, disabled)
		}
	}
	e := store.endpoints["e1"]
	if e.Enabled || e.DisabledReason != "auto_disabled_failures" {
		t.Fatalf("endpoint after threshold: %+v", e)
	}
}

func TestDeliverNowTestPing(t *testing.T) {
	var seen string
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = r.Header.Get(SignatureHeader) + "|" + string(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()
	endpoint := &db.WebhookEndpoint{ID: "e1", Name: "E", URL: sink.URL, Secret: "whsec_ping", Events: []string{EventDeviceOnline}, Enabled: true}
	w := testWorker(newFakeStore(endpoint), true)
	code, status, err := w.DeliverNow(context.Background(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if code != 200 || !strings.Contains(status, "200") {
		t.Fatalf("code = %d status = %q", code, status)
	}
	if seen == "" {
		t.Fatal("sink saw no request")
	}
	parts := strings.SplitN(seen, "|", 2)
	var p Payload
	if err := json.Unmarshal([]byte(parts[1]), &p); err != nil {
		t.Fatal(err)
	}
	if p.Event != EventTest {
		t.Fatalf("test ping event = %q", p.Event)
	}
	if !VerifyHeader(endpoint.Secret, parts[0], []byte(parts[1]), time.Now(), 5*time.Minute) {
		t.Fatal("test ping signature invalid")
	}
}

// TestQueueEventCompanyScoping pins the delivery scoping rule (review #1,
// WEBHOOKS.md §1): two orgs, two company endpoints — each receives only its
// own company's events; the platform endpoint receives everything, including
// untagged events that company endpoints never see.
func TestQueueEventCompanyScoping(t *testing.T) {
	compA := &db.WebhookEndpoint{ID: "ca", Name: "A", URL: "https://sink-a.example/", Secret: "whsec_a", CompanyGUID: "comp-a", Events: []string{EventTicketCreated, EventDeviceOnline}, Enabled: true}
	compB := &db.WebhookEndpoint{ID: "cb", Name: "B", URL: "https://sink-b.example/", Secret: "whsec_b", CompanyGUID: "comp-b", Events: []string{EventTicketCreated, EventDeviceOnline}, Enabled: true}
	platform := &db.WebhookEndpoint{ID: "pl", Name: "P", URL: "https://sink-p.example/", Secret: "whsec_p", CompanyGUID: "", Events: []string{EventTicketCreated, EventDeviceOnline}, Enabled: true}
	store := newFakeStore(compA, compB, platform)
	w := testWorker(store, false)

	queued, err := w.QueueEvent(EventTicketCreated, map[string]string{"company_guid": "comp-a", "ticket_id": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if queued != 2 {
		t.Fatalf("comp-a event queued %d, want 2 (comp-a + platform)", queued)
	}
	queued, err = w.QueueEvent(EventTicketCreated, map[string]string{"company_guid": "comp-b", "ticket_id": "2"})
	if err != nil {
		t.Fatal(err)
	}
	if queued != 2 {
		t.Fatalf("comp-b event queued %d, want 2 (comp-b + platform)", queued)
	}
	queued, err = w.QueueEvent(EventDeviceOnline, map[string]string{"peer_id": "P1"})
	if err != nil {
		t.Fatal(err)
	}
	if queued != 1 {
		t.Fatalf("untagged event queued %d, want 1 (platform only)", queued)
	}

	perEndpoint := map[string]int{}
	for _, d := range store.allDeliveries() {
		perEndpoint[d.EndpointID]++
	}
	if perEndpoint["ca"] != 1 || perEndpoint["cb"] != 1 || perEndpoint["pl"] != 3 {
		t.Fatalf("rows per endpoint = %v, want ca=1 cb=1 pl=3", perEndpoint)
	}
}

// TestAttemptRefusesRedirectEscapes proves the signed request never reaches a
// refused hop (review #2): a redirect to a private address under the default
// policy aborts the whole request, and a hop with URL credentials is refused
// even when private targets are allowed.
func TestAttemptRefusesRedirectEscapes(t *testing.T) {
	var sinkHits int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&sinkHits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+"/leak", http.StatusFound)
	}))
	defer redirector.Close()

	credRedirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://user:pass@"+strings.TrimPrefix(sink.URL, "http://")+"/leak", http.StatusFound)
	}))
	defer credRedirector.Close()

	// Default policy: the loopback sink behind the redirect is non-public.
	pinned := map[string][]string{"127.0.0.1": {"127.0.0.1"}}
	client := newAttemptClient(5*time.Second, false, pinned)
	defer client.CloseIdleConnections()
	if resp, err := client.Get(redirector.URL + "/go"); err == nil {
		resp.Body.Close()
		t.Fatal("redirect to a private hop was followed under the default policy")
	} else if !strings.Contains(err.Error(), "redirect target refused") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Even with private targets allowed, credential-bearing hops are refused.
	credClient := newAttemptClient(5*time.Second, true, map[string][]string{"127.0.0.1": {"127.0.0.1"}})
	defer credClient.CloseIdleConnections()
	if resp, err := credClient.Get(credRedirector.URL + "/go"); err == nil {
		resp.Body.Close()
		t.Fatal("credential-bearing redirect was followed")
	} else if !strings.Contains(err.Error(), "redirect target refused") {
		t.Fatalf("unexpected error: %v", err)
	}
	if hits := atomic.LoadInt32(&sinkHits); hits != 0 {
		t.Fatalf("refused hop received %d requests, want 0", hits)
	}
}

// TestAttemptClientPinsValidatedIPs proves the dial goes to the pre-validated
// address even when the hostname would resolve elsewhere (review #3): the
// hostname here does not resolve at all, so only pinning can reach the sink.
func TestAttemptClientPinsValidatedIPs(t *testing.T) {
	var hits int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()
	port := sink.URL[strings.LastIndex(sink.URL, ":")+1:]

	client := newAttemptClient(5*time.Second, true, map[string][]string{"sink.pinned.test": {"127.0.0.1"}})
	defer client.CloseIdleConnections()
	resp, err := client.Get("http://sink.pinned.test:" + port + "/hook")
	if err != nil {
		t.Fatalf("pinned dial failed (DNS must not be consulted for the target): %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("sink hits = %d, want 1", hits)
	}
}

// TestProcessOncePrunesDeliveryHistory pins the retention sweep (review #6):
// every pass keeps the newest RetainDeliveries rows per endpoint.
func TestProcessOncePrunesDeliveryHistory(t *testing.T) {
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()
	endpoint := &db.WebhookEndpoint{ID: "e1", Name: "E", URL: sink.URL, Secret: "whsec_p", Events: []string{EventDeviceOnline}, Enabled: true}
	store := newFakeStore(endpoint)
	w := testWorker(store, true)
	w.RetainDeliveries = 2
	for i := 0; i < 5; i++ {
		if _, err := w.QueueEvent(EventDeviceOnline, map[string]string{"i": strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if store.insertCount() != 5 {
		t.Fatalf("queued rows = %d, want 5", store.insertCount())
	}
	w.ProcessOnce(context.Background())
	rows := store.allDeliveries()
	if len(rows) != 2 {
		t.Fatalf("rows after sweep = %d, want 2", len(rows))
	}
	// The survivors are the two most recent queued events (i=3 and i=4).
	seen := map[string]bool{}
	for _, d := range rows {
		if d.Status != "delivered" {
			t.Fatalf("row %s status = %q, want delivered", d.ID, d.Status)
		}
		var p struct {
			Data map[string]string `json:"data"`
		}
		if err := json.Unmarshal([]byte(d.Payload), &p); err != nil {
			t.Fatal(err)
		}
		seen[p.Data["i"]] = true
	}
	if !seen["3"] || !seen["4"] || len(seen) != 2 {
		t.Fatalf("kept events = %v, want i=3 and i=4", seen)
	}
}
