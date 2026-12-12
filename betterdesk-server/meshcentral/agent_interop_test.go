package meshcentral

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/routereg"
)

func newTestGateway(t *testing.T) (*Gateway, *httptest.Server) {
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
	// Session captures are written next to the database, so the gateway has to be told
	// where its test database lives; the default would drop them into the repository.
	cfg.DBPath = dbPath

	gw, err := NewGateway(cfg, database, peer.NewMap(), events.NewBus(), "mesh-interop-test-secret-32b")
	if err != nil {
		t.Fatal(err)
	}
	// In-memory ring buffer only: the relay flow asserts on the events it records.
	auditLog := audit.NewLogger("")
	gw.SetAuditLogger(auditLog)
	ctx := context.Background()
	if err := gw.Start(ctx); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	gw.RegisterRoutes(routereg.New(mux))
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		gw.Stop()
		database.Close()
		auditLog.Close()
	})
	return gw, srv
}

func generateAgentKeyAndCert(t *testing.T) (*rsa.PrivateKey, []byte, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	nodeID, err := NodeIDFromCertDER(certDER)
	if err != nil {
		t.Fatal(err)
	}
	return key, certDER, nodeID
}

func random48() []byte {
	b := make([]byte, sha384Size)
	rand.Read(b)
	return b
}

func signAgent(key *rsa.PrivateKey, webHash, serverNonce, agentNonce []byte) []byte {
	data := make([]byte, 0, sha384Size*3)
	data = append(data, webHash...)
	data = append(data, serverNonce...)
	data = append(data, agentNonce...)
	sum := sha512.Sum384(data)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA384, sum[:])
	if err != nil {
		panic(err)
	}
	return sig
}

func verifyServerAuthPacket(t *testing.T, packet, webHash, agentNonce, serverNonce []byte) {
	t.Helper()
	if len(packet) < 4 {
		t.Fatal("short server auth verify packet")
	}
	certLen := int(binary.BigEndian.Uint16(packet[2:4]))
	if len(packet) <= 4+certLen {
		t.Fatal("server auth verify packet has no signature")
	}
	cert, err := x509.ParseCertificate(packet[4 : 4+certLen])
	if err != nil {
		t.Fatal(err)
	}
	data := append(append(append([]byte{}, webHash...), agentNonce...), serverNonce...)
	sum := sha512.Sum384(data)
	if err := rsa.VerifyPKCS1v15(cert.PublicKey.(*rsa.PublicKey), crypto.SHA384, sum[:], packet[4+certLen:]); err != nil {
		t.Fatalf("server signature does not match MeshAgent transcript: %v", err)
	}
}

func buildAuthInfoPacket(meshRaw []byte, hostname string) []byte {
	if len(meshRaw) < 48 {
		padded := make([]byte, 48)
		copy(padded, meshRaw)
		meshRaw = padded
	}
	hn := []byte(hostname)
	pkt := make([]byte, 72+len(hn))
	binary.BigEndian.PutUint16(pkt[0:2], cmdAuthInfo)
	copy(pkt[18:66], meshRaw)
	binary.BigEndian.PutUint32(pkt[66:70], 0xffffffff)
	binary.BigEndian.PutUint16(pkt[70:72], uint16(len(hn)))
	copy(pkt[72:], hn)
	return pkt
}

func readWSBinaryCmd(ctx context.Context, conn *websocket.Conn, wantCmd uint16) []byte {
	return readWSBinaryCmdAny(ctx, conn, []uint16{wantCmd})
}

func readWSBinaryCmdAny(ctx context.Context, conn *websocket.Conn, cmds []uint16) []byte {
	want := make(map[uint16]bool)
	for _, c := range cmds {
		want[c] = true
	}
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			panic(err)
		}
		if typ == websocket.MessageBinary && len(data) >= 2 && want[readU16(data, 0)] {
			return data
		}
	}
}

