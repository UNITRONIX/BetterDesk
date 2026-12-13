package meshcentral

// E0 step 9: the desktop picture, proved end to end without a real agent binary.
//
// TestMeshAgentSurfaceFrozen and the manifest gates show that the agent routes are still
// mounted with the same patterns. They cannot show that a session still produces a screen.
// This test is the part of that claim that is checkable in CI: a handshake-complete agent is
// told to open a KVM relay, a browser joins the same relay, frames sent by the agent arrive
// byte for byte, the capture file holds them, and the audit trail names the session.
//
// It is a simulation of the MeshAgent, not the MeshAgent; the real binary is verified in
// docs/important/mesh-agent-interop.md (E0b).

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/audit"
)

// MNG_KVM framing as web-nodejs/public/js/rdclient/betterviewer.js decodes it: a zero byte,
// the command, the big-endian total length including the header, then the payload. The
// relay itself is opaque, so these numbers are only here to make the frames the shape the
// viewer can actually split.
const (
	kvmCmdTile      = 3
	kvmCmdScreen    = 7
	kvmCmdKeyState  = 18
	kvmHeaderLength = 4
)

func kvmFrame(cmd byte, payload []byte) []byte {
	total := kvmHeaderLength + len(payload)
	b := make([]byte, total)
	b[0] = 0
	b[1] = cmd
	b[2] = byte(total >> 8)
	b[3] = byte(total)
	copy(b[kvmHeaderLength:], payload)
	return b
}

// kvmScreenFrame announces the desktop geometry; the viewer sizes its canvas from it.
func kvmScreenFrame(w, h uint16) []byte {
	p := make([]byte, 4)
	binary.BigEndian.PutUint16(p[0:2], w)
	binary.BigEndian.PutUint16(p[2:4], h)
	return kvmFrame(kvmCmdScreen, p)
}

// kvmTileFrame is one JPEG tile at (x, y): the pixels themselves.
func kvmTileFrame(x, y uint16, jpeg []byte) []byte {
	p := make([]byte, 4+len(jpeg))
	binary.BigEndian.PutUint16(p[0:2], x)
	binary.BigEndian.PutUint16(p[2:4], y)
	copy(p[4:], jpeg)
	return kvmFrame(kvmCmdTile, p)
}

// queryOf pulls the query string out of a relay URL, whichever side was handed the URL.
func queryOf(t *testing.T, raw string) string {
	t.Helper()
	i := strings.IndexByte(raw, '?')
	if i < 0 {
		t.Fatalf("%q is not a relay URL with a query", raw)
	}
	return raw[i+1:]
}

// relayPathWithoutQuery is what a failure message may print: the query of a relay URL is a
// live session credential, and CI logs are not where it belongs.
func relayPathWithoutQuery(t *testing.T, raw string) string {
	t.Helper()
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		return raw[:i] + "?<redacted>"
	}
	return raw
}

// waitForText reads until a text frame contains want, and returns the whole stream of text
// frames it passed over. The gateway sends the pairing signal before the recording signal,
// so a reader that asserts on the first frame would depend on which side joined first.
func waitForText(t *testing.T, ctx context.Context, conn *websocket.Conn, want string) []string {
	t.Helper()
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var seen []string
	for {
		typ, data, err := conn.Read(rctx)
		if err != nil {
			t.Fatalf("read while waiting for %q: %v (saw %v)", want, err, seen)
		}
		if typ != websocket.MessageText {
			continue
		}
		seen = append(seen, string(data))
		if strings.Contains(string(data), want) {
			return seen
		}
	}
}

