package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/thedavidweng/rainforest/internal/credstore"
)

type cachedSettings struct {
	val   Settings
	stamp [2]int64
}

type Store struct {
	db   *sql.DB
	path string

	settingsMu    sync.RWMutex
	settingsCache *cachedSettings

	prepUpdateTransfer     lazyStmt
	prepGetTransfer        lazyStmt
	prepUpdateTransferItem lazyStmt
	prepUpsertTrackedFile  lazyStmt
}

func DefaultDBPath() string {
	dir := credstore.DefaultDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "state.db")
}

func Open(ctx context.Context, dbPath string) (*Store, error) {
	cleaned := strings.TrimSpace(dbPath)
	if cleaned == "" {
		cleaned = DefaultDBPath()
	}
	if cleaned == "" {
		return nil, errors.New("cannot resolve persistent state database path: user data directory unavailable")
	}
	if cleaned != ":memory:" && !strings.HasPrefix(cleaned, "file:") {
		cleaned = filepath.Clean(cleaned)
		if err := os.MkdirAll(filepath.Dir(cleaned), 0o700); err != nil {
			return nil, fmt.Errorf("create db directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", cleaned)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	st := &Store{db: db, path: cleaned}
	if err := st.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return st, nil
}

func (s *Store) Path() string {
	return s.path
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

const updateTransferSQL = `
	UPDATE transfers SET
		stage = ?,
		source_summary = ?,
		dest_node_id = ?,
		dest_local_dir = ?,
		conflict_policy = ?,
		bytes_done = ?,
		bytes_total = ?,
		items_done = ?,
		items_skipped = ?,
		items_failed = ?,
		items_unconfirmed = ?,
		items_total = ?,
		error_code = ?,
		error_message = ?,
		updated_at = ?,
		finished_at = ?
	WHERE id = ?
`

const getTransferSQL = `
	SELECT ` + transferColumns + `
	FROM transfers WHERE id = ?
`

const updateTransferItemSQL = `
	UPDATE transfer_items SET
		local_path = ?,
		name = ?,
		media_type = ?,
		size = ?,
		md5 = ?,
		remote_node_id = ?,
		status = ?,
		bytes_done = ?,
		error_message = ?,
		updated_at = ?,
		remote_dir = ?
	WHERE id = ?
`

const upsertTrackedFileSQL = `
	INSERT INTO tracked_files (
		` + trackedFileColumns + `
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(backup_rule_id, rel_path) DO UPDATE SET
		abs_path = excluded.abs_path,
		size = excluded.size,
		mtime_ns = excluded.mtime_ns,
		md5 = excluded.md5,
		remote_node_id = excluded.remote_node_id,
		status = excluded.status,
		last_synced_at = excluded.last_synced_at
`

type lazyStmt struct {
	once sync.Once
	stmt *sql.Stmt
	err  error
}

func (l *lazyStmt) get(ctx context.Context, db *sql.DB, query string) (*sql.Stmt, error) {
	l.once.Do(func() {
		l.stmt, l.err = db.PrepareContext(ctx, query)
	})
	return l.stmt, l.err
}

func (s *Store) execPrepared(ctx context.Context, l *lazyStmt, query string, args ...any) (sql.Result, error) {
	stmt, err := l.get(ctx, s.db, query)
	if err != nil {
		return s.db.ExecContext(ctx, query, args...)
	}
	return stmt.ExecContext(ctx, args...)
}

func (s *Store) queryRowPrepared(ctx context.Context, l *lazyStmt, query string, args ...any) *sql.Row {
	stmt, err := l.get(ctx, s.db, query)
	if err != nil {
		return s.db.QueryRowContext(ctx, query, args...)
	}
	return stmt.QueryRowContext(ctx, args...)
}

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS destination_bindings (id TEXT PRIMARY KEY, scope TEXT NOT NULL);`,
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA synchronous = NORMAL;`,
		`PRAGMA foreign_keys = ON;`,
		`PRAGMA busy_timeout = 5000;`,
		`CREATE TABLE IF NOT EXISTS settings (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			region TEXT NOT NULL DEFAULT '',
			max_metadata_concurrency INTEGER NOT NULL DEFAULT 4,
			max_upload_concurrency INTEGER NOT NULL DEFAULT 2,
			default_conflict_policy TEXT NOT NULL DEFAULT 'skip',
			launch_at_login INTEGER NOT NULL DEFAULT 0,
			close_to_tray INTEGER NOT NULL DEFAULT 1,
			notifications_enabled INTEGER NOT NULL DEFAULT 1,
			backups_stopped INTEGER NOT NULL DEFAULT 0
		);`,
		`INSERT OR IGNORE INTO settings (
			id, region, max_metadata_concurrency, max_upload_concurrency,
			default_conflict_policy, launch_at_login, close_to_tray,
			notifications_enabled, backups_stopped
		) VALUES (1, '', 4, 2, 'skip', 0, 1, 1, 0);`,
		`CREATE TABLE IF NOT EXISTS backup_rules (
			id TEXT PRIMARY KEY,
			local_path TEXT NOT NULL,
			include_videos INTEGER NOT NULL DEFAULT 1,
			schedule_mode TEXT NOT NULL DEFAULT 'immediate',
			interval_minutes INTEGER NOT NULL DEFAULT 15,
			conflict_policy TEXT NOT NULL DEFAULT 'skip',
			destination_node_id TEXT NOT NULL DEFAULT '',
			paused INTEGER NOT NULL DEFAULT 0,
			keep_folder_structure INTEGER NOT NULL DEFAULT 1,
			status TEXT NOT NULL DEFAULT 'active',
			last_scan_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS tracked_files (
			backup_rule_id TEXT NOT NULL,
			rel_path TEXT NOT NULL,
			abs_path TEXT NOT NULL,
			size INTEGER NOT NULL,
			mtime_ns INTEGER NOT NULL,
			md5 TEXT NOT NULL DEFAULT '',
			remote_node_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			last_synced_at TEXT NOT NULL,
			PRIMARY KEY (backup_rule_id, rel_path),
			FOREIGN KEY (backup_rule_id) REFERENCES backup_rules(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS transfers (
			id TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			stage TEXT NOT NULL,
			source_summary TEXT NOT NULL DEFAULT '',
			dest_node_id TEXT NOT NULL DEFAULT '',
			dest_local_dir TEXT NOT NULL DEFAULT '',
			conflict_policy TEXT NOT NULL DEFAULT 'skip',
			bytes_done INTEGER NOT NULL DEFAULT 0,
			bytes_total INTEGER NOT NULL DEFAULT 0,
			items_done INTEGER NOT NULL DEFAULT 0,
			items_skipped INTEGER NOT NULL DEFAULT 0,
			items_failed INTEGER NOT NULL DEFAULT 0,
			items_unconfirmed INTEGER NOT NULL DEFAULT 0,
			items_total INTEGER NOT NULL DEFAULT 0,
			error_code TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			finished_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS transfer_items (
			id TEXT PRIMARY KEY,
			transfer_id TEXT NOT NULL,
			local_path TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			media_type TEXT NOT NULL DEFAULT 'photo',
			size INTEGER NOT NULL DEFAULT 0,
			md5 TEXT NOT NULL DEFAULT '',
			remote_node_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			bytes_done INTEGER NOT NULL DEFAULT 0,
			error_message TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL,
			remote_dir TEXT NOT NULL DEFAULT '',
			FOREIGN KEY (transfer_id) REFERENCES transfers(id) ON DELETE CASCADE
		);`,
		`CREATE INDEX IF NOT EXISTS idx_transfer_items_transfer_id ON transfer_items(transfer_id);`,
		`CREATE INDEX IF NOT EXISTS idx_transfer_items_status ON transfer_items(status);`,
		`DROP INDEX IF EXISTS idx_tracked_files_rule;`,
		`CREATE INDEX IF NOT EXISTS idx_transfer_items_transfer_status ON transfer_items(transfer_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_transfer_items_confirmed_recent ON transfer_items(status, updated_at DESC, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_transfers_created ON transfers(created_at DESC, id DESC);`,
	}

	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("migrate sqlite schema: %w", err)
		}
	}
	for _, c := range []struct{ table, column, ddl string }{
		{"backup_rules", "keep_folder_structure", "INTEGER NOT NULL DEFAULT 0"},
		{"transfer_items", "remote_dir", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn(ctx, c.table, c.column, c.ddl); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ensureColumn(ctx context.Context, table, column, ddl string) error {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return fmt.Errorf("inspect %s: %w", table, err)
	}
	found := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return fmt.Errorf("inspect %s: %w", table, err)
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	if found {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+ddl); err != nil {
		return fmt.Errorf("add %s.%s: %w", table, column, err)
	}
	return nil
}
