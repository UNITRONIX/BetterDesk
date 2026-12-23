package webhooks

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSignVerifyRoundTripAndVector(t *testing.T) {
	body := []byte(`{"id":"evt_1","event":"device.online"}`)
	at := time.Unix(1700000000, 0).UTC()
	header := Sign("whsec_test", body, at)
	// Exact documented signing string: HMAC_SHA256(secret, "<ts>.<body>").
	if !strings.HasPrefix(header, "t=1700000000,v1=") {
		t.Fatalf("header shape: %q", header)
	}
	if !VerifyHeader("whsec_test", header, body, at.Add(30*time.Second), 5*time.Minute) {
		t.Fatal("valid signature rejected")
	}
	if VerifyHeader("whsec_wrong", header, body, at, 5*time.Minute) {
		t.Fatal("wrong secret accepted")
	}
	if VerifyHeader("whsec_test", header, []byte("tampered"), at, 5*time.Minute) {
		t.Fatal("tampered body accepted")
	}
	if VerifyHeader("whsec_test", header, body, at.Add(10*time.Minute), 5*time.Minute) {
		t.Fatal("out-of-tolerance timestamp accepted")
	}
	if VerifyHeader("whsec_test", "garbage", body, at, 5*time.Minute) {
		t.Fatal("garbage header accepted")
	}
}

// TestSignFixedDigestVector pins one signing vector computed independently of
// this repository (node crypto, HMAC-SHA256 over "1700000000.{\"ping\":true}"
// with secret "whsec_fixed_vector"). Sign and Verify share a construction
// style, so a joint drift in the signing string would round-trip cleanly and
// pass every test here; this constant is the only guard against it.
func TestSignFixedDigestVector(t *testing.T) {
	body := []byte(`{"ping":true}`)
	at := time.Unix(1700000000, 0).UTC()
	want := "t=1700000000,v1=dd6ff6af7bf87f87568a2b702255c3776541ad2f60eaa8827fc67af68b91a4b3"
	if got := Sign("whsec_fixed_vector", body, at); got != want {
		t.Fatalf("Sign vector:\n got %s\nwant %s", got, want)
	}
	if !VerifyHeader("whsec_fixed_vector", want, body, at, 5*time.Minute) {
		t.Fatal("Verify rejects the pinned vector")
	}
}

func TestNewPayloadEnvelope(t *testing.T) {
	p, body, err := NewPayload(EventTicketCreated, map[string]any{"id": float64(7), "title": "x"}, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if p.Event != EventTicketCreated || !strings.HasPrefix(p.ID, "evt_") || p.OccurredAt != "2023-11-14T22:13:20Z" {
		t.Fatalf("envelope: %+v", p)
	}
	var round Payload
	if err := json.Unmarshal(body, &round); err != nil {
		t.Fatalf("body not valid JSON: %v", err)
	}
	if round.ID != p.ID || string(round.Data) != `{"id":7,"title":"x"}` {
		t.Fatalf("round trip: %+v body=%s", round, body)
	}
}

func TestValidEvent(t *testing.T) {
	for _, e := range AllEvents {
		if !ValidEvent(e) {
			t.Fatalf("catalog event %s not valid", e)
		}
	}
	if ValidEvent("device.teleported") {
		t.Fatal("unknown event accepted")
	}
}

func TestValidateTargetSSRF(t *testing.T) {
	cases := []struct {
		url    string
		allowP bool
		ok     bool
		why    string
	}{
		{"https://8.8.8.8/hook", false, true, "public ip"},
		{"http://8.8.8.8/hook", false, false, "plain https required"},
		{"http://127.0.0.1:9/hook", false, false, "loopback"},
		{"https://127.0.0.1/hook", false, false, "loopback https"},
		{"https://10.1.2.3/hook", false, false, "rfc1918"},
		{"https://192.168.0.116/hook", false, false, "rfc1918"},
		{"https://172.16.5.5/hook", false, false, "rfc1918"},
		{"https://169.254.169.254/latest/meta-data", false, false, "link-local metadata"},
		{"https://100.64.1.2/hook", false, false, "cgnat"},
		{"https://[::1]/hook", false, false, "v6 loopback"},
		{"https://[fd00::5]/hook", false, false, "ula"},
		{"https://user:pw@8.8.8.8/hook", false, false, "credentials"},
		{"ftp://8.8.8.8/x", false, false, "scheme"},
		{"not a url", false, false, "garbage"},
		{"http://127.0.0.1:9/hook", true, true, "opt-in loopback http"},
		{"https://169.254.169.254/x", true, true, "opt-in still allows"},
	}
	for _, tc := range cases {
		_, _, err := ValidateTargetURL(tc.url, tc.allowP)
		if tc.ok && err != nil {
			t.Errorf("%s (%s): unexpected refusal: %v", tc.url, tc.why, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s (%s): expected refusal", tc.url, tc.why)
		}
	}
}

func TestNewSecret(t *testing.T) {
	a, b := NewSecret(), NewSecret()
	if !strings.HasPrefix(a, "whsec_") || len(a) != len("whsec_")+48 || a == b {
		t.Fatalf("secret shape: %s / %s", a, b)
	}
}
