# Troubleshooting

Common issues and their solutions.

---

## Device Status Issues

### Devices Show as Offline

**Symptoms:** All devices show "Offline" in the web console despite clients being connected.

**Causes & Solutions:**

| Cause | Solution |
|-------|----------|
| Go server not running | `sudo systemctl restart betterdesk-server` |
| Client pointing to wrong server | Verify ID Server address in client settings |
| Public key mismatch | Check `id_ed25519.pub` matches client config |
| Firewall blocking ports | Open 21116 TCP+UDP, 21117 TCP |
| Wrong API key | Check `.api_key` file matches `.env` `API_KEY` |

### Devices Go Offline Intermittently

**Possible causes:**
- **Strict NAT** — Enable `--always-use-relay`
- **Firewall timeout** — Reduce `PEER_TIMEOUT_SECS` or check firewall keepalive settings
- **Server resource exhaustion** — Check CPU/memory on server

### "Zombie" Devices Reappearing After Delete

This has been fixed. Signal handlers now check `IsPeerSoftDeleted()` — deleted devices cannot re-register. If you're seeing this, update to the latest version.

---

## Connection Issues

### "ID does not exist" in Native Clients, but BDclient Web Works

This message in BetterDesk Client or RustDesk can mean that the server rejected the
**initiating client's authorization**, not that the target device is missing. An expired
or revoked client login token is one possible cause. BDclient Web uses a separate,
authenticated panel session, so its success does not prove the native token is valid.

1. Confirm that the target is online, approved, enabled, and not banned.
2. In the native client's **Settings → Network**, check **API Server**. Use the deployment's
   working HTTPS Client API; a legacy `:21121` address may be unreachable even when signal
   and relay work. Plain HTTP on `21114` is only suitable inside a trusted LAN or VPN.
3. Save the API setting, sign out of the client account, sign in again, and retry the connection.
   Leave **ID Server**, **Relay Server**, and the server public key unchanged.
4. If it still fails, check server authorization logs and the initiator's enrollment/permissions.
   Do not remove devices or disable security gates to bypass the error.

