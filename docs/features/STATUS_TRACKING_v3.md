# BetterDesk Server v3.0 - Improved Status System

## Changes Overview

Version 3.0 introduces a significantly improved device status tracking system:

### Key Improvements

| Feature | v2.0 | v3.0 |
|-------|------|------|
| Offline detection timeout | Fixed 30s | **Configurable (default 15s)** |
| Heartbeat interval | Fixed 5s | **Configurable (default 3s)** |
| Device statuses | Online/Offline | **Online/Degraded/Critical/Offline** |
| Statistics | None | **Full statistics from the API** |
| Runtime configuration | None | **Via the API and environment variables** |

---

## New Device Statuses

```
┌─────────────────────────────────────────────────────────┐
│  ONLINE    │ Everything OK, heartbeat received         │
├─────────────────────────────────────────────────────────┤
│  DEGRADED  │ 2-3 missed heartbeats                     │
├─────────────────────────────────────────────────────────┤
│  CRITICAL  │ 4+ missed heartbeats, offline soon        │
├─────────────────────────────────────────────────────────┤
│  OFFLINE   │ Timeout exceeded, no connection           │
└─────────────────────────────────────────────────────────┘
```

---

## Configuration

### Environment Variables

| Variable | Default | Description |
|---------|-----------|------|
| `PEER_TIMEOUT_SECS` | 15 | Seconds before considering a peer offline |
| `HEARTBEAT_INTERVAL_SECS` | 3 | Status check interval |
| `HEARTBEAT_WARNING_THRESHOLD` | 2 | Number of missed HBs for DEGRADED |
| `HEARTBEAT_CRITICAL_THRESHOLD` | 4 | Number of missed HBs for CRITICAL |
| `HEARTBEAT_VERBOSE` | false | Verbose logging |
| `DB_SYNC_INTERVAL_SECS` | 5 | DB synchronization interval |

### Configuration via Systemd

```ini
# /etc/systemd/system/rustdesksignal.service
[Service]
Environment="PEER_TIMEOUT_SECS=10"
Environment="HEARTBEAT_INTERVAL_SECS=2"
Environment="HEARTBEAT_VERBOSE=true"
```

### Configuration via Docker

```yaml
services:
  hbbs:
    environment:
      - PEER_TIMEOUT_SECS=10
      - HEARTBEAT_INTERVAL_SECS=2
```

---

## New API Endpoints

### GET /api/config
Retrieves the current server configuration.

**Response:**
```json
{
  "success": true,
  "data": {
    "peer_timeout_secs": 15,
    "heartbeat_interval_secs": 3,
    "warning_threshold": 2,
    "critical_threshold": 4,
    "verbose_logging": false,
    "db_sync_interval_secs": 5
  },
  "version": "3.0.0"
}
```

### POST /api/config
Updates the configuration (saves it to the database).

**Request:**
```json
{
  "key": "peer_timeout_secs",
  "value": "10"
}
```

**Response:**
```json
{
  "success": true,
  "data": true,
  "version": "3.0.0"
}
```

### GET /api/peers/stats
Returns detailed device statistics.

**Response:**
```json
{
  "success": true,
  "data": {
    "total_peers": 150,
    "online_peers": 87,
    "offline_peers": 63,
    "banned_peers": 2,
    "total_heartbeats": 1548762
  },
  "version": "3.0.0"
}
```

### GET /api/server/stats
Server statistics.

**Response:**
```json
{
  "success": true,
  "data": {
    "uptime_seconds": 86400,
    "memory_usage_mb": 45.2,
    "api_version": "3.0.0",
    "db_version": "3.0"
  },
  "version": "3.0.0"
}
```

---

## New Database Columns

The migration automatically adds:

| Column | Type | Description |
|---------|-----|------|
| `last_heartbeat` | DATETIME | Time of the last heartbeat |
| `heartbeat_count` | INTEGER | Heartbeat counter |
| `previous_ids` | TEXT (JSON) | History of previous IDs |
| `id_changed_at` | DATETIME | Date of the ID change |

### server_config table

New table for runtime configuration:

```sql
CREATE TABLE server_config (
    key VARCHAR(100) PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at DATETIME
);
```

---

## Recommended Settings

### Production Environment (stability)
```bash
PEER_TIMEOUT_SECS=15
HEARTBEAT_INTERVAL_SECS=3
```

### Critical Environment (fast reaction)
```bash
PEER_TIMEOUT_SECS=8
HEARTBEAT_INTERVAL_SECS=2
```

### Environment with Slow Links
```bash
PEER_TIMEOUT_SECS=30
HEARTBEAT_INTERVAL_SECS=5
```

---

## Migration from v2.0

1. **Database backup:**
   ```bash
   cp /opt/rustdesk/db_v2.sqlite3 /opt/rustdesk/db_v2.sqlite3.backup
   ```

2. **Binary replacement:**
   ```bash
   sudo ./install-improved.sh --fix
   ```

3. **Service restart:**
   ```bash
   sudo systemctl restart rustdesksignal rustdeskrelay
   ```

The database schema migration runs automatically on the first start.

---

## v3.0 Source Files

| File | Description |
|------|------|
| `peer_v3.rs` | Improved peer status system |
| `database_v3.rs` | Extended database handling |
| `http_api_v3.rs` | New API endpoints |

### Usage in the Build

To use the new files, replace the originals:

```bash
cp hbbs-patch-v2/src/peer_v3.rs hbbs-patch-v2/src/peer.rs
cp hbbs-patch-v2/src/database_v3.rs hbbs-patch-v2/src/database.rs
cp hbbs-patch-v2/src/http_api_v3.rs hbbs-patch-v2/src/http_api.rs
```

Then compile:
```bash
sudo ./betterdesk.sh --auto
```

---

## Known Limitations

1. **Configuration changes via the API** require a restart for some parameters
2. **WebSocket real-time push** is not implemented yet (planned for v3.1)
3. **Device ID changes** are prepared in the database but require changes in the RustDesk client

---

## Changelog

### v3.0.0 (2026-02-06)
- Configurable offline timeout
- Configurable heartbeat interval  
- Intermediate statuses (DEGRADED, CRITICAL)
- New API endpoints (/api/config, /api/peers/stats, /api/server/stats)
- Automatic database migrations
- server_config table for runtime configuration
- Batch operations for better performance
