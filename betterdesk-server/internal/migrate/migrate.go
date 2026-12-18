// Package migrate copies a BetterDesk SQLite database into PostgreSQL.
//
// The copy is schema-driven rather than table-driven: every table present in
// the source is looked up in the freshly migrated target, the intersection of
// their columns is copied with type conversion, and anything the target does
// not know about is reported as drift instead of silently dropped. This keeps
// the migration working when either schema gains tables between releases.
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "modernc.org/sqlite"

	"github.com/unitronix/betterdesk-server/db"
)

// Options controls a single migration run.
type Options struct {
	// SourcePath is the SQLite database file (or a consistent snapshot of it).
	SourcePath string
	// TargetDSN must be a postgres:// or postgresql:// connection string.
	TargetDSN string
	// DryRun inspects both sides and reports what would be copied without
	// writing anything to the target.
	DryRun bool
	// SkipBackup leaves the source untouched. Used when SourcePath already is a
	// snapshot made by the caller.
	SkipBackup bool
	// BackupDir places the pre-migration copy of the source. Empty means the
	// source directory.
	BackupDir string
	// BatchSize is the number of statements sent per round trip (default 500).
	BatchSize int
	// Log, when set, receives human-readable progress lines.
	Log func(format string, args ...any)
}

// TableReport describes one source table.
type TableReport struct {
	Name            string   `json:"name"`
	SourceRows      int      `json:"sourceRows"`
	Copied          int      `json:"copied"`
	Skipped         int      `json:"skipped"`
	Failed          int      `json:"failed,omitempty"`
	FailureReasons  []string `json:"failureReasons,omitempty"`
	MissingInTarget bool     `json:"missingInTarget,omitempty"`
	CopiedColumns   []string `json:"copiedColumns,omitempty"`
	MissingColumns  []string `json:"missingColumns,omitempty"`
	ExtraColumns    []string `json:"extraColumns,omitempty"`
	SequenceReset   string   `json:"sequenceReset,omitempty"`
	Error           string   `json:"error,omitempty"`
}

// Report is the machine-readable outcome of a run.
type Report struct {
	Source       string        `json:"source"`
	Target       string        `json:"target"`
	DryRun       bool          `json:"dryRun"`
	BackupPath   string        `json:"backupPath,omitempty"`
	Tables       []TableReport `json:"tables"`
	TotalCopied  int           `json:"totalCopied"`
	TotalSkipped int           `json:"totalSkipped"`
	TotalFailed  int           `json:"totalFailed"`
	Incomplete   bool          `json:"incomplete,omitempty"`
	StartedAt    time.Time     `json:"startedAt"`
	DurationMS   int64         `json:"durationMs"`
}

const defaultBatchSize = 500

// recognizedTables are bookkeeping tables that must not be copied. The target
// binary owns its own migration history; copying the source marker would make
// a newer target believe it is already fully migrated.
var skipTables = map[string]bool{
	"betterdesk_migrations": true,
}

// Run performs the migration. It never modifies the source.
func Run(ctx context.Context, opts Options) (*Report, error) {
	report := &Report{
		Source:    opts.SourcePath,
		Target:    redactDSN(opts.TargetDSN),
		DryRun:    opts.DryRun,
		StartedAt: time.Now().UTC(),
	}
	start := time.Now()

	if strings.TrimSpace(opts.SourcePath) == "" {
		return nil, errors.New("migrate: source path is required")
	}
	if !IsPostgresDSN(opts.TargetDSN) {
		return nil, errors.New("migrate: target must be a postgres:// or postgresql:// DSN")
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}
	logf := opts.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}

	if !opts.DryRun && !opts.SkipBackup {
		backupPath, err := backupSource(opts.SourcePath, opts.BackupDir)
		if err != nil {
			return nil, fmt.Errorf("migrate: backup source: %w", err)
		}
		report.BackupPath = backupPath
		logf("backup created: %s", backupPath)
	}

	src, err := openSource(opts.SourcePath)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	if !opts.DryRun {
		// Reuse the server's own DDL so the target always matches this binary.
		target, err := db.OpenPostgres(opts.TargetDSN)
		if err != nil {
			return nil, fmt.Errorf("migrate: open target: %w", err)
		}
		migrateErr := target.Migrate()
		_ = target.Close()
		if migrateErr != nil {
			return nil, fmt.Errorf("migrate: create target schema: %w", migrateErr)
		}
		logf("target schema ready")
	}

	pool, err := pgxpool.New(ctx, opts.TargetDSN)
	if err != nil {
		return nil, fmt.Errorf("migrate: connect target: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("migrate: target ping: %w", err)
	}

	tables, err := listSourceTables(ctx, src)
	if err != nil {
		return nil, err
	}
	if len(tables) == 0 {
		return nil, errors.New("migrate: source has no tables")
	}
	logf("source tables: %d", len(tables))

	tables = orderTablesByForeignKeys(ctx, pool, tables, logf)

	for _, table := range tables {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		tr := copyTable(ctx, src, pool, table, opts.DryRun, batchSize, logf)
		report.Tables = append(report.Tables, tr)
		report.TotalCopied += tr.Copied
		report.TotalSkipped += tr.Skipped
		report.TotalFailed += tr.Failed
	}

	if !opts.DryRun {
		report.Incomplete = migrationIncomplete(report)
	}
	report.DurationMS = time.Since(start).Milliseconds()
	return report, nil
}

