package db

import "errors"

// MigrationMarkerRecorder records completed one-shot migrations in the shared
// betterdesk_migrations ledger. The interface is separate from Database so
// lightweight implementations used by tools and tests stay unaffected.
type MigrationMarkerRecorder interface {
	RecordMigrationMarker(name, details string) error
}

var _ MigrationMarkerRecorder = (*SQLiteDB)(nil)
var _ MigrationMarkerRecorder = (*PostgresDB)(nil)

func (s *SQLiteDB) RecordMigrationMarker(name, details string) error {
	if name == "" {
		return errors.New("db: migration marker name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO betterdesk_migrations (name, status, details)
		VALUES (?, 'complete', ?)
		ON CONFLICT(name) DO UPDATE SET status = 'complete',
			completed_at = datetime('now'), details = excluded.details`,
		name, details)
	return err
}

func (pg *PostgresDB) RecordMigrationMarker(name, details string) error {
	if name == "" {
		return errors.New("db: migration marker name is required")
	}
	_, err := pg.pool.Exec(pg.ctx, `
		INSERT INTO betterdesk_migrations (name, status, details)
		VALUES ($1, 'complete', $2)
		ON CONFLICT (name) DO UPDATE SET status = 'complete',
			completed_at = NOW(), details = EXCLUDED.details`,
		name, details)
	return err
}
