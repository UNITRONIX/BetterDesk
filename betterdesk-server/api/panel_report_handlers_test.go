package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	servercrypto "github.com/unitronix/betterdesk-server/crypto"
)

func TestPanelReportEndpoints(t *testing.T) {
	_, base := panelGroupTestServer(t, 19981)

	response, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/reports/types", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("types status = %d, body = %#v", response.StatusCode, body)
	}
	types, ok := body["types"].([]any)
	if !ok || len(types) < 2 {
		t.Fatalf("expected at least two report types, got %#v", body["types"])
	}
	var seenDevices bool
	for _, entry := range types {
		if item, ok := entry.(map[string]any); ok && item["type"] == "devices" {
			seenDevices = true
		}
	}
	if !seenDevices {
		t.Fatalf("device report missing from %#v", types)
	}

	response, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/reports/generate", map[string]any{
		"type":    "devices",
		"filters": map[string]any{"limit": 10},
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("generate status = %d, body = %#v", response.StatusCode, body)
	}
	if body["label"] != "Device Summary" {
		t.Fatalf("generate label = %#v", body["label"])
	}
	if header, ok := body["header"].([]any); !ok || len(header) == 0 || header[0] != "id" {
		t.Fatalf("generate header = %#v", body["header"])
	}
	if _, ok := body["rows"].([]any); !ok {
		t.Fatalf("generate rows missing: %#v", body["rows"])
	}

	response, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/reports/generate", map[string]any{"type": "bogus"})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown type status = %d, body = %#v", response.StatusCode, body)
	}

	req, err := http.NewRequest(http.MethodGet, base+"/api/panel/reports/generate.csv?type=devices&limit=5", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("csv status = %d", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/csv") {
		t.Fatalf("csv content-type = %q", contentType)
	}
	if disposition := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(disposition, "attachment;") {
		t.Fatalf("csv disposition = %q", disposition)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "id,display_name,hostname") {
		t.Fatalf("csv header = %q", string(raw))
	}
}

func TestPanelKeysQR(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19982)
	kp, err := servercrypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	srv.SetKeyPair(kp)

	req, err := http.NewRequest(http.MethodGet, base+"/api/panel/keys/qr.png", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("qr status = %d", resp.StatusCode)
	}
	if contentType := resp.Header.Get("Content-Type"); contentType != "image/png" {
		t.Fatalf("qr content-type = %q", contentType)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("qr body is not a PNG (len %d)", len(raw))
	}
}