// migrationIncomplete reports whether the target is not a full copy of the
// source: any failed row, table error, or source table absent from the target.
func migrationIncomplete(report *Report) bool {
	if report.TotalFailed > 0 {
		return true
	}
	for _, tr := range report.Tables {
		if tr.Error != "" || tr.MissingInTarget {
			return true
		}
	}
	return false
}

// orderTablesByForeignKeys puts referenced tables before the tables that point
// at them, using the foreign keys of the target schema. Without this, a child
// table that sorts before its parent loses every row to an FK violation.
func orderTablesByForeignKeys(ctx context.Context, pool *pgxpool.Pool, tables []string, logf func(string, ...any)) []string {
	edges, err := foreignKeyEdges(ctx, pool)
	if err != nil {
		logf("foreign key order unavailable, copying alphabetically: %v", err)
		return tables
	}
	return orderTables(tables, edges)
}

// foreignKeyEdges maps each child table in the current schema to its parent
// tables. Self-references are ignored because they cannot affect table order.
func foreignKeyEdges(ctx context.Context, pool *pgxpool.Pool) (map[string][]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT child.relname, parent.relname
		FROM pg_constraint c
		JOIN pg_class child ON child.oid = c.conrelid
		JOIN pg_namespace child_ns ON child_ns.oid = child.relnamespace
		JOIN pg_class parent ON parent.oid = c.confrelid
		JOIN pg_namespace parent_ns ON parent_ns.oid = parent.relnamespace
		WHERE c.contype = 'f'
			AND child_ns.nspname = current_schema()
			AND parent_ns.nspname = current_schema()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	edges := make(map[string][]string)
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, err
		}
		if child != parent {
			edges[child] = append(edges[child], parent)
		}
	}
	return edges, rows.Err()
}

// orderTables is a deterministic topological sort: parents first, ties broken
// by the incoming alphabetical order. Tables left in a dependency cycle are
// appended in their incoming order; their rows are then reported per row
// instead of disappearing.
func orderTables(tables []string, edges map[string][]string) []string {
	inScope := make(map[string]bool, len(tables))
	for _, t := range tables {
		inScope[t] = true
	}
	children := make(map[string][]string, len(tables))
	pending := make(map[string]int, len(tables))
	for _, t := range tables {
		seen := make(map[string]bool)
		for _, p := range edges[t] {
			if !inScope[p] || seen[p] {
				continue
			}
			seen[p] = true
			children[p] = append(children[p], t)
			pending[t]++
		}
	}
	ordered := make([]string, 0, len(tables))
	placed := make(map[string]bool, len(tables))
	for len(ordered) < len(tables) {
		next := ""
		for _, t := range tables {
			if !placed[t] && pending[t] == 0 {
				next = t
				break
			}
		}
		if next == "" {
			for _, t := range tables {
				if !placed[t] {
					ordered = append(ordered, t)
					placed[t] = true
				}
			}
			break
		}
		placed[next] = true
		ordered = append(ordered, next)
		for _, c := range children[next] {
			pending[c]--
		}
	}
	return ordered
}