// tunnelRequestOf waits for the gateway's tunnel instruction on the agent control channel
// and returns the relay URL the agent is told to open.
func tunnelRequestOf(t *testing.T, ag *meshAgent) string {
	t.Helper()
	rctx, cancel := context.WithTimeout(ag.ctx, 10*time.Second)
	defer cancel()
	for {
		typ, data, err := ag.conn.Read(rctx)
		if err != nil {
			t.Fatalf("agent never received a tunnel request: %v", err)
		}
		if typ != websocket.MessageText || !bytes.HasPrefix(data, []byte("{")) {
			continue
		}
		var msg struct {
			Action string `json:"action"`
			Type   string `json:"type"`
			Value  string `json:"value"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.Action == "msg" && msg.Type == "tunnel" {
			return msg.Value
		}
	}
}

// readFrames reads n binary frames, the way the viewer accumulates them off one socket.
func readFrames(t *testing.T, ctx context.Context, conn *websocket.Conn, n int) [][]byte {
	t.Helper()
	out := make([][]byte, 0, n)
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for len(out) < n {
		typ, data, err := conn.Read(rctx)
		if err != nil {
			t.Fatalf("frame %d never arrived: %v", len(out)+1, err)
		}
		if typ != websocket.MessageBinary {
			continue
		}
		out = append(out, data)
	}
	return out
}

type mcrecRecord struct {
	msgType int
	payload []byte
}

// parseMcrec decodes the capture container written by relayRecorder: 'T', the websocket
// message type, a big-endian 24-bit length, then the payload.
func parseMcrec(t *testing.T, data []byte) []mcrecRecord {
	t.Helper()
	var out []mcrecRecord
	for len(data) > 0 {
		if len(data) < 5 || data[0] != 'T' {
			t.Fatalf("capture is not a relayRecorder stream at offset %d: % x", len(data), data[:min(len(data), 8)])
		}
		n := int(uint32(data[2])<<16 | uint32(data[3])<<8 | uint32(data[4]))
		if len(data) < 5+n {
			t.Fatalf("capture ends inside a frame: %d bytes for a %d byte payload", len(data)-5, n)
		}
		out = append(out, mcrecRecord{msgType: int(data[1]), payload: data[5 : 5+n]})
		data = data[5+n:]
	}
	return out
}

func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func auditEvents(gw *Gateway) map[string]bool {
	out := map[string]bool{}
	if gw.auditLog == nil {
		return out
	}
	for _, e := range gw.auditLog.RecentByAction(audit.ActionPeerUpdated, 200) {
		if ev := e.Details["event"]; ev != "" {
			out[ev] = true
		}
	}
	return out
}

// TestMeshDesktopPictureFlow is the proof that a MeshCentral agent connected to this gateway
// delivers a desktop picture to the panel: tunnel, pairing, frames, capture, audit, cleanup.
func TestMeshDesktopPictureFlow(t *testing.T) {
	gw, srv := newTestGateway(t)
	ag := dialMeshAgent(t, gw, srv, "kvm-host")

	if relayProtocolKVM != 2 {
		t.Fatalf("the desktop relay protocol is %d, MeshCentral agents only send a picture on p=2", relayProtocolKVM)
	}

	relayID, browserURL, err := gw.CreateDesktopTunnel(context.Background(), ag.peerID, "operator-1", "/", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(browserURL, "/meshrelay.ashx?browser=1&p=2&id="+relayID+"&nodeid="+ag.nodeID+"&auth=") {
		t.Fatalf("browser_url is %q; BetterViewer is launched with this string, so its shape is the contract",
			relayPathWithoutQuery(t, browserURL))
	}

	// The agent is instructed over its control channel to join the same relay with rauth.
	tunnelURL := tunnelRequestOf(t, ag)
	if !strings.HasPrefix(tunnelURL, "*/meshrelay.ashx?p=2&id="+relayID+"&rauth=") {
		t.Fatalf("agent was told to open a relay other than %s: %q", relayID, relayPathWithoutQuery(t, tunnelURL))
	}

	base := strings.Replace(srv.URL, "http://", "ws://", 1) + "/meshrelay.ashx"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	agentRelay, _, err := websocket.Dial(ctx, base+"?"+queryOf(t, tunnelURL), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer agentRelay.Close(websocket.StatusNormalClosure, "")
	browser, _, err := websocket.Dial(ctx, base+"?"+queryOf(t, browserURL), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close(websocket.StatusNormalClosure, "")

	// "cr" on both sides: paired, and recording, which is what the operator asked for.
	waitForText(t, ctx, agentRelay, "cr")
	waitForText(t, ctx, browser, "cr")

	// The picture: one geometry packet then two JPEG tiles, agent to browser.
	jpegA := []byte{0xff, 0xd8, 0xff, 0xdb, 'A', 'A', 'A', 'A', 0xff, 0xd9}
	jpegB := []byte{0xff, 0xd8, 0xff, 0xdb, 'B', 'B', 'B', 'B', 0xff, 0xd9}
	frames := [][]byte{
		kvmScreenFrame(1920, 1080),
		kvmTileFrame(0, 0, jpegA),
		kvmTileFrame(960, 0, jpegB),
	}
	for _, f := range frames {
		if err := agentRelay.Write(ctx, websocket.MessageBinary, f); err != nil {
			t.Fatal(err)
		}
	}
	got := readFrames(t, ctx, browser, len(frames))
	for i := range frames {
		if !bytes.Equal(got[i], frames[i]) {
			t.Errorf("frame %d reached the browser as % x, want % x", i, got[i], frames[i])
		}
	}

	// Input the other way, because a picture nobody can drive is a screenshot, not a session.
	input := kvmFrame(kvmCmdKeyState, []byte{1})
	if err := browser.Write(ctx, websocket.MessageBinary, input); err != nil {
		t.Fatal(err)
	}
	if back := readFrames(t, ctx, agentRelay, 1); !bytes.Equal(back[0], input) {
		t.Errorf("input arrived at the agent as % x, want % x", back[0], input)
	}

	browser.Close(websocket.StatusNormalClosure, "")
	agentRelay.Close(websocket.StatusNormalClosure, "")
	eventually(t, 10*time.Second, "the relay hub to be released", func() bool {
		_, hubs := gw.relayHubs.Load(relayID)
		_, meta := gw.relayMeta.Load(relayID)
		return !hubs && !meta
	})

	evs := auditEvents(gw)
	for _, want := range []string{"mesh_session_start", "mesh_relay_paired", "mesh_session_end"} {
		if !evs[want] {
			t.Errorf("audit trail has no %q event; the session would be invisible to an operator reviewing it", want)
		}
	}

	dir := filepath.Join(filepath.Dir(gw.cfg.DBPath), "mesh-recordings")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one capture in %s, got %v (err %v)", dir, entries, err)
	}
	name := entries[0].Name()
	if !strings.HasSuffix(name, ".mcrec") || !strings.Contains(name, ag.peerID) || !strings.Contains(name, "_kvm_") {
		t.Fatalf("capture %q is not named after the peer and session type", name)
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	records := parseMcrec(t, data)
	// Both directions are captured, in the order the relay observed them: the picture first,
	// because the input was only sent once every tile had been forwarded.
	want := append(append([][]byte{}, frames...), input)
	if len(records) != len(want) {
		t.Fatalf("capture holds %d frames, the relay moved %d", len(records), len(want))
	}
	for i, rec := range records {
		if rec.msgType != int(websocket.MessageBinary) {
			t.Errorf("captured frame %d has message type %d, want binary", i, rec.msgType)
		}
		if !bytes.Equal(rec.payload, want[i]) {
			t.Errorf("captured frame %d is % x, want % x", i, rec.payload, want[i])
		}
	}
	t.Logf("desktop flow: relay %s, %d frames, capture %s (%d bytes)", relayID, len(records), name, len(data))
}

// TestMeshRelayRejectsBadCredential covers the two ways a session fails to start. Neither
// may leave state behind: a relay id that survives a rejected peer is a relay someone else
// can pair with later.
func TestMeshRelayRejectsBadCredential(t *testing.T) {
	gw, srv := newTestGateway(t)
	relayID := newRelayID()

	// A relay was never created, and the credential is garbage.
	httpClient := &http.Client{Timeout: 5 * time.Second}
	resp, err := httpClient.Get(fmt.Sprintf("%s/meshrelay.ashx?p=2&id=%s&rauth=not-a-cookie", srv.URL, relayID))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("an undecodable relay credential got %d, want 403 before any upgrade", resp.StatusCode)
	}

	// No agent on the other end: the tunnel request fails and the pending relay is dropped.
	if _, _, err := gw.CreateDesktopTunnel(context.Background(), "Mghost-absent", "operator-1", "/", true, false); err == nil {
		t.Fatal("a desktop tunnel started without a connected agent")
	}
	gw.relayMeta.Range(func(id, _ any) bool {
		t.Errorf("relay %s is still pending although its tunnel request failed", id)
		return true
	})
	gw.relays.Range(func(id, _ any) bool {
		t.Errorf("relay %s exists although no peer could pair it", id)
		return true
	})
}

// TestMeshDesktopTunnelViewOnly keeps the read-only grant on the wire: rights 0x00000002 is
// what stops the agent from accepting input, and view_only comes from a share or guest link.
func TestMeshDesktopTunnelViewOnly(t *testing.T) {
	gw, srv := newTestGateway(t)
	ag := dialMeshAgent(t, gw, srv, "viewonly-host")

	relayID, browserURL, err := gw.CreateDesktopTunnel(context.Background(), ag.peerID, "guest-1", "/", false, true)
	if err != nil {
		t.Fatal(err)
	}
	req := tunnelRequestOf(t, ag)
	if !strings.Contains(req, "id="+relayID) {
		t.Fatalf("view-only tunnel %s was not asked of the agent that owns relay %s",
			relayPathWithoutQuery(t, req), relayID)
	}
	meta := gw.getRelayMeta(relayID)
	if meta == nil {
		t.Fatal("no relay metadata for a live view-only tunnel")
	}
	if !meta.ViewOnly || meta.Record {
		t.Errorf("view-only relay has view_only=%v record=%v, want true/false", meta.ViewOnly, meta.Record)
	}

	// The browser auth cookie grants the relay minimal rights: 0x2 (view only).
	values, err := url.ParseQuery(queryOf(t, browserURL))
	if err != nil {
		t.Fatalf("parse browser URL: %v", err)
	}
	cookie, err := gw.cookies.Decode(values.Get("auth"), 240)
	if err != nil {
		t.Fatalf("decode relay auth cookie: %v", err)
	}
	if cookie.Rights != 0x00000002 {
		t.Errorf("view-only relay rights = %#x, want 0x2", cookie.Rights)
	}
	if !meta.ViewOnly {
		t.Error("cookie rights check ran on a non-view-only relay")
	}
}
