#!/usr/bin/env python3
"""Negative-path checks against a live hostd socket (run as the service user)."""
import hashlib, hmac, json, os, socket, struct, subprocess, sys, time

KEY = bytes.fromhex(open("/etc/betterdesk/hostd.key").read().split()[0])

def canonical(env, payload_json):
    digest = hashlib.sha256(payload_json.encode()).hexdigest()
    return b"bdhostd\x01" + env["id"].encode() + b"\n" + env["action"].encode() + \
        b"\n" + str(env["ts"]).encode() + b"\n" + env["nonce"].encode() + b"\n" + digest.encode()

def envelope(action="check", payload=None, proto=1, ts=None, sig=None):
    pj = json.dumps(payload, sort_keys=True, separators=(",", ":")) if payload is not None else "null"
    env = {"proto": proto, "id": os.urandom(8).hex(), "ts": ts or int(time.time() * 1000),
           "nonce": os.urandom(16).hex(), "action": action}
    if payload is not None:
        env["payload"] = json.loads(pj)
    env["sig"] = sig or hmac.new(KEY, canonical(env, pj), hashlib.sha256).hexdigest()
    return env

def call(env):
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(10)
    s.connect("/run/betterdesk/hostd.sock")
    body = json.dumps(env).encode()
    s.sendall(struct.pack(">I", len(body)) + body)
    hdr = s.recv(4)
    if len(hdr) < 4:
        return {"code": "transport_closed"}
    (n,) = struct.unpack(">I", hdr)
    return json.loads(s.recv(n))

fails = []
def check(name, env, want):
    got = call(env).get("code", "")
    print(f"{name}: code={got!r} want={want!r}")
    if got != want:
        fails.append(name)

env = envelope()
check("valid-signature", env, "")
check("replay", env, "replayed")
bad = envelope(); bad["sig"] = "00" * 32
check("bad-signature", bad, "bad_signature")
stale = envelope(ts=int(time.time() * 1000) - 7200000)
check("stale-timestamp", stale, "stale_timestamp")
check("unknown-proto", envelope(proto=2), "bad_envelope")
check("unknown-action", envelope(action="write_env"), "action_not_allowlisted")
denied = envelope(action="restart", payload={"service": "ssh"})
check("service-not-allowlisted", denied, "service_not_allowlisted")
sys.exit(1 if fails else 0)