See [Connection ports: native-client authorization troubleshooting](../CONNECTION_PORTS.md#native-clients-report-id-does-not-exist-but-bdclient-web-works)
for API reachability checks, legacy port forwarding, and log-level caveats.

### "Failed to secure TCP: deadline has elapsed"

**Cause:** The TCP signal handler is not sending immediate responses for punch hole/relay requests.

**Solutions:**
1. Update to the latest Go server binary
2. Check TLS configuration — if using self-signed certs, ensure `--tls-api` is NOT set
3. Verify relay server IP: `curl http://your-server:21114/api/server-config`
4. If server is behind NAT, set `RELAY_SERVERS=YOUR.PUBLIC.IP`

### Relay Connections Fail

**Common causes:**

| Cause | Solution |
|-------|----------|
| Empty UUID in relay | Update Go server to current 3.5.x |
| Private IP detected | Set `RELAY_SERVERS=YOUR.PUBLIC.IP` |
| Relay port blocked | Open 21117 TCP |
| Public IP detection failed | Check `curl -4 ifconfig.me` from server |

### "client sent an HTTP request to an HTTPS server"

**Cause:** API port 21114 has TLS enabled (`--tls-api`) but Node.js console connects via HTTP.

**Solution:** Remove `--tls-api` flag, or for self-signed certs:
```bash
# Edit service file
sudo systemctl edit --full betterdesk-server
# Remove -tls-api from ExecStart
sudo systemctl restart betterdesk-server
```

---

## Web Console Issues

### 0 Devices in Panel but Dashboard Shows Count

**Cause:** Missing or mismatched API key. Dashboard uses public `/api/server/stats`, Devices uses protected `/api/peers`.

**Solution:**
```bash
# Check API key on Go server
cat /opt/betterdesk/.api_key

# Check API key in Node.js console
grep API_KEY /opt/BetterDeskConsole/.env

# They must match. If not, copy from Go server:
cp /opt/betterdesk/.api_key /opt/BetterDeskConsole/.api_key
# Update .env
sudo systemctl restart betterdesk-console
```

### Users Page Returns 401

**Cause:** Route conflict — RustDesk client API route `/api/users` (Bearer token) intercepting panel requests (session cookie).

**Solution:** Update to the current panel (3.5.x).

### Password Change Shows "Password is Required"

**Cause:** Field name mismatch — frontend sends `current_password` (snake_case), backend expects `currentPassword` (camelCase).

**Solution:** Update to the current panel (3.5.x).

### Login Page Redirects in Loop

**Possible causes:**
- Session cookie not being set (check `TRUST_PROXY` setting behind reverse proxy)
- Browser blocking cookies (SameSite policy)
- Session secret changed (all sessions invalidated)

### Console Restarts in a Loop with `203/EXEC` (Node.js Missing)

**Symptom:** `journalctl -u betterdesk-console` repeats:

```text
betterdesk-console.service: Main process exited, code=exited, status=203/EXEC
betterdesk-console.service: Failed at step EXEC spawning /usr/bin/node: No such file or directory
```

**Cause:** `betterdesk-console.service` points at a Node.js binary that does not exist. On a fresh native install this usually means the installer could not put Node.js 22+ on `PATH` (NodeSource does not publish packages for the newest distribution release yet, the distro fallback shipped `nodejs` without `npm`, or the installation was interrupted). Older scripts then wrote the `/usr/bin/node` fallback into the unit and still enabled the service, so systemd kept restarting a command that cannot start. The same failure appears when `/usr/bin/node` is a dangling symlink after a package upgrade or removal, when Node lives in a user-managed runtime (for example nvm) invisible to systemd, or when a drop-in under `/etc/systemd/system/betterdesk-console.service.d/` overrides `ExecStart=` with the dead path.

**Check:**

```bash
systemctl cat betterdesk-console     # unit + drop-ins: look at ExecStart=
command -v node && node --version    # must print a Node.js 22+ binary
ls -l /usr/bin/node                  # a dangling symlink also causes 203/EXEC
```

Validation (menu option 4) reports this as `Console unit ExecStart: ✗ not executable ... (203/EXEC restart loop)`.

**Solution:** Update `betterdesk.sh` and run:

```bash
sudo betterdesk-config --repair-console-dependencies
```

The repair installs Node.js 22+ (falling back to the distribution `nodejs`/`npm` packages when NodeSource does not support the OS release), restores `.env` and `node_modules`, rewrites `betterdesk-console.service` with the real Node.js path, repairs a stale drop-in `ExecStart=` (keeping a `.bak` copy), resets the failed unit state and enables it. Repair → Repair console dependencies runs the same steps, and a failed console start offers this repair automatically. Repair → Repair services and Full repair regenerate the unit as well and never roll back to a backup whose `ExecStart` is dead. Check with `sudo betterdesk-config --status` or menu option 4 (Validate).

If Node.js is already installed and only the unit needs fixing, point it at the real binary by hand:

```bash
NODE_BIN=$(sudo bash -lc 'command -v node')
sudo sed -i "s|^ExecStart=.*|ExecStart=$NODE_BIN server.js|" /etc/systemd/system/betterdesk-console.service
sudo systemctl daemon-reload
sudo systemctl reset-failed betterdesk-console
sudo systemctl restart betterdesk-console
```

If `systemctl cat betterdesk-console` shows an `ExecStart=` from a drop-in file under `/etc/systemd/system/betterdesk-console.service.d/`, fix or remove that file too — a drop-in overrides the main unit.

---

## Installation Issues

### `get_public_ip: command not found`

**Cause:** Diagnostics function called undefined function in older script versions.

**Solution:** Update `betterdesk.sh` to latest version. The `get_public_ip()` function is now defined in all scripts.

### PostgreSQL Config Lost After Update

**Cause:** Older scripts overwrote `.env` with SQLite defaults during UPDATE.

**Solution:** Update install scripts to current 3.5.x. They preserve database configuration via `preserve_database_config()`.

### PostgreSQL authentication fails during installation

**Cause:** The PostgreSQL role and database were created successfully, but the server does not have a matching localhost password rule in `pg_hba.conf`. This is common with fresh Rocky Linux or RHEL-compatible PostgreSQL installations.

**Solution:** Update to the current installer and retry. Native local PostgreSQL setup now adds database- and role-specific rules for `127.0.0.1/32` and `::1/128`, reloads PostgreSQL, and tests the TCP connection. For a remote PostgreSQL host, configure its `pg_hba.conf` on the database server instead; BetterDesk intentionally does not edit remote authentication policy.

To inspect the active configuration file:

```bash
sudo -u postgres psql -Atqc 'SHOW hba_file;'
```

Only use loopback-scoped `scram-sha-256` rules for this local setup. Do not open PostgreSQL with `trust` or a network-wide `host all all` rule.

### Auth Database Destroyed After Update

**Cause:** Older install scripts unconditionally deleted `auth.db` and regenerated admin password on every update.

**Solution:** Update to latest scripts. The fix detects existing `.env` as an update indicator and preserves auth.db.

### Password Contains `$` — Service Fails

**Cause:** systemd interprets `$` as variable substitution in service files.

**Solution:** `$` is now escaped to `$$` in service files. Re-run the installer to regenerate service files:
```bash
sudo ./betterdesk.sh
# Choose option 3 — Repair
```

### Docker Container Conflicts with Native Services (`21115 already in use`)

**Cause:** An old Docker deployment left a container (`betterdesk`, often with `restart=unless-stopped`) that tries to bind 21115–21119 on every boot while the native systemd services already own those ports.

**Solution:** Open Repair → Docker conflicts (or Validation/Diagnostics for a report). The cleanup clears the restart policy and stops the container without removing containers or data. For a manual check:

```bash
docker ps -a --filter name=betterdesk
docker update --restart=no <container>
docker stop <container>
```

Use either the native or the Docker deployment, not both.

### Relay Transfers Fail / Relay Address Points to an Unreachable IP

**Cause:** `-relay-servers` was filled with an auto-detected egress/NAT IP that is not reachable on this host, or the router forwards only 21116/UDP while 21117/TCP and 21119/TCP remain closed.

**Solution:** Run Validation to compare `-relay-servers` with the LAN and public IP and to list missing UPnP mappings, then use Repair → Relay address to rewrite the unit. Ensure the router forwards 21116/UDP, 21117/TCP and 21119/TCP to the server. For LAN-only deployments use `--relay-mode local`.

### Windows: `RandomNumberGenerator::Fill` Error

**Cause:** `.NET 6+ static method unavailable in Windows PowerShell 5.1.

**Solution:** Update `betterdesk.ps1` to latest version. Fixed to use `RNGCryptoServiceProvider.GetBytes()`.

---

## Docker Issues

### Port 5000 Conflict (Single Container)

**Cause:** Go server reads generic `PORT=5000` env var (intended for Node.js) and sets signal port to 5000.

**Solution:** Ensure `SIGNAL_PORT=21116` is set in Go server environment:
```yaml
environment:
  SIGNAL_PORT: "21116"
```

### SELinux Volume Mount Denied

**Solutions:**
```bash
# Option 1: Named volumes (recommended)
volumes:
  betterdesk-data:

# Option 2: :z flag
volumes:
  - ./data:/data:z

# Option 3: Set SELinux context
sudo chcon -Rt svirt_sandbox_file_t ./data
```

### DNS Resolution Failures During Build

```bash
# Add DNS to Docker daemon
echo '{"dns": ["8.8.8.8", "8.8.4.4"]}' | sudo tee /etc/docker/daemon.json
sudo systemctl restart docker
docker compose build --no-cache
```

---

## Diagnostics

### Run Full Diagnostics

```bash
sudo ./betterdesk.sh
# Choose option 8 — Diagnostics
```

This checks:
- Service status (systemd)
- Port availability
- Database integrity
- API key consistency
- Public IP detection
- TLS certificate validity
- Disk space
- Log errors

### Manual Diagnostics

```bash
# Service status
sudo systemctl status betterdesk-server betterdesk-console

# Logs
journalctl -u betterdesk-server --since "1 hour ago" --no-pager
journalctl -u betterdesk-console --since "1 hour ago" --no-pager

# Port check
ss -tlnp | grep -E '21114|21116|21117|5000'

# API health
curl -s http://localhost:21114/api/health

# Peer count
curl -s http://localhost:21114/api/server/stats

# Public IP
curl -4 ifconfig.me
```

### Dev Diagnostics Script

```bash
./dev_modules/diagnose_offline_status.sh
```

Detailed offline status diagnostics including network, DNS, and process analysis.

---

## RustDesk Client Session Timeout (#242)

**Symptoms:** Desktop/mobile RustDesk clients lose server login after ~24 hours.

**Solution:** Update to v3.3.129+. Sessions are now DB-backed (7-day sliding, 30-day max). After updating, sign in once in each RustDesk client. Adjust TTL under **Settings → Authentication → RustDesk clients**.

---

## HTTP/HTTPS Port Confusion (#219)

**Symptoms:** After toggling HTTP/HTTPS, Go API calls fail or hit port 21121 instead of 21114.

**Cause:** Shared `.env` uses `API_PORT=21121` for the Node Client API proxy; the Go server needs `GO_API_PORT=21114`.

**Solution:** Update to latest build. Verify `betterdesk-server.service` includes `Environment=GO_API_PORT=21114`. Restart both services after toggle.

---

## Getting Help

1. Check the [GitHub Issues](https://github.com/UNITRONIX/BetterDesk/issues) for known problems
2. Run diagnostics and include the output in your bug report
3. Include Go server and Node.js console versions
4. Include relevant log output (redact sensitive data)

---

## See also

- [[FAQ]] — quick answers
- [[Configuration]] — ports and environment variables
- [[Panel Updates|Panel-Updates]] — update failures and stale banners
- [[Migration Guide|Migration]] — database migration issues
