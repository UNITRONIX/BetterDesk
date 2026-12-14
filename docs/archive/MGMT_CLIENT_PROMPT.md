# Prompt: BetterDesk MGMT Client

## Goal
Based on the existing `UNITRONIX/BetterDesk` project, create a new, separate client type named **BetterDesk MGMT Client** (an administrative-operator client), whose task is to provide administrators and remote support center operators with full, secure and high-performance access to devices connected to the BetterDesk server.

The MGMT client is to be a **standalone** application, optimized for:
- maximum image quality,
- low latency,
- broad codec support,
- connection stability,
- compatibility with different operating systems,
- operational and cryptographic security,
- central management of the BetterDesk infrastructure.

## Main role of the MGMT client
The MGMT client is a tool for administrators, the helpdesk, operators and technical support staff. It must enable:

1. remotely connecting to Agent-type clients,
2. displaying a list of devices registered not only in BetterDesk, but also — if the project architecture allows it — devices coming from the integration with RustDesk,
3. managing the BetterDesk server from within the application,
4. conducting chats with users and agents connected to the server,
5. receiving notifications about help requests,
6. supervising and handling CDAP scenarios (the operator tool for remote assistance and management),
7. ensuring maximum quality and smoothness of image transmission by fully leveraging the technologies available in the project.

## Architectural requirements
Analyze the current architecture of the `BetterDesk` repository and design the MGMT client so that:
- it maximally reuses the project's existing components and protocols,
- it does not duplicate logic already present in the backend and server services,
- it separates the GUI layer from the communication layer,
- it supports modularity,
- it enables further expansion with additional codecs, integrations and security policy mechanisms.

Propose an architecture that can use:
- a frontend based on the existing JavaScript/HTML/CSS assets,
- an efficient local backend/bridge in Go wherever performance, native system integration, streaming, process management and security features are required,
- Shell/PowerShell scripts for installation, environment detection and administrative actions per operating system.

## Key features of the MGMT client

### 1. Device panel
The MGMT client must present a unified list of devices:
- online/offline,
- device type,
- operating system,
- client version,
- host name,
- network addresses,
- security status,
- last connection,
- tags, groups, locations, device owner,
- device source: BetterDesk / RustDesk integration / other future sources.

The list must support:
- search,
- filtering,
- sorting,
- grouping,
- administrative views,
- quick bulk actions.

### 2. Premium remote session
The connection to the Agent client must offer:
- maximum image quality,
- adaptive bitrate,
- dynamic resolution matching,
- broad codec support depending on system and hardware capabilities,
- preferring hardware acceleration when it is available,
- automatic fallback to safe and compatible software modes,
- audio transmission, if the project allows it,
- multi-monitor mode,
- monitor selection,
- copy/paste, clipboard,
- file transfer,
- an optional remote terminal / administrative shell, if the architecture supports it,
- session recording in accordance with the permissions and audit policy,
- quality reconfiguration mechanisms during the session.

### 3. Chat and communication
The MGMT client must enable:
- 1:1 chat with the end user,
- operator ↔ agent chat,
- group chat for the context of an incident or ticket,
- canned responses,
- conversation history,
- push/in-app notifications,
- ticket escalation,
- marking sessions as requiring urgent help.

### 4. BetterDesk server management
The MGMT client must include an admin panel allowing — depending on permissions — to:
- view the server status,
- view the connected clients,
- manage operators and roles,
- configure security policies,
- view logs and events,
- manage keys, tokens and client registration,
- manage integrations,
- manage the help notification queue,
- manage device groups and assignment rules.

### 5. CDAP / operator mode
The MGMT client is to be the operator's main tool. It should:
- handle multiple concurrent sessions,
- offer a ticket queue,
- incident priorities,
- a dashboard of active connections,
- session quality monitoring,
- bandwidth usage, codec, FPS and latency indicators,
- a view of alerts and problems with agents,
- the ability to take over, transfer and end sessions in accordance with permissions.

## Security — critical requirements
This is the highest priority. The implementation must be designed according to the secure-by-design principle.

Requirements:
- strong mutual authorization client ↔ server,
- TLS/mTLS where possible,
- session token rotation,
- short-lived access tokens,
- RBAC roles and permissions,
- optionally MFA support for operators,
- certificate pinning or a secure trust model,
- a full audit of administrative events,
- signing or integrity verification of updates,
- minimization of the attack surface,
- secure local storage of secrets using system credential stores if possible,
- restriction of high-risk actions,
- explicit user consent where company policy or the work mode requires it,
- separation of operator and super-administrator functions,
- strict validation of incoming messages,
- resistance to replay attacks, downgrade attacks and unauthorized session takeover.

## System compatibility
The MGMT client must be designed with the following in mind:
- Windows,
- Linux,
- macOS.

Account for:
- differences in screen capture,
- differences in the permissions model,
- differences in secret storage,
- differences in installation and updates,
- differences in hardware acceleration and codec availability,
- differences in the behavior of services/system tray/notifications.

## UX/UI
The interface is to be:
- modern,
- readable,
- fast,
- optimized for an operator working under load,
- supporting dark and light themes,
- prioritizing ergonomics, information density and speed of operation.

Minimum views:
- login,
- dashboard,
- device list,
- device details,
- remote session window,
- chat panel,
- notification center,
- server management panel,
- settings panel,
- audit/log panel.

## Integration with RustDesk
If the BetterDesk repository technically allows integration with RustDesk, design the integration layer so that it:
- does not break the current architecture,
- separates device sources logically,
- normalizes device metadata,
- keeps a consistent permissions model,
- provides secure mapping of sessions, statuses and identifiers.

If full integration is not possible without large changes, propose:
- a staged integration plan,
- a compatibility layer,
- a device source adapter.

## Implementation requirements
Based on the existing project:
1. analyze the repository structure and indicate which modules can be reused,
2. propose the target code structure of the MGMT client,
3. indicate which parts to write in Go and which in JavaScript,
4. account for building a cross-platform application,
5. account for installers and updates,
6. propose the configuration and policies layer,
7. propose tests:
   - unit,
   - integration,
   - e2e,
   - security tests,
   - streaming performance tests,
   - system compatibility tests.

## Expected result
Generate a complete plan and implementation of the **BetterDesk MGMT Client** covering:
- the architecture,
- the directory structure,
- the GUI components,
- the communication layer,
- remote session handling,
- the server panel,
- chat,
- notifications,
- the security model,
- integration with the existing BetterDesk backend,
- the RustDesk integration plan,
- the cross-platform deployment strategy.