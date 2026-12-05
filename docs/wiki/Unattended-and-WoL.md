# Unattended access and Wake-on-LAN

Hands-off remote access needs the **right password on the peer**, not only a panel checkbox. Wake-on-LAN is separate and only works on the same LAN as the server.

---

## Unattended access (checklist)

1. **On the device** — set a permanent password in RustDesk (Security / `--password`), or use Support Agent unattended mode from the [[Client Generator|Client-Generator]].
2. **In the panel (optional)** — record schedule / notes under **Policies**. Policy rows are **inventory** today: they are **not** enforced on punch/relay connect.
3. **Org password vault (optional, #367)** — Organizations → Address Book → contact → **Set password**. Stored encrypted in the main database. Web Remote pre-fills it. Stock desktop RustDesk uses it only from the organization's read-only shared address book, after the client leaves legacy mode. The personal/legacy book does not auto-type that password. Set the **same** permanent password on the workstation. Prefer `ORG_PEER_VAULT_KEY` (else JWT secret fallback).
4. **Your own saved passwords** — **Saved passwords** in the console stores a password for your account only (`user_peer_credentials`). RdClient and a signed-in desktop client can fill it. It is not shared with the rest of the organization.

Operators still complete the normal peer password handshake. Panel login and org membership control **who sees** the device, not passwordless connect.

---

## Wake-on-LAN

1. Device must have a known MAC (inventory / peer record).
2. In the panel: device menu → **Wake on LAN**, or use the API:

```bash
curl -X POST http://your-server:21114/api/peers/DEVICE_ID/wol \
  -H "X-API-Key: your-api-key" \
  -H "Content-Type: application/json" \
  -d '{"mac": "AA:BB:CC:DD:EE:FF"}'
```

The JSON field is **`mac`**.

**Limits:** the BetterDesk host must be on a network that can broadcast the magic packet to that NIC (typically same LAN). WoL across the internet needs your own gateway/VPN setup — BetterDesk does not tunnel WoL for you.

---

## Enrollment modes (related)

New device registration can be `open` (default), `managed` (approve or token), or `locked` (token only). Configure on the Go server / Settings. Viewer-only mobile clients may queue under managed enrollment.

---

## See also

- [[Fleet and Policies|Fleet-and-Policies]]
- [[Client Setup|Client-Setup]]
- [[API Reference|API-Reference]]
- [[Web Console|Web-Console]]
