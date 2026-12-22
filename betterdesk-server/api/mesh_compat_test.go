package api

// E0 step 9, part 2: the mesh surfaces an operator or a deployed MeshAgent reads.
//
// desktop_flow_test.go proves the relay carries a picture. This file pins the two HTTP
// endpoints around it, which are what a fleet is configured with and what a recording is
// retrieved through: the .msh agent configuration and the capture list/download pair.
//
// The .msh golden masks ServerID because it is the per-installation identity generated on
// first boot, not part of the format. Everything else is verbatim, including MeshType and
// the /agent.ashx suffix: a deployed agent that cannot parse this file is unreachable, and
// nothing in this repository can upgrade it.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/meshcentral"
	"github.com/unitronix/betterdesk-server/peer"
)

const meshMSHGolden = "testdata/mesh_msh.golden.txt"

// fixedMeshID is a valid 96-hex MeshID used so the golden pins the value the agent is
// configured with instead of one regenerated per run.
const fixedMeshID = "0x" +
	"7DAB41A42D04D4A5F1F10B6B6C8A9E2D5C4B3A291877665544332211FFEE0EDCB1A23F4567890ABCDEF0123456789ABC"

var serverIDLine = regexp.MustCompile(`(?m)^ServerID=[0-9A-Fa-f]+\n`)

func newTestMeshServer(t *testing.T) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mesh.db")
	database, err := db.OpenSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.MeshCentralEnabled = true
	cfg.MeshCoreVersion = "1.2.0"
	cfg.MeshAgentCertFile = filepath.Join(dir, "mesh_agent.pem")
	cfg.MeshAssetsDir = filepath.Join(dir, "assets-empty")
	cfg.DBPath = dbPath

	gw, err := meshcentral.NewGateway(cfg, database, peer.NewMap(), events.NewBus(), "mesh-compat-test-secret-32b")
	if err != nil {
		t.Fatal(err)
	}
	if err := gw.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		gw.Stop()
		database.Close()
	})
	// meshDataDir() is filepath.Dir(cfg.DBPath), which is where the captures are written.
	return &Server{meshGw: gw, cfg: cfg}, dir
}

func TestMeshMSHPayloadGolden(t *testing.T) {
	s, _ := newTestMeshServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/mesh/download.msh?name=Lab+Mesh&mesh_id="+fixedMeshID, nil)
	// A non-standard port survives: an agent pointed at host:8443 must dial host:8443.
	req.Host = "mesh.example:8443"
	rec := httptest.NewRecorder()
	s.handleMeshDownloadMSH(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q; MeshAgent reads this as a binary config file", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="meshagents.msh"` {
		t.Errorf("Content-Disposition = %q; operators hand this exact filename to the agent installer", cd)
	}

	body := rec.Body.String()
	if strings.Contains(strings.ToLower(body), "token") || strings.Contains(body, "-----BEGIN") {
		t.Fatal("the agent configuration carries credential material it should not")
	}
	masked := strings.TrimSuffix(serverIDLine.ReplaceAllString(body, "ServerID=<SERVER_ID>\n"), "\n")
	got := strings.Split(masked, "\n")

	if *updateGolden {
		writeGolden(t, meshMSHGolden, got)
		t.Logf("wrote %s", meshMSHGolden)
		return
	}
	want := readGolden(t, meshMSHGolden)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the .msh an agent is configured with drifted from %s\n got: %s\nwant: %s",
			meshMSHGolden, strings.Join(got, " | "), strings.Join(want, " | "))
	}

	// ServerID is the volatile half of the format and still has to be the shape the agent expects.
	line := serverIDLine.FindString(body)
	id := strings.TrimSuffix(strings.TrimPrefix(line, "ServerID="), "\n")
	if len(id) != 96 {
		t.Errorf("ServerID is %d hex characters, MeshAgents expect the 96-character SHA-384 form", len(id))
	}
}

// TestMeshMSHWithoutExplicitMeshIDStaysValid covers the default-group path: an operator who
// never touches mesh_id still gets a file a MeshAgent accepts.
func TestMeshMSHWithoutExplicitMeshIDStaysValid(t *testing.T) {
	s, _ := newTestMeshServer(t)

	req := httptest.NewRequest(http.MethodGet, "/api/mesh/download.msh", nil)
	req.Host = "mesh.example"
	rec := httptest.NewRecorder()
	s.handleMeshDownloadMSH(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	lines := map[string]string{}
	for _, l := range strings.Split(strings.TrimRight(rec.Body.String(), "\n"), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			lines[k] = v
		}
	}
	for _, key := range []string{"MeshName", "MeshType", "MeshID", "ServerID", "MeshServer"} {
		if lines[key] == "" {
			t.Errorf("%s is missing from the agent configuration", key)
		}
	}
	if lines["MeshType"] != "2" {
		t.Errorf("MeshType = %s, want 2 (agent mesh, not relay-only)", lines["MeshType"])
	}
	if lines["MeshServer"] != "wss://mesh.example/agent.ashx" {
		t.Errorf("MeshServer = %q, want the agent endpoint on the advertised host", lines["MeshServer"])
	}
	if !strings.HasPrefix(lines["MeshID"], "0x") || len(lines["MeshID"]) != 98 {
		t.Errorf("MeshID = %q, want 0x plus 96 hex characters", lines["MeshID"])
	}
	if lines["MeshName"] != "BetterDesk Mesh" {
		t.Errorf("MeshName = %q, want the default mesh name", lines["MeshName"])
	}
}

