package migrate

import (
	"context"
	"fmt"
	"os"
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
