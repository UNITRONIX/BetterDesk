// Package hostops defines the privileged host-operation broker protocol used
// by the Go panel. It mirrors the root-owned Linux update broker installed at
// /usr/local/libexec/betterdesk/betterdesk-privileged-update.js so both the
// Node console and the Go server drive the same compiled-in action set.
//
// The broker is versioned independently of the panel: it is root-owned, it is
// refreshed only by a one-time root ensure step, and every call must first
// negotiate the protocol version. An older broker may still expose actions the
// panel no longer trusts, so a stale version fails closed.
package hostops

// BrokerProtocolVersion is the broker protocol this panel expects.
// It must match BROKER_VERSION in betterdesk-privileged-update.js.
//
//	3 — adds the gated deploy_server_binary action.
//	4 — adds the database migration environment commit and the allowlisted stop.
//	5 — adds the validated root-owned SQLite backup action.
const BrokerProtocolVersion = 5

// BrokerPath is the fixed root-owned broker location. The broker must never be
// executed from a panel-writable directory.
const BrokerPath = "/usr/local/libexec/betterdesk/betterdesk-privileged-update.js"

// MaxPayloadBytes is the broker's stdin cap (MAX_PAYLOAD_BYTES).
const MaxPayloadBytes = 16 * 1024

// Action names accepted by the broker.
const (
	ActionCheck                  = "check"
	ActionDaemonReload           = "daemon_reload"
	ActionRestart                = "restart"
	ActionStop                   = "stop"
	ActionWriteConnectionEnv     = "write_connection_env"
	ActionMigrateDatabase        = "migrate-database-to-postgres"
	ActionBackupSQLite           = "backup-sqlite-database"
	ActionWriteEnv               = "write_env"
	ActionRestoreEnv             = "restore_env"
	ActionDeployServerBinary     = "deploy_server_binary"
	ActionDeployServerBinaryStub = "deploy_server_binary_check"
	// ActionRestoreServerBinary restores the newest timestamped binary backup
	// (stage H2 file actions; the broker predates it and refuses).
	ActionRestoreServerBinary = "restore_server_binary"
	// ActionStageServerBinary copies a caller-supplied, checksum-verified file
	// into the daemon's root-owned staging directory (stage H2 review fix):
	// deploy_server_binary then only accepts sources from that directory, so a
	// compromised panel cannot pre-plant files under the deploy allowlist.
	ActionStageServerBinary = "stage_server_binary"
)

// Service allowlists mirrored from the broker. The panel enforces them before
// invoking so a typo cannot reach sudo; the broker (or hostd config) enforces
// them again. Linux systemd unit names and the Windows NSSM service names are
// both listed; the daemon's own allowlist narrows it to what is installed.
var (
	RestartableServices = map[string]bool{
		"betterdesk-console": true, "betterdesk-server": true,
		"BetterDeskConsole": true, "BetterDeskServer": true,
	}
	StoppableServices = map[string]bool{"betterdesk-server": true, "BetterDeskServer": true}
)

// Response is the broker's stdout JSON. Success responses carry the echoed
// action plus action-specific fields; refusals arrive as {success:false,
// error:"..."} on exit code 1.
type Response struct {
	Success bool   `json:"success"`
	Action  string `json:"action,omitempty"`
	Version int    `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`

	Service    string `json:"service,omitempty"`
	Allowed    *bool  `json:"allowed,omitempty"`
	Reason     string `json:"reason,omitempty"`
	TargetPath string `json:"targetPath,omitempty"`
	BackupPath string `json:"backupPath,omitempty"`
}

// Request is one broker call. Fields beyond Action are action-specific, and
// the JSON encoder drops the empty ones so the payload matches what the Node
// helper sends today. The SHA256/Size/Commit trio rides only on the H2
// deploy_server_binary calls: the daemon verifies the staged artifact against
// them before it touches the live binary, and an older broker simply ignores
// unknown fields.
type Request struct {
	Action  string         `json:"action"`
	Service string         `json:"service,omitempty"`
	Source  string         `json:"source,omitempty"`
	Vars    map[string]any `json:"vars,omitempty"`
	SHA256  string         `json:"sha256,omitempty"`
	Size    int64          `json:"size,omitempty"`
	Commit  string         `json:"commit,omitempty"`
}
