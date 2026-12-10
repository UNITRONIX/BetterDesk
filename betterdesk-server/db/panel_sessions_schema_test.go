package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGoConsoleSessionsDoesNotCollideWithConsoleSchema guards the one mistake
// that a schema name can make invisible: reusing a table the Node console
// already owns. `CREATE TABLE IF NOT EXISTS` would then succeed silently
// against the console's columns and every insert would fail at runtime.
//
// This was found on a real deployment (betterdesk-test) where the Node
// express-session store already had a panel_sessions table with
// (sid, session_json, user_id, …) and 39 live sessions.
func TestGoConsoleSessionsDoesNotCollideWithConsoleSchema(t *testing.T) {
	consoleSessionStore := filepath.Join("..", "..", "web-nodejs", "services", "databaseSessionStore.js")
	raw, err := os.ReadFile(consoleSessionStore)
	if err != nil {
		t.Skipf("console session store not available: %v", err)
	}
	body := string(raw)

	const goTable = "go_console_sessions"
	if !strings.Contains(body, "panel_sessions") {
		t.Skip("console no longer defines panel_sessions; revisit this guard")
	}
	if strings.Contains(body, goTable) {
		t.Fatalf("console session store references %q; the Go store needs a new name", goTable)
	}
	// The Go DDL must not claim the console's table name.
	for _, file := range []string{"panel_sessions_sqlite.go", "panel_sessions_postgres.go", "sqlite.go"} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if strings.Contains(string(source), "CREATE TABLE IF NOT EXISTS panel_sessions") {
			t.Fatalf("%s creates panel_sessions, which the console already owns", file)
		}
		if !strings.Contains(string(source), goTable) {
			t.Fatalf("%s does not mention %s; migrate the store consistently", file, goTable)
		}
	}
}
