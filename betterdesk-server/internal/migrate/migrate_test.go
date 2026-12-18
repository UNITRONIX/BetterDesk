package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/unitronix/betterdesk-server/db"
)

func openPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

func openSourceForTest(path string) error {
	source, err := db.OpenSQLite(path)
	if err != nil {
		return err
	}
	defer source.Close()
	if err := source.Migrate(); err != nil {
		return err
	}
	return source.SetConfig("seeded", "yes")
}

func TestConvertValue(t *testing.T) {
	cases := []struct {
		name string
		raw  any
		col  targetColumn
		want any
	}{
		{"int to bool true", int64(1), targetColumn{name: "flag", dataType: "boolean"}, true},
		{"int to bool false", int64(0), targetColumn{name: "flag", dataType: "boolean"}, false},
		{"text to bool", "true", targetColumn{name: "flag", dataType: "boolean"}, true},
		{"int to text", int64(42), targetColumn{name: "label", dataType: "text"}, "42"},
		{"text to bigint", "42", targetColumn{name: "count", dataType: "bigint"}, int64(42)},
		{"float text to integer", "42.9", targetColumn{name: "count", dataType: "integer"}, int64(42)},
		{"nullable empty timestamp", "", targetColumn{name: "at", dataType: "timestamp with time zone", nullable: true}, nil},
		{"empty timestamp not null", "", targetColumn{name: "at", dataType: "timestamp with time zone"}, time.Time{}},
		{"json empty", "", targetColumn{name: "doc", dataType: "jsonb"}, nil},
		{"null stays null", nil, targetColumn{name: "doc", dataType: "text"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := convertValue(tc.raw, tc.col)
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("got %#v, want %#v", got, tc.want)
			}
		})
	}

	parsed, err := convertValue("2026-12-12 10:30:00", targetColumn{name: "at", dataType: "timestamp with time zone"})
	if err != nil {
		t.Fatalf("parse timestamp: %v", err)
	}
	if parsed.(time.Time).UTC().Format(time.RFC3339) != "2026-12-12T10:30:00Z" {
		t.Fatalf("unexpected timestamp: %v", parsed)
	}
}

func TestRedactDSN(t *testing.T) {
	urlDSN := "postgres://user:secret@db.example:5432/betterdesk"
	if got := RedactedDSN(urlDSN); strings.Contains(got, "secret") || !strings.Contains(got, "user") {
		t.Fatalf("URL DSN not redacted: %s", got)
	}
	keywordDSN := "host=db user=betterdesk password=secret dbname=betterdesk"
	if got := RedactedDSN(keywordDSN); strings.Contains(got, "secret") || !strings.Contains(got, "password=xxxxx") {
		t.Fatalf("keyword DSN not redacted: %s", got)
	}
}

func TestQuoteIdent(t *testing.T) {
	if got := quoteIdent(`weird"name`); got != `"weird""name"` {
		t.Fatalf("quoteIdent = %s", got)
	}
	if safeIdentifier("users; DROP TABLE peers") {
		t.Fatal("unsafe identifier accepted")
	}
}

func TestOrderTablesParentsBeforeChildren(t *testing.T) {
	tables := []string{"alert_history", "alert_rules", "audit_log", "device_group_members",
		"device_groups", "users", "user_group_members", "user_groups"}
	edges := map[string][]string{
		"alert_history":        {"alert_rules"},
		"audit_log":            {"users"},
		"device_group_members": {"device_groups"},
		"user_group_members":   {"user_groups"},
	}
	got := orderTables(tables, edges)
	if len(got) != len(tables) {
		t.Fatalf("ordered tables = %v, want all %d tables", got, len(tables))
	}
	index := make(map[string]int, len(got))
	for i, name := range got {
		if _, dup := index[name]; dup {
			t.Fatalf("table %q appears twice in %v", name, got)
		}
		index[name] = i
	}
	for child, parents := range edges {
		for _, parent := range parents {
			if index[parent] > index[child] {
				t.Fatalf("parent %q sorted after child %q: %v", parent, child, got)
			}
		}
	}

	// A cycle cannot be ordered; every table must still be emitted once.
	cycled := orderTables([]string{"a", "b", "c"}, map[string][]string{"a": {"b"}, "b": {"a"}})
	if strings.Join(cycled, ",") != "c,a,b" {
		t.Fatalf("cycle order = %v, want c,a,b", cycled)
	}
}