// IsPostgresDSN reports whether the DSN selects the PostgreSQL engine.
func IsPostgresDSN(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

// RedactedDSN masks the password of a PostgreSQL DSN for display.
func RedactedDSN(dsn string) string { return redactDSN(dsn) }

var dsnPasswordRE = regexp.MustCompile(`(?i)(password\s*=\s*)\S+`)

func redactDSN(dsn string) string {
	if strings.TrimSpace(dsn) == "" {
		return ""
	}
	if strings.Contains(dsn, "://") {
		if u, err := url.Parse(dsn); err == nil {
			if u.User != nil {
				u.User = url.UserPassword(u.User.Username(), "xxxxx")
			}
			return u.String()
		}
	}
	return dsnPasswordRE.ReplaceAllString(dsn, "${1}xxxxx")
}

func openSource(path string) (*sql.DB, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("migrate: source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("migrate: source %q is not a regular file", path)
	}
	dsn := "file:" + filepath.ToSlash(path) + "?mode=ro&_busy_timeout=5000"
	handle, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("migrate: open source: %w", err)
	}
	if err := handle.Ping(); err != nil {
		handle.Close()
		return nil, fmt.Errorf("migrate: source ping: %w", err)
	}
	return handle, nil
}

func backupSource(srcPath, backupDir string) (string, error) {
	ts := time.Now().Format("20060102_150405")
	base := filepath.Base(srcPath)
	target := fmt.Sprintf("%s_backup_%s", strings.TrimSuffix(base, filepath.Ext(base)), ts) + filepath.Ext(base)
	if backupDir != "" {
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			return "", err
		}
		target = filepath.Join(backupDir, target)
	} else {
		target = filepath.Join(filepath.Dir(srcPath), target)
	}
	if err := copyFile(srcPath, target); err != nil {
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(srcPath + suffix); err == nil {
			_ = copyFile(srcPath+suffix, target+suffix)
		}
	}
	return target, nil
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

func listSourceTables(ctx context.Context, src *sql.DB) ([]string, error) {
	rows, err := src.QueryContext(ctx, `SELECT name FROM sqlite_master
		WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("migrate: list tables: %w", err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if skipTables[name] {
			continue
		}
		if !safeIdentifier(name) {
			continue
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

type targetColumn struct {
	name       string
	dataType   string
	nullable   bool
	generated  bool
	serialName string
}

func targetColumns(ctx context.Context, pool *pgxpool.Pool, table string) ([]targetColumn, bool, error) {
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM information_schema.tables
		WHERE table_schema = current_schema() AND table_name = $1)`, table).Scan(&exists); err != nil {
		return nil, false, err
	}
	if !exists {
		return nil, false, nil
	}
	rows, err := pool.Query(ctx, `SELECT column_name, data_type, is_nullable,
			COALESCE(is_generated, 'NEVER') <> 'NEVER',
			COALESCE(pg_get_serial_sequence(quote_ident(table_schema) || '.' || quote_ident(table_name), column_name), '')
		FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1
		ORDER BY ordinal_position`, table)
	if err != nil {
		return nil, true, err
	}
	defer rows.Close()
	var columns []targetColumn
	for rows.Next() {
		var c targetColumn
		var nullable string
		if err := rows.Scan(&c.name, &c.dataType, &nullable, &c.generated, &c.serialName); err != nil {
			return nil, true, err
		}
		c.nullable = strings.EqualFold(nullable, "YES")
		columns = append(columns, c)
	}
	return columns, true, rows.Err()
}

func sourceColumns(ctx context.Context, src *sql.DB, table string) ([]string, error) {
	rows, err := src.QueryContext(ctx, `PRAGMA table_info(`+quoteIdent(table)+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		columns = append(columns, name)
	}
	return columns, rows.Err()
}

