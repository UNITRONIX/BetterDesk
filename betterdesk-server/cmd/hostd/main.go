package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostproto"
)

const connDeadline = 15 * time.Second

func main() {
	log.SetPrefix("hostd: ")
	cfgPath := envOr("HOSTD_CONFIG", "/etc/betterdesk/hostd.json")
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		log.Fatalf("refusing to start: %v", err)
	}
	key, err := loadKey(cfg.KeyPath)
	if err != nil {
		log.Fatalf("refusing to start: %v", err)
	}
	ln, err := listen(cfg)
	if err != nil {
		log.Fatalf("refusing to start: %v", err)
	}
	defer ln.Close()

	d := &daemon{cfg: cfg, audit: openAudit(cfg.AuditPath)}
	nonces := hostproto.NewNonceSet(4096)
	log.Printf("ready (proto %d, version %s, restart=%v stop=%v)",
		hostproto.ProtocolVersion, hostdVersion(), cfg.AllowRestart, cfg.AllowStop)

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept failed: %v", err)
			time.Sleep(time.Second)
			continue
		}
		go serve(d, key, nonces, conn)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func loadKey(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read HMAC key: %w", err)
	}
	text := string(trimToEOL(raw))
	key, err := hex.DecodeString(text)
	if err != nil || len(key) < 16 {
		return nil, fmt.Errorf("HMAC key must be at least 16 bytes of hex")
	}
	return key, nil
}

func trimToEOL(raw []byte) []byte {
	for i, b := range raw {
		if b == '\n' || b == '\r' {
			return raw[:i]
		}
	}
	return raw
}

func serve(d *daemon, key []byte, nonces *hostproto.NonceSet, conn net.Conn) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(connDeadline))

	uid, ok := peerTrusted(conn, d.cfg)
	if !ok {
		d.audit.log(auditRecord{PeerUID: uid, Code: "peer_rejected"})
		write(d, conn, &hostproto.Envelope{}, false, "peer_rejected", "connecting process is not the BetterDesk service account")
		return
	}

	buf, tooLarge, err := readFramed(conn)
	if tooLarge {
		d.audit.log(auditRecord{PeerUID: uid, Code: "payload_too_large"})
		encode(conn, &hostproto.Reply{Proto: hostproto.ProtocolVersion, Success: false,
			Code: "payload_too_large", Reason: "envelope exceeds the size cap"})
		return
	}
	if err != nil {
		return
	}
	env, reply := authenticate(d, key, nonces, buf)
	if reply != nil {
		d.audit.log(auditRecord{ID: env.ID, PeerUID: uid, Action: env.Action, Code: reply.Code, OK: false})
		encode(conn, reply)
		return
	}

	result, code, reason := dispatch(d, env)
	success := code == ""
	rec := auditRecord{ID: env.ID, PeerUID: uid, Action: env.Action, OK: success, Code: code}
	summarizeAuditResult(&rec, result)
	d.audit.log(rec)
	encode(conn, &hostproto.Reply{
		Proto: hostproto.ProtocolVersion, ID: env.ID, Success: success,
		Action: env.Action, Result: jsonRaw(result), Code: code, Reason: reason,
	})
}

// readFramed reads one length-prefixed message. Framing (instead of
// read-until-EOF) keeps the protocol symmetric on Unix sockets and Windows
// named pipes, where the client cannot half-close a duplex pipe.
func readFramed(r io.Reader) (buf []byte, tooLarge bool, err error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, false, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if uint64(n) > hostproto.MaxPayloadBytes {
		return nil, true, nil
	}
	buf = make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, false, err
	}
	return buf, false, nil
}

func authenticate(d *daemon, key []byte, nonces *hostproto.NonceSet, buf []byte) (*hostproto.Envelope, *hostproto.Reply) {
	fail := func(env *hostproto.Envelope, code, reason string) *hostproto.Reply {
		return &hostproto.Reply{Proto: hostproto.ProtocolVersion, ID: envID(env), Success: false, Code: code, Reason: reason}
	}
	env := &hostproto.Envelope{}
	if err := json.Unmarshal(buf, env); err != nil {
		return env, fail(env, "bad_envelope", "envelope is not valid JSON")
	}
	if err := hostproto.ValidateEnvelopeShape(env); err != nil {
		return env, fail(env, "bad_envelope", err.Error())
	}
	if err := hostproto.CheckTimestamp(env.TS, time.Now()); err != nil {
		return env, fail(env, "stale_timestamp", err.Error())
	}
	canonical, err := hostproto.CanonicalRequest(env.ID, env.Action, env.TS, env.Nonce, env.Payload)
	if err != nil {
		return env, fail(env, "bad_payload", err.Error())
	}
	if !hostproto.Verify(key, canonical, env.Sig) {
		return env, fail(env, "bad_signature", "envelope signature invalid")
	}
	if !nonces.Add(env.Nonce) {
		return env, fail(env, "replayed", "envelope nonce already seen")
	}
	return env, nil
}

// dispatch is split out so tests can drive actions without sockets.
func dispatch(d *daemon, env *hostproto.Envelope) (map[string]any, string, string) {
	if env.Action == actionCheck {
		// check answers without a version pin: the panel compares afterwards.
		result, code, reason := d.handle(env.Action, env.Payload)
		if code == "" {
			result["proto"] = hostproto.ProtocolVersion
			result["version"] = ProtocolVersionValue()
		}
		return result, code, reason
	}
	return d.handle(env.Action, env.Payload)
}

// ProtocolVersionValue is a seam for tests that emulate older daemons.
func ProtocolVersionValue() int { return hostproto.ProtocolVersion }

func write(d *daemon, conn net.Conn, env *hostproto.Envelope, success bool, code, reason string) {
	encode(conn, &hostproto.Reply{
		Proto: hostproto.ProtocolVersion, ID: envID(env), Success: success,
		Code: code, Reason: reason,
	})
}

func envID(env *hostproto.Envelope) string {
	if env == nil {
		return ""
	}
	return env.ID
}

func encode(conn net.Conn, reply *hostproto.Reply) {
	out, err := json.Marshal(reply)
	if err != nil {
		return
	}
	hdr := make([]byte, 4)
	binary.BigEndian.PutUint32(hdr, uint32(len(out)))
	conn.Write(append(hdr, out...))
}

func jsonRaw(v map[string]any) json.RawMessage {
	if v == nil {
		return nil
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return out
}

// listen prefers systemd socket activation (fd 3) so the socket file stays
// owned by the manager with the right mode; HOSTD_LISTEN overrides for tests.
func listen(cfg *Config) (net.Listener, error) {
	if path := os.Getenv("HOSTD_LISTEN"); path != "" {
		ln, err := listenOn(path, cfg)
		if err != nil {
			return nil, err
		}
		if err := guardTransport(path); err != nil {
			ln.Close()
			return nil, err
		}
		return ln, nil
	}
	if n, _ := strconv.Atoi(os.Getenv("LISTEN_FDS")); n >= 1 {
		const listenFdsStart = 3
		f := os.NewFile(uintptr(listenFdsStart), "hostd-listen")
		if f == nil {
			return nil, fmt.Errorf("LISTEN_FDS set but fd %d is not open", listenFdsStart)
		}
		ln, err := net.FileListener(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("socket activation failed: %w", err)
		}
		return ln, nil
	}
	return listenDefault(cfg)
}