// meshAgent is a fake MeshAgent: an authenticated control WebSocket plus the identity the
// gateway registered it under. Everything downstream of registration (tunnel requests,
// relays, captures) only exists once the gateway believes an agent is on the other end, so
// the handshake below is the real MeshCentral binary auth sequence, packet for packet.
type meshAgent struct {
	conn    *websocket.Conn
	ctx     context.Context
	peerID  string
	nodeID  string
	meshRaw []byte
}

// dialMeshAgent completes the binary handshake and waits until the gateway has registered
// the agent as a peer. It returns while the connection stays open.
func dialMeshAgent(t *testing.T, gw *Gateway, srv *httptest.Server, hostname string) *meshAgent {
	t.Helper()
	key, certDER, nodeID := generateAgentKeyAndCert(t)

	wsURL := strings.Replace(srv.URL, "http://", "ws://", 1) + "/agent.ashx"
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	// BetterCore + win-terminal addModule preamble exceeds the default 32KiB read limit.
	conn.SetReadLimit(16 * 1024 * 1024)

	hctx, hcancel := context.WithTimeout(ctx, 30*time.Second)
	defer hcancel()

	webHash := make([]byte, sha384Size)
	agentNonce := random48()

	authReq := make([]byte, 98)
	binary.BigEndian.PutUint16(authReq[0:2], cmdAuthRequest)
	copy(authReq[2:50], webHash)
	copy(authReq[50:98], agentNonce)
	if err := conn.Write(hctx, websocket.MessageBinary, authReq); err != nil {
		t.Fatal(err)
	}

	resp1 := readWSBinaryCmd(hctx, conn, cmdAuthRequest)
	serverNonce := append([]byte(nil), resp1[50:98]...)

	serverVerify := readWSBinaryCmd(hctx, conn, cmdAuthVerify)
	verifyServerAuthPacket(t, serverVerify, webHash, agentNonce, serverNonce)

	sig := signAgent(key, webHash, serverNonce, agentNonce)
	agentVerify := make([]byte, 4+len(certDER)+len(sig))
	binary.BigEndian.PutUint16(agentVerify[0:2], cmdAuthVerify)
	binary.BigEndian.PutUint16(agentVerify[2:4], uint16(len(certDER)))
	copy(agentVerify[4:], certDER)
	copy(agentVerify[4+len(certDER):], sig)
	if err := conn.Write(hctx, websocket.MessageBinary, agentVerify); err != nil {
		t.Fatal(err)
	}

	meshRaw := make([]byte, 48)
	rand.Read(meshRaw[:16])
	if err := conn.Write(hctx, websocket.MessageBinary, buildAuthInfoPacket(meshRaw, hostname)); err != nil {
		t.Fatal(err)
	}

	_ = readWSBinaryCmd(hctx, conn, cmdAuthConfirm)
	_ = readWSBinaryCmd(hctx, conn, cmdCoreModuleHash)

	deadline := time.Now().Add(5 * time.Second)
	peerID := ""
	for peerID == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		gw.agents.Range(func(key, _ any) bool {
			peerID, _ = key.(string)
			return false
		})
	}
	if peerID == "" {
		t.Fatal("agent did not complete authenticated registration")
	}
	return &meshAgent{conn: conn, ctx: ctx, peerID: peerID, nodeID: nodeID, meshRaw: meshRaw}
}