func copyTable(ctx context.Context, src *sql.DB, pool *pgxpool.Pool, table string,
	dryRun bool, batchSize int, logf func(string, ...any)) TableReport {
	tr := TableReport{Name: table}

	srcCols, err := sourceColumns(ctx, src, table)
	if err != nil {
		tr.Error = err.Error()
		return tr
	}
	if len(srcCols) == 0 {
		tr.Error = "no columns"
		return tr
	}
	if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteIdent(table)).Scan(&tr.SourceRows); err != nil {
		tr.Error = err.Error()
		return tr
	}

	dstCols, exists, err := targetColumns(ctx, pool, table)
	if err != nil {
		tr.Error = err.Error()
		return tr
	}
	if !exists {
		tr.MissingInTarget = true
		logf("%s: target table missing, skipped (%d source rows)", table, tr.SourceRows)
		return tr
	}

	dstByName := make(map[string]targetColumn, len(dstCols))
	for _, c := range dstCols {
		dstByName[c.name] = c
	}
	srcSet := make(map[string]bool, len(srcCols))
	for _, c := range srcCols {
		srcSet[c] = true
	}
	elected := make([]string, 0, len(srcCols))
	var electedCols []targetColumn
	for _, name := range srcCols {
		if c, ok := dstByName[name]; ok && !c.generated {
			elected = append(elected, name)
			electedCols = append(electedCols, c)
		}
	}
	for _, c := range dstCols {
		if !srcSet[c.name] && !c.generated {
			tr.ExtraColumns = append(tr.ExtraColumns, c.name)
		}
	}
	if len(elected) == 0 {
		tr.Error = "no shared columns"
		logf("%s: no shared columns, skipped", table)
		return tr
	}
	tr.CopiedColumns = elected

	// Surface source columns the target cannot store at all.
	for _, name := range srcCols {
		if _, ok := dstByName[name]; !ok {
			tr.MissingColumns = append(tr.MissingColumns, name)
		}
	}

	if !dryRun {
		tr.Copied, tr.Skipped, tr.Failed, tr.FailureReasons, tr.Error = copyRows(ctx, src, pool, table, elected, electedCols, batchSize)
		if tr.Copied > 0 {
			if seq := resetSequence(ctx, pool, table, electedCols); seq != "" {
				tr.SequenceReset = seq
			}
		}
	}
	if tr.MissingColumns != nil {
		sort.Strings(tr.MissingColumns)
	}
	logf("%s: %d copied, %d skipped, %d failed of %d", table, tr.Copied, tr.Skipped, tr.Failed, tr.SourceRows)
	return tr
}

// maxFailureReasons bounds the distinct error texts kept in a report so one
// broken table cannot bloat the job status that the browser polls.
const maxFailureReasons = 8

// copyRows inserts every source row. A row already present in the target
// (ON CONFLICT DO NOTHING, zero rows affected) is a benign duplicate from a
// repeated migration; a row rejected with an error is counted and recorded as
// failed so the copy can never look complete while rows were dropped.
func copyRows(ctx context.Context, src *sql.DB, pool *pgxpool.Pool, table string,
	columns []string, targetCols []targetColumn, batchSize int) (copied, skipped, failed int, reasons []string, errMsg string) {
	selectList := make([]string, len(columns))
	insertList := make([]string, len(columns))
	placeholders := make([]string, len(columns))
	for i, name := range columns {
		selectList[i] = quoteIdent(name)
		insertList[i] = quoteIdent(name)
		placeholders[i] = "$" + strconv.Itoa(i+1)
	}
	query := `INSERT INTO ` + quoteIdent(table) + ` (` + strings.Join(insertList, ", ") + `)
		VALUES (` + strings.Join(placeholders, ", ") + `) ON CONFLICT DO NOTHING`

	rows, err := src.QueryContext(ctx, `SELECT `+strings.Join(selectList, ", ")+` FROM `+quoteIdent(table))
	if err != nil {
		return 0, 0, 0, nil, err.Error()
	}
	defer rows.Close()

	scan := make([]any, len(columns))
	values := make([]any, len(columns))
	for i := range scan {
		scan[i] = &values[i]
	}

	fail := func(reason string) {
		failed++
		for _, r := range reasons {
			if r == reason {
				return
			}
		}
		if len(reasons) < maxFailureReasons {
			reasons = append(reasons, reason)
		}
	}

	count := 0
	batch := &pgx.Batch{}
	flush := func() {
		if batch.Len() == 0 {
			return
		}
		results := pool.SendBatch(ctx, batch)
		for i := 0; i < batch.Len(); i++ {
			tag, err := results.Exec()
			switch {
			case err != nil:
				fail(err.Error())
			case tag.RowsAffected() == 0:
				skipped++
			default:
				copied++
			}
		}
		_ = results.Close()
		batch = &pgx.Batch{}
	}

	for rows.Next() {
		if ctx.Err() != nil {
			return copied, skipped, failed, reasons, ctx.Err().Error()
		}
		if err := rows.Scan(scan...); err != nil {
			fail("row scan failed: " + err.Error())
			continue
		}
		args := make([]any, len(values))
		ok := true
		var convErr error
		for i, raw := range values {
			converted, err := convertValue(raw, targetCols[i])
			if err != nil {
				ok = false
				convErr = err
				break
			}
			args[i] = converted
		}
		if !ok {
			fail("value conversion failed: " + convErr.Error())
			continue
		}
		batch.Queue(query, args...)
		count++
		if count%batchSize == 0 {
			flush()
		}
	}
	flush()
	if err := rows.Err(); err != nil {
		return copied, skipped, failed, reasons, err.Error()
	}
	return copied, skipped, failed, reasons, ""
}