// TestMeshRecordingListAndDownload pins the retrieval path for a session capture: the same
// directory the relay writes to is what the panel lists and serves.
func TestMeshRecordingListAndDownload(t *testing.T) {
	s, dir := newTestMeshServer(t)
	recDir := filepath.Join(dir, "mesh-recordings")
	if err := os.MkdirAll(recDir, 0o750); err != nil {
		t.Fatal(err)
	}
	payload := append([]byte{'T', 2, 0, 0, 8}, []byte{0, 7, 0, 4, 0, 192, 4, 64}...)
	name := "MPeer1_kvm_20261212-101010_ab12cd34.mcrec"
	if err := os.WriteFile(filepath.Join(recDir, name), payload, 0o640); err != nil {
		t.Fatal(err)
	}
	// A non-capture file in the same directory must not be offered as a recording.
	if err := os.WriteFile(filepath.Join(recDir, "notes.txt"), []byte("ignore me"), 0o640); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	s.handleMeshRecordingsList(rec, httptest.NewRequest(http.MethodGet, "/api/mesh/recordings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", rec.Code)
	}
	var list struct {
		Recordings []meshcentral.MeshRecording `json:"recordings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Recordings) != 1 || list.Recordings[0].ID != name {
		t.Fatalf("recordings = %+v, want exactly the one capture", list.Recordings)
	}
	got := list.Recordings[0]
	if got.Size != int64(len(payload)) || got.Transport != "mesh" || got.SessionType != "kvm" {
		t.Errorf("recording = %+v, want the capture size, the mesh transport and the kvm session type", got)
	}

	dl := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/mesh/recordings/"+name, nil)
	req.SetPathValue("id", name)
	s.handleMeshRecordingDownload(dl, req)
	if dl.Code != http.StatusOK {
		t.Fatalf("download status = %d, want 200", dl.Code)
	}
	if dl.Body.Len() != len(payload) {
		t.Errorf("download returned %d bytes, the capture holds %d", dl.Body.Len(), len(payload))
	}

	// The id is a filename the caller picks, so it must never resolve outside the directory.
	for _, evil := range []string{"..\\..\\mesh.db", "../../etc/passwd", "sub/notes.txt", ""} {
		bad := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/mesh/recordings/x", nil)
		r.SetPathValue("id", evil)
		s.handleMeshRecordingDownload(bad, r)
		if bad.Code != http.StatusNotFound {
			t.Errorf("recording id %q got %d, want 404", evil, bad.Code)
		}
	}
}

// TestMeshGroupsListCarriesDeviceMap pins the fleet pre-selection data source:
// GET /api/mesh/groups pairs the group catalog with the persisted peer -> group
// mapping (the mesh_group_id_* config keys), so the fleet screen can mark each
// device's current group without exposing per-key config reads.
func TestMeshGroupsListCarriesDeviceMap(t *testing.T) {
	s, _ := newTestMeshServer(t)

	if err := s.meshGw.SaveGroups([]meshcentral.MeshGroup{{ID: "lab", Name: "Lab"}}); err != nil {
		t.Fatalf("save groups: %v", err)
	}
	if err := s.meshGw.AssignDeviceGroup("peer-a", "lab"); err != nil {
		t.Fatalf("assign peer-a: %v", err)
	}
	if err := s.meshGw.AssignDeviceGroup("peer-b", ""); err != nil {
		t.Fatalf("assign peer-b: %v", err)
	}

	rec := httptest.NewRecorder()
	s.handleMeshGroupsList(rec, httptest.NewRequest(http.MethodGet, "/api/mesh/groups", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var payload struct {
		Groups       []meshcentral.MeshGroup `json:"groups"`
		DeviceGroups map[string]string       `json:"device_groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode groups payload: %v", err)
	}
	if len(payload.Groups) != 1 || payload.Groups[0].ID != "lab" {
		t.Fatalf("groups = %+v, want the single saved group", payload.Groups)
	}
	if payload.DeviceGroups["peer-a"] != "lab" {
		t.Errorf("device_groups[peer-a] = %q, want %q", payload.DeviceGroups["peer-a"], "lab")
	}
	if _, ok := payload.DeviceGroups["peer-b"]; ok {
		t.Errorf("device_groups carries the empty assignment for peer-b: %+v", payload.DeviceGroups)
	}
}