// TestAgentHandshakeInterop simulates MeshAgent binary auth and BetterCore delivery.
func TestAgentHandshakeInterop(t *testing.T) {
	gw, srv := newTestGateway(t)
	ag := dialMeshAgent(t, gw, srv, "interop-host")
	if gw.MeshNodeID(ag.peerID) != ag.nodeID {
		t.Fatalf("node id mismatch: got %s want %s", gw.MeshNodeID(ag.peerID), ag.nodeID)
	}

	// Agent reports core hash — server should push BetterCore or CoreOk.
	coreHashPkt := make([]byte, 4+sha384Size)
	binary.BigEndian.PutUint16(coreHashPkt[0:2], cmdCoreModuleHash)
	binary.BigEndian.PutUint16(coreHashPkt[2:4], 0)
	if err := ag.conn.Write(ag.ctx, websocket.MessageBinary, coreHashPkt); err != nil {
		t.Fatal(err)
	}

	resp5 := readWSBinaryCmd(ag.ctx, ag.conn, cmdCoreModule)
	if len(resp5) != 4+sha384Size+len(gw.assets.CoreModulePayload) {
		t.Fatalf("unexpected core module packet length %d", len(resp5))
	}
	if !bytes.Equal(resp5[4:4+sha384Size], gw.assets.CoreModuleHash) {
		t.Fatal("core module hash mismatch")
	}
	if !bytes.Equal(resp5[4+sha384Size:], gw.assets.CoreModulePayload) {
		t.Fatal("core module payload mismatch")
	}

	if err := ag.conn.Write(ag.ctx, websocket.MessageBinary, coreHashPkt[:4+sha384Size-1]); err != nil {
		t.Fatal(err)
	}
	shortCtx, shortCancel := context.WithTimeout(ag.ctx, 2*time.Second)
	defer shortCancel()
	if _, _, err := ag.conn.Read(shortCtx); err == nil {
		t.Fatal("short core hash packet must close the connection")
	}
}

func downloadMeshAgentLinux64(dest string) error {
	url := "https://raw.githubusercontent.com/Ylianst/MeshCentral/master/agents/meshagent_x86-64"
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download meshagent: status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dest, data, 0700); err != nil {
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0700)
}

// TestBetterCoreAssetEmbedded ensures BetterCore ships in the binary.
func TestBetterCoreAssetEmbedded(t *testing.T) {
	assets, err := LoadCoreAssets("1.2.0", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(assets.CoreModule) < 100 {
		t.Fatal("bettercore asset too small")
	}
	if !strings.Contains(string(assets.CoreModule), "BetterCore") {
		t.Fatal("bettercore asset missing marker")
	}
	if len(assets.CoreModuleHash) != sha384Size {
		t.Fatalf("hash len %d", len(assets.CoreModuleHash))
	}
	if len(assets.CoreModulePayload) != len(assets.CoreModule)+4 ||
		!bytes.Equal(assets.CoreModulePayload[:4], []byte{0, 0, 0, 0}) ||
		!bytes.Equal(assets.CoreModulePayload[4:], assets.CoreModule) {
		t.Fatal("core wire payload must contain a four-byte prefix followed by raw core")
	}
	if !bytes.Equal(assets.CoreModuleHash, sha384Raw(assets.CoreModulePayload)) {
		t.Fatal("core hash must cover the exact wire payload")
	}
	coreJS := string(assets.CoreModule)
	if strings.Contains(coreJS, "require('path')") || strings.Contains(coreJS, `require("path")`) {
		t.Fatal("bettercore must not require Node path (MeshAgent Duktape has no path module)")
	}
	if !strings.Contains(coreJS, `addModule("win-terminal"`) {
		t.Fatal("core bundle must prepend addModule(\"win-terminal\") for stock Windows MeshAgent")
	}
	if !strings.Contains(coreJS, "function pathJoin") {
		t.Fatal("bettercore must ship pathJoin helper")
	}
}

// TestMeshMSHServerIDFormat documents ServerID used in .msh interop files.
func TestMeshMSHServerIDFormat(t *testing.T) {
	cred, err := LoadOrCreateAgentCredentials("")
	if err != nil {
		t.Fatal(err)
	}
	if len(cred.ServerID) != 96 {
		t.Fatalf("server id hex len %d", len(cred.ServerID))
	}
	if _, err := hex.DecodeString(cred.ServerID); err != nil {
		t.Fatal(err)
	}
}
