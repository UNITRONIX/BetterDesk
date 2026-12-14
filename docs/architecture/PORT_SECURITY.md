# 🔒 Secure Port Configuration - BetterDesk Console

> ## ⚠️ HISTORICAL — DO NOT USE FOR DEPLOYMENT
>
> This document describes an early design (API on `127.0.0.1:21120`) that was never shipped.
> **Port 21120 does not exist in the codebase.**
>
> The authoritative reference is **[docs/CONNECTION_PORTS.md](../CONNECTION_PORTS.md)**:
> port table, four ready-to-use firewall profiles, and the client-field map. It also covers
> the short-code pairing flow, which needs TLS on the Client API.
>
> Kept only so old links resolve; nothing below should be copied into a live server.

---

## 📊 RustDesk Port Analysis (Official Documentation)

### 🌍 **PUBLIC PORTS** (must be exposed to the internet)

According to the [official RustDesk documentation](https://rustdesk.com/docs/en/self-host/):

```
TCP 21115 - HBBS Signal Server (main signal port)
TCP 21116 - HBBS Signal Server  
TCP 21117 - HBBR Relay Server (main relay port)
UDP 21116 - NAT traversal (UDP hole punching)

OPTIONAL (Web Client only):
TCP 21118 - WebSocket for the web client
TCP 21119 - WebSocket relay for the web client
```

**Minimum requirement:** TCP 21115-21117 + UDP 21116

### ⚠️ **CONFLICTING PORT** (RustDesk Pro)

```
TCP 21114 - HTTP API (RustDesk Pro only, requires an SSL proxy!)
```

**Problem:** RustDesk Pro uses port 21114 for its API, which:
- Is intended for public exposure (with an SSL proxy)
- Collides with our local API
- Is not safe without authentication

---

## ✅ **OUR SOLUTION: Local Port**

### 🔐 Port 21120 - HTTP API (Localhost Only)

**Configuration:**
```rust
// src/main.rs
const API_PORT: u16 = 21120;  // Localhost-only API port

// src/http_api.rs
let addr = SocketAddr::from(([127, 0, 0, 1], port));  // 127.0.0.1 ONLY!
```

**Why 21120?**
- ✅ Does not collide with any RustDesk port (21114-21119)
- ✅ In the private range (above 21119)
- ✅ Easy to remember (21120 = 211**20**)
- ✅ Does not require exposure to the internet

### 🏗️ Security Architecture

```
┌─────────────────────────────────────────────────────────┐
│                    INTERNET (WAN)                        │
└──────────────────────┬──────────────────────────────────┘
                       │
                       ▼
         ┌─────────────────────────────┐
         │   FIREWALL / ROUTER         │
         │   Forward only:             │
         │   - TCP 21115-21117         │
         │   - UDP 21116               │
         │   (option: TCP 21118-21119) │
         └──────────┬──────────────────┘
                    │
         ╔══════════▼════════════════════════════╗
         ║      SERVER (192.168.x.x)             ║
         ║                                       ║
         ║  ┌────────────────────────────────┐  ║
         ║  │  HBBS (21115-21116)            │  ║ ← Public
         ║  │  HBBR (21117)                  │  ║
         ║  └────────────────────────────────┘  ║
         ║                                       ║
         ║  ┌────────────────────────────────┐  ║
         ║  │  HTTP API (21120)              │  ║ ← LOCALHOST ONLY
         ║  │  Bind: 127.0.0.1               │  ║
         ║  │  ✗ NOT WAN-accessible          │  ║
         ║  └──────────────┬─────────────────┘  ║
         ║                 │ localhost          ║
         ║                 ▼                    ║
         ║  ┌────────────────────────────────┐  ║
         ║  │  Flask Web Console (5000)      │  ║ ← LOCALHOST ONLY
         ║  │  Bind: 127.0.0.1               │  ║
         ║  │  ✗ NOT WAN-accessible          │  ║
         ║  └────────────────────────────────┘  ║
         ║                 ▲                    ║
         ║                 │ SSH tunnel (8080)  ║
         ╚═════════════════│════════════════════╝
                           │
                ┌──────────┴─────────────┐
                │  ADMIN (local PC)      │
                │  ssh -L 8080:localhost:5000 server
                │  http://localhost:8080 │
                └────────────────────────┘
```

---

## 🛡️ **Advantages of the New Configuration**

### 1. **Layered Security**

```bash
# Port 21120 - NOT reachable from the internet
❯ curl http://YOUR_PUBLIC_IP:21120/api/health
# Connection refused (the firewall blocks it)

# Works ONLY locally
❯ ssh server
❯ curl http://localhost:21120/api/health
# {"success":true,"data":"RustDesk API is running"}
```

### 2. **No Collision with RustDesk Pro**

If you ever decide to upgrade to RustDesk Pro:
- Their API on 21114 ✅ works
- Our API on 21120 ✅ works
- Zero conflicts!

### 3. **No Firewall Changes**

```bash
# Firewall - you do NOT need to add 21120!
# The port is local, so it needs no forwarding

# Required ports (unchanged):
sudo ufw allow 21115:21117/tcp
sudo ufw allow 21116/udp
```

### 4. **Automatic Protection**

Binding to `127.0.0.1` means:
- ✅ Even if you forget about the firewall - the API is unreachable from outside
- ✅ Even if someone takes over the router - they will not reach the API
- ✅ Defense in depth - multi-layered protections

---

## 📋 **Configuration Step by Step**

### 1. Recompile with the New Ports

```bash
# Linux
cd hbbs-patch
bash build.sh

# Windows
cd hbbs-patch
.\build-windows-local.ps1
```

### 2. Install the New Binaries

```bash
# Linux
sudo ./install-improved.sh

# Windows (Administrator)
.\install-improved.ps1
```

### 3. Verify the Configuration

```bash
# Check that the API listens ONLY on localhost
sudo netstat -tulpn | grep 21120
# Should show: tcp 127.0.0.1:21120 ... LISTEN

# Test from the server (should work)
curl http://localhost:21120/api/health

# Test from another computer (should NOT work)
curl http://192.168.x.x:21120/api/health
# curl: (7) Failed to connect
```

### 4. Firewall (Optional - for extra certainty)

Even though the API is already on localhost, you can additionally block it:

```bash
# Linux
sudo ufw deny 21120
# Windows
New-NetFirewallRule -DisplayName "Block HBBS API" -Direction Inbound -LocalPort 21120 -Protocol TCP -Action Block
```

---

## 🔧 **Access to the Web Console (for Admins)**

### Option 1: SSH Tunnel (Recommended)

```bash
# From the local PC
ssh -L 8080:localhost:5000 user@your-server

# In the browser
http://localhost:8080
```

**Advantages:**
- ✅ Encrypted connection (SSH)
- ✅ Authentication (SSH key)
- ✅ Zero exposure to the internet

### Option 2: Reverse Proxy with SSL (Production)

```nginx
# /etc/nginx/sites-available/rustdesk-console
server {
    listen 443 ssl http2;
    server_name rustdesk-console.yourdomain.com;

    ssl_certificate /etc/letsencrypt/live/yourdomain.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/yourdomain.com/privkey.pem;

    # Basic authentication
    auth_basic "RustDesk Admin";
    auth_basic_user_file /etc/nginx/.htpasswd;

    location / {
        proxy_pass http://127.0.0.1:5000;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
    }
}
```

**Setup:**
```bash
# Create the user
sudo htpasswd -c /etc/nginx/.htpasswd admin

# Test the configuration
sudo nginx -t

# Restart Nginx
sudo systemctl restart nginx
```

### Option 3: VPN (Most secure)

```bash
# Connect via WireGuard/OpenVPN
# Then you can reach 192.168.x.x:5000 as if you were on the local network
```

---

## 🔍 **Monitoring and Logs**

### Check the API Status

```bash
# Linux
sudo journalctl -u rustdesksignal -f | grep "HTTP API"

# Should show:
# HTTP API server listening on 127.0.0.1:21120 (localhost only)
```

### Connection Monitoring

```bash
# Who is connecting to the API?
sudo ss -tunap | grep 21120

# All connections should come from 127.0.0.1
```

---

## 📊 **Comparison: Before vs After**

| Aspect | BEFORE (21114) | AFTER (21120) |
|--------|----------------|---------------|
| **Binding** | 0.0.0.0 (all interfaces) | 127.0.0.1 (localhost only) |
| **Access from WAN** | ✗ YES (dangerous!) | ✅ NO (safe) |
| **Requires firewall** | ⚠️ CRITICAL | ✅ Optional (already safe) |
| **Collision with Pro** | ✗ YES (conflict on 21114) | ✅ NO (21120 free) |
| **Authentication** | ✗ NONE | ✅ Unnecessary (localhost only) |
| **Data exposure** | 🔴 HIGH | 🟢 NONE |
| **Setup complexity** | ⚠️ Requires securing | ✅ Secure by default |

---

## ✅ **Security Checklist**

After deploying, verify:

- [ ] The API listens on 127.0.0.1:21120 (not 0.0.0.0)
- [ ] `curl http://localhost:21120/api/health` works on the server
- [ ] `curl http://public-ip:21120` does NOT work from outside
- [ ] The Flask console works over the SSH tunnel
- [ ] The firewall passes only 21115-21117 (not 21120)
- [ ] The logs show no bind errors
- [ ] RustDesk clients connect normally (21115-21117)

---

## 🎯 **Summary**

### Before (Dangerous):
```
HTTP API 21114 → 0.0.0.0 → INTERNET → ❌ Data leak
```

### After (Safe):
```
HTTP API 21120 → 127.0.0.1 → Localhost only → ✅ Safe
                     ↓
                Flask 5000 → 127.0.0.1 → SSH Tunnel → Admin PC
```

### Result:
- 🟢 **Zero API exposure to the internet**
- 🟢 **No collision with RustDesk Pro**
- 🟢 **Secure by default**
- 🟢 **No firewall changes**
- 🟢 **Console accessible over the SSH tunnel**

**This is the ideal solution for self-hosted RustDesk!** 🎉

---

**Date:** January 10, 2026  
**Author:** GitHub Copilot  
**Version:** 2.0 - Localhost API Edition
