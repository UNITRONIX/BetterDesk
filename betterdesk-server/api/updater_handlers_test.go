package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/hostexec"
)

// fakeGitHub serves the two endpoints the updater check hits: branch HEAD and
// the local...remote compare.
func fakeGitHub(t *testing.T, headSha string, compare map[string]any) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/commits/", func(w http.ResponseWriter, r *http.Request) {
		if headSha == "" {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"sha":%q}`, headSha)
	})
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/compare/", func(w http.ResponseWriter, r *http.Request) {
		if compare == nil {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(compare); err != nil {
			t.Errorf("write compare: %v", err)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func updaterTestServer(t *testing.T, apiBase, localSha string) *Server {
	t.Helper()
	dir := t.TempDir()
	if localSha != "" {
		if err := os.WriteFile(filepath.Join(dir, ".update_sha"), []byte(localSha+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATA_DIR", dir)
	t.Setenv("BETTERDESK_UPDATE_API", apiBase)
	t.Setenv("BETTERDESK_UPDATE_REPO", "UNITRONIX/BetterDesk")
	t.Setenv("HOST_UPDATE_MODE", "")
	t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "")
	return hostOpsServer(t, nil)
}

func doUpdaterCheck(t *testing.T, srv *Server) (map[string]any, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleUpdaterCheck(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/check", nil))
	return decodeBody(t, rec), rec
}

func TestUpdaterCheckReportsDeltaAndCounts(t *testing.T) {
	compare := map[string]any{
		"ahead_by": 4,
		"files": []any{
			map[string]any{"filename": "betterdesk-server/api/server.go"},
			map[string]any{"filename": "web-nodejs/assets/js/app.js"},
			map[string]any{"filename": "web-nodejs/templates/x.html"},
			map[string]any{"filename": "scripts/update-cli.js"},
			map[string]any{"filename": "docker/compose.yaml"},
			map[string]any{"filename": "betterdesk.sh"},
			map[string]any{"filename": "README.md"},
		},
	}
	srv := updaterTestServer(t, fakeGitHub(t, "remotesha1", compare).URL, "localsha1")
	body, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK {
		t.Fatalf("check: %d %s", rec.Code, rec.Body.String())
	}
	if body["ok"] != true || body["upToDate"] != false || body["code"] != nil {
		t.Fatalf("check basics: %+v", body)
	}
	if body["localSha"] != "localsha1" || body["remoteSha"] != "remotesha1" {
		t.Fatalf("shas: %+v", body)
	}
	if body["aheadBy"] != float64(4) || body["owner"] != "node" || body["mode"] != "off" {
		t.Fatalf("meta: %+v", body)
	}
	changed, _ := body["changed"].(map[string]any)
	if changed["server"] != float64(1) || changed["console"] != float64(2) ||
		changed["scripts"] != float64(3) || changed["other"] != float64(1) {
		t.Fatalf("counts: %+v", body["changed"])
	}
	if body["filesTruncated"] == true {
		t.Fatalf("small compare list flagged truncated")
	}
	if body["channel"] != "stable" {
		t.Fatalf("channel: %+v", body)
	}

	// The status endpoint replays the cached check without new network I/O.
	rec = httptest.NewRecorder()
	srv.handleUpdaterStatus(rec, httptest.NewRequest(http.MethodGet, "/api/system/updater/status", nil))
	status := decodeBody(t, rec)
	last, _ := status["lastCheck"].(map[string]any)
	if status["applyStage"] != "h2" || status["apply"] != nil || last == nil || last["remoteSha"] != "remotesha1" {
		t.Fatalf("status: %+v", status)
	}
}

func TestUpdaterCheckDevBranchChannel(t *testing.T) {
	t.Setenv("UPDATE_GITHUB_BRANCH", "dev")
	srv := updaterTestServer(t, fakeGitHub(t, "h", map[string]any{"ahead_by": 1, "files": []any{}}).URL, "l")
	body, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK || body["branch"] != "dev" || body["channel"] != "development" {
		t.Fatalf("dev branch: %d %+v", rec.Code, body)
	}
}

func TestUpdaterCheckUpToDate(t *testing.T) {
	srv := updaterTestServer(t, fakeGitHub(t, "samesha", nil).URL, "samesha")
	body, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK || body["upToDate"] != true || body["ok"] != true {
		t.Fatalf("up to date: %d %+v", rec.Code, body)
	}
	if body["code"] != nil {
		t.Fatalf("up to date should carry no code: %+v", body)
	}
}

func TestUpdaterCheckBaselineUnknown(t *testing.T) {
	srv := updaterTestServer(t, fakeGitHub(t, "remote1", nil).URL, "")
	body, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK || body["code"] != "baseline_unknown" || body["upToDate"] != false {
		t.Fatalf("baseline: %d %+v", rec.Code, body)
	}
	if body["remoteSha"] != "remote1" {
		t.Fatalf("baseline should still record head: %+v", body)
	}
}

func TestUpdaterCheckFetchFailure(t *testing.T) {
	srv := updaterTestServer(t, fakeGitHub(t, "", nil).URL, "local1")
	body, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusBadGateway || body["code"] != "updater_fetch_failed" {
		t.Fatalf("fetch failure: %d %+v", rec.Code, body)
	}
}

func TestUpdaterCheckCompareUnavailable(t *testing.T) {
	// Head resolves but the compare call fails: the delta is reported unknown,
	// not as a hard failure.
	srv := updaterTestServer(t, fakeGitHub(t, "remote2", nil).URL, "local2")
	body, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK || body["code"] != "compare_unavailable" || body["ok"] != true {
		t.Fatalf("compare unavailable: %d %+v", rec.Code, body)
	}
	if body["remoteSha"] != "remote2" {
		t.Fatalf("compare unavailable lost head: %+v", body)
	}
}

func TestUpdaterCheckImageBased(t *testing.T) {
	srv := updaterTestServer(t, fakeGitHub(t, "", nil).URL, "local3")
	t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "true")
	body, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK || body["code"] != "image_based_update" || body["imageBased"] != true {
		t.Fatalf("image based: %d %+v", rec.Code, body)
	}

	// Install and rollback refuse with the image-specific code, not pending_h2.
	rec = httptest.NewRecorder()
	srv.handleUpdaterInstall(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/install", nil))
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "image_based_update" {
		t.Fatalf("image install: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.handleUpdaterRollback(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/rollback", nil))
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "image_based_update" {
		t.Fatalf("image rollback: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpdaterApplyModeOff(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	srv := hostOpsServer(t, nil) // HOST_UPDATE_MODE unset/empty by test env default
	t.Setenv("HOST_UPDATE_MODE", "")
	rec := httptest.NewRecorder()
	srv.handleUpdaterInstall(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/install", nil))
	if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "host_mode_off" {
		t.Fatalf("install mode off: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.handleUpdaterRollback(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/rollback", nil))
	if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "host_mode_off" {
		t.Fatalf("rollback mode off: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpdaterApplyPendingGuidance(t *testing.T) {
	// A hostd-mode runner without the UpdateApplier surface is a stale daemon:
	// the refusal names the file actions instead of offering host commands.
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("HOST_UPDATE_MODE", "hostd")
	runner := &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}}
	srv := hostOpsServer(t, runner)

	rec := httptest.NewRecorder()
	srv.handleUpdaterInstall(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/install", nil))
	body := decodeBody(t, rec)
	if rec.Code != http.StatusConflict || body["code"] != "updater_install_needs_hostd" {
		t.Fatalf("install needs hostd: %d %+v", rec.Code, body)
	}
	if msg, _ := body["message"].(string); !strings.Contains(msg, "file actions") {
		t.Fatalf("install message should name the file actions: %q", msg)
	}

	rec = httptest.NewRecorder()
	srv.handleUpdaterRollback(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/rollback", nil))
	body = decodeBody(t, rec)
	if rec.Code != http.StatusConflict || body["code"] != "updater_rollback_needs_hostd" {
		t.Fatalf("rollback needs hostd: %d %+v", rec.Code, body)
	}

	// Broker mode keeps the honest pending refusal with the pasteable commands.
	t.Setenv("HOST_UPDATE_MODE", "broker")
	srv = hostOpsServer(t, &stubRunner{availability: hostexec.Availability{Path: "broker", Applicable: true, Available: true}})
	rec = httptest.NewRecorder()
	srv.handleUpdaterInstall(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/install", nil))
	body = decodeBody(t, rec)
	if rec.Code != http.StatusConflict || body["code"] != "updater_install_pending_h2" {
		t.Fatalf("install pending: %d %+v", rec.Code, body)
	}
	commands, _ := body["commands"].(map[string]any)
	if commands["cli"] == nil || commands["installer"] == nil {
		t.Fatalf("install commands: %+v", body["commands"])
	}
}

func TestUpdaterCheckReusesFreshCache(t *testing.T) {
	var hits int
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/commits/", func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, `{"sha":"remote9"}`)
	})
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/compare/", func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, `{"ahead_by":2,"files":[{"filename":"README.md"}]}`)
	})
	github := httptest.NewServer(mux)
	t.Cleanup(github.Close)
	srv := updaterTestServer(t, github.URL, "local9")

	first, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK || first["cached"] == true || hits != 2 {
		t.Fatalf("first check: %d cached=%v hits=%d", rec.Code, first["cached"], hits)
	}
	second, rec := doUpdaterCheck(t, srv)
	if rec.Code != http.StatusOK || second["cached"] != true || hits != 2 {
		t.Fatalf("cached replay: %d cached=%v hits=%d", rec.Code, second["cached"], hits)
	}
	if second["remoteSha"] != "remote9" || second["aheadBy"] != float64(2) {
		t.Fatalf("cached replay lost the payload: %+v", second)
	}
	rec = httptest.NewRecorder()
	srv.handleUpdaterCheck(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/check",
		strings.NewReader(`{"force":true}`)))
	if rec.Code != http.StatusOK || hits != 4 {
		t.Fatalf("forced check should refetch: %d hits=%d", rec.Code, hits)
	}
}

func TestUpdaterFailureIsNotCached(t *testing.T) {
	var hits int
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/commits/", func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "rate limited", http.StatusForbidden)
	})
	github := httptest.NewServer(mux)
	t.Cleanup(github.Close)
	srv := updaterTestServer(t, github.URL, "local10")
	if _, rec := doUpdaterCheck(t, srv); rec.Code != http.StatusBadGateway {
		t.Fatalf("first: %d", rec.Code)
	}
	if _, rec := doUpdaterCheck(t, srv); rec.Code != http.StatusBadGateway || hits != 2 {
		t.Fatalf("failures must not be replayed: %d hits=%d", rec.Code, hits)
	}
}

func TestUpdaterApplyBrokerUnavailableFailsClosed(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("HOST_UPDATE_MODE", "broker")
	srv := hostOpsServer(t, &stubRunner{availErr: hostexec.ErrUnavailable})
	rec := httptest.NewRecorder()
	srv.handleUpdaterInstall(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/install", nil))
	if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "host_path_unavailable" {
		t.Fatalf("stale path: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpdaterHostGuidanceSanity(t *testing.T) {
	// The commands block must never carry raw newlines or secrets; message and
	// stage keys are part of the panel contract.
	srv := hostOpsServer(t, nil)
	t.Setenv("HOST_UPDATE_MODE", "broker")
	body := srv.updaterHostGuidance(httptest.NewRequest(http.MethodPost, "/x", nil), "install")
	if body["applyStage"] != "h1" {
		t.Fatalf("stage: %+v", body)
	}
	commands, ok := body["commands"].(map[string]string)
	if !ok || strings.ContainsAny(commands["cli"], "\n") {
		t.Fatalf("commands shape: %#v", body["commands"])
	}
}
