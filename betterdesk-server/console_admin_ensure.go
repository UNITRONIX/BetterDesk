package main

// -ensure-console-admin gives the installers one deterministic way to create or
// reset the console administrator in the primary database, on SQLite and
// PostgreSQL alike. It exists so betterdesk.sh / betterdesk-docker.sh /
// betterdesk.ps1 stop writing password hashes into database files directly.
//
// The hash is bcrypt on purpose: that is what the Node.js console writes and
// verifies, so an account created here behaves exactly like one created by the
// panel. The password arrives on stdin, never on the command line.
//
// Machine-readable exit codes:
//
//	0  administrator ensured (created, updated or already matching)
//	2  invalid input (missing/short password, bad username, SSO-bound account)
//	3  database failure
//
// One JSON line is printed to stdout on success; diagnostics go to stderr.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	ensureConsoleAdminOK    = 0
	ensureConsoleAdminInput = 2
	ensureConsoleAdminDB    = 3

	ensureConsoleAdminMinPassword = 8
	ensureConsoleAdminMaxPassword = 72 // bcrypt input limit
)

type ensureConsoleAdminReport struct {
	Status   string `json:"status"` // created | updated | unchanged
	Username string `json:"username"`
	Role     string `json:"role"`
	Database string `json:"database"` // sqlite | postgres
}

func runEnsureConsoleAdmin(cfg *config.Config, stdin io.Reader, stdout, stderr io.Writer) int {
	username := strings.TrimSpace(os.Getenv("BETTERDESK_ADMIN_USER"))
	if username == "" {
		username = "admin"
	}
	if !db.ValidUsername(username) {
		fmt.Fprintf(stderr, "betterdesk-server: invalid admin username %q (allowed: letters, digits, _ . @ -; 3-64 chars)\n", username)
		return ensureConsoleAdminInput
	}

	password, err := readPasswordFromStdin(stdin)
	if err != nil || len(password) < ensureConsoleAdminMinPassword {
		fmt.Fprintf(stderr, "betterdesk-server: admin password must be at least %d characters and arrive on stdin\n", ensureConsoleAdminMinPassword)
		return ensureConsoleAdminInput
	}
	if len(password) > ensureConsoleAdminMaxPassword {
		fmt.Fprintf(stderr, "betterdesk-server: admin password must be at most %d bytes (bcrypt limit)\n", ensureConsoleAdminMaxPassword)
		return ensureConsoleAdminInput
	}

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintf(stderr, "betterdesk-server: open database: %v\n", err)
		return ensureConsoleAdminDB
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		fmt.Fprintf(stderr, "betterdesk-server: run migrations: %v\n", err)
		return ensureConsoleAdminDB
	}

	status, user, err := ensureConsoleAdminInDatabase(database, username, password)
	if err != nil {
		fmt.Fprintf(stderr, "betterdesk-server: %v\n", err)
		return ensureConsoleAdminInput
	}

	encoded, err := json.Marshal(ensureConsoleAdminReport{
		Status:   status,
		Username: user.Username,
		Role:     user.Role,
		Database: databaseLabel(cfg.DBPath),
	})
	if err != nil {
		fmt.Fprintf(stderr, "betterdesk-server: encode report: %v\n", err)
		return ensureConsoleAdminDB
	}
	fmt.Fprintln(stdout, string(encoded))
	return ensureConsoleAdminOK
}

// ensureConsoleAdminInDatabase creates the account when it is missing and
// refreshes the password when it exists. An account bound to an external
// identity provider is left alone: writing a local password would silently
// create a second login path the operator never asked for.
func ensureConsoleAdminInDatabase(database db.Database, username, password string) (string, *db.User, error) {
	user, err := database.GetUser(username)
	if err != nil {
		return "", nil, fmt.Errorf("look up user %q: %w", username, err)
	}

	if user == nil {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return "", nil, fmt.Errorf("hash password: %w", err)
		}
		created := &db.User{
			Username:     username,
			PasswordHash: string(hash),
			Role:         auth.RoleAdmin,
			AuthProvider: db.AuthProviderLocal,
		}
		if err := database.CreateUser(created); err != nil {
			return "", nil, fmt.Errorf("create user %q: %w", username, err)
		}
		return "created", created, nil
	}

	if provider := strings.TrimSpace(user.AuthProvider); provider != "" && provider != db.AuthProviderLocal {
		return "", nil, fmt.Errorf("user %q uses %s authentication; change the password at the identity provider instead", username, provider)
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) == nil {
		return "unchanged", user, nil
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", nil, fmt.Errorf("hash password: %w", err)
	}
	user.PasswordHash = string(hash)
	if err := database.UpdateUser(user); err != nil {
		return "", nil, fmt.Errorf("update user %q: %w", username, err)
	}
	return "updated", user, nil
}

// readPasswordFromStdin reads the first line, up to a defensive limit, and
// strips the trailing CR/LF the installers send. Leading and trailing spaces
// are part of the password.
func readPasswordFromStdin(stdin io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(stdin, 1024))
	if err != nil {
		return "", err
	}
	line := string(raw)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	return strings.TrimSuffix(line, "\r"), nil
}

func databaseLabel(dsn string) string {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		return "postgres"
	}
	return "sqlite"
}
