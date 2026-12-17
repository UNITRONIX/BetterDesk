# Prompt: BetterDesk Agent Client

## Purpose
Based on the existing `UNITRONIX/BetterDesk` project, create a new, separate client type named **BetterDesk Agent Client** — a client installed on the end user's target computer, whose task is to enable secure remote access for administrators, collect device information, perform automation tasks, and provide lightweight and as discreet an operation as possible.

The Agent client must be optimized for:
- security,
- reliability,
- cross-platform operation,
- minimal interference with the system,
- simplicity on the end-user side,
- easy registration to the BetterDesk server,
- remote management via the MGMT client,
- future scalability and automation.

## Main role of the Agent client
The Agent client must act as a component installed on the end device that:
1. registers the device with the BetterDesk server,
2. enables remote access to the device for administrators,
3. collects basic and extended information about the system,
4. accepts automation commands from administrators,
5. provides a simple chat channel with the operator,
6. offers a minimalist user interface,
7. after installation, runs a secure process of configuring the connection to the server.

## Key UX assumption
This client must be simple for the end user. The user should not have access to an elaborate administration panel. The interface should be limited to a minimum and focused on:
- connection status,
- basic settings,
- chat,
- information about active assistance,
- possible consent for a connection, if the deployment policy requires it.

At the same time, the architecture must allow the client to run:
- as an application with a simple UI,
- as a service/system service running in the background,
- optionally as a more hidden/managed deployment mode in corporate environments, **but only while preserving compliance with the law, security policies, and the transparency required in a given environment**.

## Installation and registration process
During Agent client installation, a prompt must appear asking for the BetterDesk server address to be entered.

Required flow:
1. the user enters the server address,
2. the client validates the address format,
3. the client performs a connection test,
4. the client checks:
   - server availability,
   - version/protocol compatibility,
   - the possibility of registration,
   - certificate / trust correctness,
5. if the test passes, the client proceeds to secure registration,
6. after registration, a selective configuration synchronization is performed,
7. only after a successful synchronization does the client unlock the full remote management function.

If the server fails validation:
- the installation should not enable full functionality,
- the user should receive a clear message,
- the logic must prevent unauthorized or incorrect connections.

## Agent client features

### 1. Device registration and identity
The Agent client must:
- generate or receive a unique device identifier,
- register securely with the server,
- maintain a persistent but rotatable cryptographic identity,
- support registration renewal,
- support assignment to groups, tenants, policies, or locations.

### 2. Remote access
The client must allow administrators to:
- remotely view the screen,
- remotely control the device,
- transfer files, if the project supports it,
- chat with the user,
- run multi-session scenarios in accordance with the permission policy,
- report connection quality and hardware capabilities.

The Agent must support:
- quality adaptation,
- adjustment to a weaker link,
- selective activation of advanced features only after a successful synchronization with the server.

### 3. System information collection
The Agent client must report — in accordance with the privacy policy and the permission scope — information such as:
- host name,
- operating system,
- system version,
- CPU architecture,
- RAM,
- basic processor information,
- network addresses,
- device name,
- online/offline status,
- client version,
- state of the client services,
- diagnostic metrics,
- optionally information about monitors, codec capabilities, and acceleration.

Do not collect unnecessary data. Apply the data minimization principle.

### 4. Administrative automation
The Agent client must support the execution of remotely assigned administrative and automation tasks, such as:
- running approved scripts,
- executing administrative commands,
- deploying policies,
- collecting diagnostics,
- responding to tasks assigned by operators.

Security requirements for automation:
- task signing or a secure authorization model,
- validation of the command source,
- a strict permission model,
- an audit of all executed actions,
- command scope restrictions,
- resistance to abuse,
- the possibility of disabling or restricting the feature via server policy.

### 5. Chat
The Agent client must enable simple contact between the user and the operator:
- sending and receiving messages,
- notifications about new messages,
- information about the active session,
- basic history or history limited by policy.

### 6. Minimal settings
The end-user interface should expose only the basic options:
- connection status,
- server address,
- connection test,
- version information,
- basic privacy and consent settings,
- restart the service,
- send diagnostics / submit a help request.

No elaborate technical settings for the user.

## Background operation mode
The Agent client should support:
- running as a system service,
- autostart,
- resilience to system restarts,
- a self-healing / watchdog mechanism if the project architecture allows it,
- secure updates,
- silent mode for corporate deployments.

All "hidden operation" features must be designed in accordance with:
- legality,
- deployment transparency rules,
- the organization's policies,
- security requirements and the consent of the environment administrator.

## Security — critical requirements
This must be a high-trust component, so security is essential.

Requirements:
- secure device registration,
- mutual authorization with the server,
- secure secret storage,
- communication encryption,
- certificate pinning or a secure trust model,
- protection against impersonation of the server,
- protection against unauthorized control of the device,
- token and session rotation,
- local process hardening,
- restriction of permissions to the necessary minimum,
- an explicit distinction of attended/unattended modes if the project supports it,
- full audit logging of administrative actions,
- a secure update mechanism,
- validation of configuration fetched from the server,
- sandboxing or risk limitation for automation tasks where possible.

## System compatibility
The Agent client must run as widely as possible on:
- Windows,
- Linux,
- macOS.

Account for:
- installers per platform,
- system services,
- differences in permissions and UAC,
- screen and input capture,
- differences in the firewall and networking,
- differences in autostart,
- secret storage,
- differences in running PowerShell/Shell scripts.

## Implementation requirements
Based on the current `BetterDesk` project:
1. analyze the existing client and server modules,
2. reuse as much as possible of what already exists,
3. design the Agent client as a lightweight and stable component,
4. separate the UI part from the service/daemon part,
5. use Go wherever a stable system, communication, and service layer is needed,
6. use JavaScript/HTML/CSS wherever the current project architecture already supports it,
7. prepare a module structure suitable for long-term maintenance.

## Synchronization after registration
After the first connection, the client should not activate all features right away. It must work in stages:
- stage 1: server validation,
- stage 2: registration,
- stage 3: basic configuration synchronization,
- stage 4: verification of policies and permissions,
- stage 5: activation of the remote management features,
- stage 6: periodic selective synchronization.

The synchronization must be:
- fault-tolerant,
- resumable,
- secure,
- auditable,
- minimal in terms of the amount of data transferred.

## Testing and quality
Prepare the solution together with a plan for:
- unit tests,
- integration tests,
- client registration tests,
- security tests,
- automation tests,
- system compatibility tests,
- update tests,
- tests of resilience to connection loss,
- reconfiguration tests after a change of server or certificate.

## Expected result
Generate a complete concept and implementation of the **BetterDesk Agent Client**, including:
- architecture,
- directory structure,
- installation process,
- server onboarding,
- connection validation,
- secure registration,
- synchronization mechanism,
- remote access,
- system information collection module,
- automation module,
- chat module,
- minimal user interface,
- service/system daemon mode,
- security mechanisms,
- cross-platform build and deployment strategy.

If the repository has limitations that prevent the full realization of any element, describe them honestly and propose the best possible intermediate architecture consistent with the current state of the project.