func resetSequence(ctx context.Context, pool *pgxpool.Pool, table string, columns []targetColumn) string {
	for _, c := range columns {
		if c.serialName == "" {
			continue
		}
		query := `SELECT setval($1::regclass, COALESCE((SELECT MAX(` + quoteIdent(c.name) + `) FROM ` +
			quoteIdent(table) + `), 0) + 1, false)`
		if _, err := pool.Exec(ctx, query, c.serialName); err != nil {
			return c.serialName + " (reset failed: " + err.Error() + ")"
		}
		return c.serialName
	}
	return ""
}

func convertValue(raw any, col targetColumn) (any, error) {
	switch v := raw.(type) {
	case nil:
		return nil, nil
	case []byte:
		if isTextType(col.dataType) {
			return string(v), nil
		}
		if isByteaType(col.dataType) {
			return v, nil
		}
		return convertStringValue(string(v), col)
	case string:
		return convertStringValue(v, col)
	case int64:
		return convertNumericValue(float64(v), v, true, col)
	case float64:
		return convertNumericValue(v, 0, false, col)
	case bool:
		if isBoolType(col.dataType) {
			return v, nil
		}
		if v {
			return int64(1), nil
		}
		return int64(0), nil
	case time.Time:
		if isTimeType(col.dataType) {
			return v, nil
		}
		return v.Format(time.RFC3339), nil
	default:
		return convertStringValue(fmt.Sprint(v), col)
	}
}

func convertStringValue(s string, col targetColumn) (any, error) {
	switch {
	case isTimeType(col.dataType):
		if strings.TrimSpace(s) == "" {
			if col.nullable {
				return nil, nil
			}
			return time.Time{}, nil
		}
		t, ok := parseTimeString(s)
		if !ok {
			if col.nullable {
				return nil, nil
			}
			return time.Time{}, nil
		}
		return t, nil
	case isBoolType(col.dataType):
		return parseBool(s), nil
	case isByteaType(col.dataType):
		return []byte(s), nil
	case isIntegerType(col.dataType):
		value := strings.TrimSpace(s)
		if value == "" {
			return nil, nil
		}
		if i, err := strconv.ParseInt(value, 10, 64); err == nil {
			return i, nil
		}
		if f, err := strconv.ParseFloat(value, 64); err == nil {
			return int64(f), nil
		}
		return nil, fmt.Errorf("cannot convert %q to %s", s, col.dataType)
	case isFloatType(col.dataType):
		value := strings.TrimSpace(s)
		if value == "" {
			return nil, nil
		}
		return strconv.ParseFloat(value, 64)
	case isJSONType(col.dataType):
		if strings.TrimSpace(s) == "" {
			return nil, nil
		}
		return s, nil
	default:
		return s, nil
	}
}

func convertNumericValue(f float64, i int64, isInt bool, col targetColumn) (any, error) {
	switch {
	case isBoolType(col.dataType):
		if isInt {
			return i != 0, nil
		}
		return f != 0, nil
	case isTimeType(col.dataType):
		if isInt {
			return time.Unix(i, 0).UTC(), nil
		}
		return time.Unix(int64(f), 0).UTC(), nil
	case isIntegerType(col.dataType):
		if isInt {
			return i, nil
		}
		return int64(f), nil
	case isFloatType(col.dataType):
		return f, nil
	default:
		if isInt {
			return strconv.FormatInt(i, 10), nil
		}
		return strconv.FormatFloat(f, 'f', -1, 64), nil
	}
}

func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "t", "yes", "on":
		return true
	default:
		return false
	}
}

func parseTimeString(s string) (time.Time, bool) {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func isTextType(t string) bool {
	switch t {
	case "text", "character varying", "character", "citext", "name", "uuid":
		return true
	}
	return false
}

func isBoolType(t string) bool { return t == "boolean" }

func isByteaType(t string) bool { return t == "bytea" }

func isIntegerType(t string) bool {
	switch t {
	case "smallint", "integer", "bigint":
		return true
	}
	return false
}

func isFloatType(t string) bool {
	switch t {
	case "numeric", "real", "double precision":
		return true
	}
	return false
}

func isTimeType(t string) bool {
	switch t {
	case "timestamp with time zone", "timestamp without time zone", "date", "time with time zone", "time without time zone":
		return true
	}
	return false
}

func isJSONType(t string) bool { return t == "json" || t == "jsonb" }

func safeIdentifier(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, c := range name {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