// TestRunCopiesSQLiteToPostgres needs a throwaway PostgreSQL database:
//
//	BETTERDESK_TEST_POSTGRES_DSN=postgres://user:pass@host:5432/db go test ./internal/migrate/
//
// It creates a temporary schema, migrates into it, and drops it afterwards, so
// the database itself is not modified beyond transient schema churn.
func TestRunCopiesSQLiteToPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("BETTERDESK_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN not set")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("migtest_%d", time.Now().UnixNano())
	admin, err := openPool(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+quoteIdent(schema)); err != nil {
		admin.Close()
		t.Fatalf("create schema: %v", err)
	}
	defer func() {
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+quoteIdent(schema)+` CASCADE`)
		admin.Close()
	}()

	sourcePath := t.TempDir() + "/source.sqlite"
	if err := openSourceForTest(sourcePath); err != nil {
		t.Fatalf("prepare source: %v", err)
	}

	scoped := dsn
	if strings.Contains(scoped, "?") {
		scoped += "&search_path=" + schema
	} else {
		scoped += "?search_path=" + schema
	}

	report, err := Run(ctx, Options{
		SourcePath: sourcePath,
		TargetDSN:  scoped,
		SkipBackup: true,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if report.TotalCopied == 0 {
		t.Fatalf("nothing copied: %+v", report)
	}

	var value string
	if err := admin.QueryRow(ctx, `SELECT value FROM `+quoteIdent(schema)+`.server_config WHERE key='seeded'`).Scan(&value); err != nil {
		t.Fatalf("read target: %v", err)
	}
	if value != "yes" {
		t.Fatalf("value = %q", value)
	}
}

// TestRunOrdersForeignKeysAndReportsFailedRows reproduces issue #593: a child
// table sorted before its parent lost every row silently, and a row rejected
// by the target was counted as skipped instead of failing the run.
func TestRunOrdersForeignKeysAndReportsFailedRows(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("BETTERDESK_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN not set")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("migfk_%d", time.Now().UnixNano())
	admin, err := openPool(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+quoteIdent(schema)); err != nil {
		admin.Close()
		t.Fatalf("create schema: %v", err)
	}
	defer func() {
		_, _ = admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+quoteIdent(schema)+` CASCADE`)
		admin.Close()
	}()
	// zz_child sorts before zz_parent alphabetically and references it, so an
	// alphabetical copy hits the foreign key on every child row.
	if _, err := admin.Exec(ctx, `
		CREATE TABLE `+quoteIdent(schema)+`.zz_parent (id bigint PRIMARY KEY, name text);
		CREATE TABLE `+quoteIdent(schema)+`.zz_child (
			id bigint PRIMARY KEY,
			parent_id bigint NOT NULL REFERENCES `+quoteIdent(schema)+`.zz_parent(id)
		)`); err != nil {
		t.Fatalf("create fixture tables: %v", err)
	}

	sourcePath := filepath.Join(t.TempDir(), "source.sqlite")
	src, err := sql.Open("sqlite", sourcePath)
	if err != nil {
		t.Fatalf("open source: %v", err)
	}
	if _, err := src.Exec(`
		CREATE TABLE zz_parent (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE zz_child (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL REFERENCES zz_parent(id));
		INSERT INTO zz_parent (id, name) VALUES (1, 'ok');
		INSERT INTO zz_child (id, parent_id) VALUES (1, 1);
		INSERT INTO zz_child (id, parent_id) VALUES (2, 999);
	`); err != nil {
		src.Close()
		t.Fatalf("prepare source: %v", err)
	}
	src.Close()

	scoped := dsn
	if strings.Contains(scoped, "?") {
		scoped += "&search_path=" + schema
	} else {
		scoped += "?search_path=" + schema
	}
	report, err := Run(ctx, Options{
		SourcePath: sourcePath,
		TargetDSN:  scoped,
		SkipBackup: true,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	byName := make(map[string]TableReport, len(report.Tables))
	for _, tr := range report.Tables {
		byName[tr.Name] = tr
	}
	parent := byName["zz_parent"]
	if parent.Copied != 1 || parent.Failed != 0 {
		t.Fatalf("zz_parent report = %+v, want 1 copied and 0 failed", parent)
	}
	child := byName["zz_child"]
	if child.Copied != 1 || child.Failed != 1 {
		t.Fatalf("zz_child report = %+v, want 1 copied and 1 failed", child)
	}
	if len(child.FailureReasons) == 0 || !strings.Contains(strings.ToLower(strings.Join(child.FailureReasons, " ")), "foreign key") {
		t.Fatalf("zz_child failure reasons should name the foreign key violation: %v", child.FailureReasons)
	}
	if report.TotalFailed != 1 || !report.Incomplete {
		t.Fatalf("report failed=%d incomplete=%v, want 1 and true", report.TotalFailed, report.Incomplete)
	}

	var copiedRows int
	if err := admin.QueryRow(ctx, `SELECT COUNT(*) FROM `+quoteIdent(schema)+`.zz_child`).Scan(&copiedRows); err != nil {
		t.Fatalf("count target rows: %v", err)
	}
	if copiedRows != 1 {
		t.Fatalf("zz_child rows in target = %d, want 1", copiedRows)
	}
}
