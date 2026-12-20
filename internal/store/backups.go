package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
)

func (s *Store) settingsFileStamp() (stamp [2]int64, fileBacked bool) {
	if s.path == "" || s.path == ":memory:" || strings.HasPrefix(s.path, "file:") {
		return stamp, false
	}
	if fi, err := os.Stat(s.path + "-wal"); err == nil {
		stamp[1] = fi.ModTime().UnixNano() + fi.Size()
	} else if fi, err := os.Stat(s.path); err == nil {
		stamp[0] = fi.ModTime().UnixNano() + fi.Size()
	}
	return stamp, true
}

func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
	stamp, fileBacked := s.settingsFileStamp()
	s.settingsMu.RLock()
	if cached := s.settingsCache; cached != nil && (!fileBacked || cached.stamp == stamp) {
		out := cached.val
		s.settingsMu.RUnlock()
		return out, nil
	}
	s.settingsMu.RUnlock()

	var out Settings
	var conflict string
	var launch, tray, notify, stopped int
	err := s.db.QueryRowContext(ctx, `
		SELECT region, max_metadata_concurrency, max_upload_concurrency,
		       default_conflict_policy, launch_at_login, close_to_tray,
		       notifications_enabled, backups_stopped
		FROM settings WHERE id = 1
	`).Scan(
		&out.Region,
		&out.MaxMetadataConcurrency,
		&out.MaxUploadConcurrency,
		&conflict,
		&launch,
		&tray,
		&notify,
		&stopped,
	)
	if err != nil {
		return Settings{}, fmt.Errorf("query settings: %w", err)
	}
	out.DefaultConflictPolicy = normalizeConflict(aphotos.ConflictPolicy(conflict))
	out.LaunchAtLogin = launch != 0
	out.CloseToTray = tray != 0
	out.NotificationsEnabled = notify != 0
	out.BackupsStopped = stopped != 0
	if out.MaxMetadataConcurrency <= 0 {
		out.MaxMetadataConcurrency = 4
	}
	if out.MaxUploadConcurrency <= 0 {
		out.MaxUploadConcurrency = 2
	}
	if fileBacked {
		if stamp2, _ := s.settingsFileStamp(); stamp2 != stamp {
			return out, nil
		}
	}
	s.settingsMu.Lock()
	s.settingsCache = &cachedSettings{val: out, stamp: stamp}
	s.settingsMu.Unlock()
	return out, nil
}

func (s *Store) UpdateSettings(ctx context.Context, cfg Settings) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	metaConc := cfg.MaxMetadataConcurrency
	if metaConc <= 0 {
		metaConc = 4
	}
	upConc := cfg.MaxUploadConcurrency
	if upConc <= 0 {
		upConc = 2
	}
	conflict := normalizeConflict(cfg.DefaultConflictPolicy)
	_, err := s.db.ExecContext(ctx, `
		UPDATE settings SET
			region = ?,
			max_metadata_concurrency = ?,
			max_upload_concurrency = ?,
			default_conflict_policy = ?,
			launch_at_login = ?,
			close_to_tray = ?,
			notifications_enabled = ?,
			backups_stopped = ?
		WHERE id = 1
	`,
		strings.ToLower(strings.TrimSpace(cfg.Region)),
		metaConc,
		upConc,
		string(conflict),
		boolToInt(cfg.LaunchAtLogin),
		boolToInt(cfg.CloseToTray),
		boolToInt(cfg.NotificationsEnabled),
		boolToInt(cfg.BackupsStopped),
	)
	if err != nil {
		return fmt.Errorf("update settings: %w", err)
	}
	cached := Settings{
		Region:                 strings.ToLower(strings.TrimSpace(cfg.Region)),
		MaxMetadataConcurrency: metaConc,
		MaxUploadConcurrency:   upConc,
		DefaultConflictPolicy:  conflict,
		LaunchAtLogin:          cfg.LaunchAtLogin,
		CloseToTray:            cfg.CloseToTray,
		NotificationsEnabled:   cfg.NotificationsEnabled,
		BackupsStopped:         cfg.BackupsStopped,
	}
	stamp, fileBacked := s.settingsFileStamp()
	if !fileBacked {
		stamp = [2]int64{}
	}
	s.settingsCache = &cachedSettings{val: cached, stamp: stamp}
	return nil
}

func (s *Store) CreateBackupRule(ctx context.Context, rule BackupRule) (BackupRule, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(rule.ID) == "" {
		rule.ID = uuid.NewString()
	}
	normalizeBackupRule(&rule)
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = now
	}
	if rule.UpdatedAt.IsZero() {
		rule.UpdatedAt = rule.CreatedAt
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO backup_rules (
			`+backupRuleColumns+`
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		rule.ID,
		rule.LocalPath,
		boolToInt(rule.IncludeVideos),
		string(rule.ScheduleMode),
		rule.IntervalMinutes,
		string(rule.ConflictPolicy),
		strings.TrimSpace(rule.DestinationNodeID),
		boolToInt(rule.Paused),
		boolToInt(rule.KeepFolderStructure),
		string(rule.Status),
		formatTimePtr(rule.LastScanAt),
		aphotos.Redact(rule.LastError),
		formatTime(rule.CreatedAt),
		formatTime(rule.UpdatedAt),
	)
	if err != nil {
		return BackupRule{}, fmt.Errorf("insert backup rule: %w", err)
	}
	return rule, nil
}

func (s *Store) UpdateBackupRule(ctx context.Context, rule BackupRule) (BackupRule, error) {
	if rule.UpdatedAt.IsZero() {
		rule.UpdatedAt = time.Now().UTC()
	}
	normalizeBackupRule(&rule)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BackupRule{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var previousDestination, previousPath string
	var previousKeep int
	if err := tx.QueryRowContext(ctx, `SELECT destination_node_id, local_path, keep_folder_structure FROM backup_rules WHERE id = ?`, rule.ID).Scan(&previousDestination, &previousPath, &previousKeep); err != nil {
		return BackupRule{}, err
	}
	if previousDestination != strings.TrimSpace(rule.DestinationNodeID) || previousPath != rule.LocalPath || (previousKeep != 0) != rule.KeepFolderStructure {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tracked_files WHERE backup_rule_id = ?`, rule.ID); err != nil {
			return BackupRule{}, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM destination_bindings WHERE id = ?`, "backup:"+rule.ID); err != nil {
			return BackupRule{}, err
		}
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE backup_rules SET
			local_path = ?,
			include_videos = ?,
			schedule_mode = ?,
			interval_minutes = ?,
			conflict_policy = ?,
			destination_node_id = ?,
			paused = ?,
			keep_folder_structure = ?,
			status = ?,
			last_scan_at = ?,
			last_error = ?,
			updated_at = ?
		WHERE id = ?
	`,
		rule.LocalPath,
		boolToInt(rule.IncludeVideos),
		string(rule.ScheduleMode),
		rule.IntervalMinutes,
		string(rule.ConflictPolicy),
		strings.TrimSpace(rule.DestinationNodeID),
		boolToInt(rule.Paused),
		boolToInt(rule.KeepFolderStructure),
		string(rule.Status),
		formatTimePtr(rule.LastScanAt),
		aphotos.Redact(rule.LastError),
		formatTime(rule.UpdatedAt),
		rule.ID,
	)
	if err != nil {
		return BackupRule{}, fmt.Errorf("update backup rule: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return BackupRule{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return BackupRule{}, err
	}
	return rule, nil
}

func (s *Store) SetBackupRuleStatus(ctx context.Context, id string, status BackupStatus, lastErr string, lastScanAt *time.Time) error {
	now := formatTime(time.Now().UTC())
	if lastScanAt != nil {
		_, err := s.db.ExecContext(ctx, `
			UPDATE backup_rules SET status = ?, last_error = ?, last_scan_at = ?, updated_at = ? WHERE id = ?
		`, string(status), aphotos.Redact(lastErr), formatTimePtr(lastScanAt), now, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE backup_rules SET status = ?, last_error = ?, updated_at = ? WHERE id = ?
	`, string(status), aphotos.Redact(lastErr), now, id)
	return err
}

func (s *Store) GetBackupRule(ctx context.Context, id string) (BackupRule, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+backupRuleColumns+`
		FROM backup_rules WHERE id = ?
	`, id)
	rule, err := scanBackupRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return BackupRule{}, ErrNotFound
	}
	return rule, err
}

func (s *Store) ListBackupRules(ctx context.Context) ([]BackupRule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+backupRuleColumns+`
		FROM backup_rules ORDER BY created_at ASC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list backup rules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []BackupRule
	for rows.Next() {
		r, sErr := scanBackupRule(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteBackupRule(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM backup_rules WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete backup rule: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpsertTrackedFile(ctx context.Context, tf TrackedFile) error {
	if tf.LastSyncedAt.IsZero() {
		tf.LastSyncedAt = time.Now().UTC()
	}
	_, err := s.execPrepared(ctx, &s.prepUpsertTrackedFile, upsertTrackedFileSQL,
		tf.BackupRuleID,
		tf.RelPath,
		tf.AbsPath,
		tf.Size,
		tf.MtimeNs,
		strings.ToLower(strings.TrimSpace(tf.MD5)),
		strings.TrimSpace(tf.RemoteNodeID),
		string(tf.Status),
		formatTime(tf.LastSyncedAt),
	)
	if err != nil {
		return fmt.Errorf("upsert tracked file: %w", err)
	}
	return nil
}

func (s *Store) UpsertTrackedFiles(ctx context.Context, files []TrackedFile) error {
	if len(files) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin upsert tracked files tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	const cols = 9
	const chunkSize = 100
	rowPlaceholder := "(" + strings.TrimSuffix(strings.Repeat("?,", cols), ",") + ")"
	now := time.Now().UTC()
	chunkStmts := map[int]*sql.Stmt{}
	defer func() {
		for _, stmt := range chunkStmts {
			_ = stmt.Close()
		}
	}()
	for start := 0; start < len(files); start += chunkSize {
		end := start + chunkSize
		if end > len(files) {
			end = len(files)
		}
		chunk := files[start:end]
		var qb strings.Builder
		qb.WriteString(`INSERT INTO tracked_files (` + trackedFileColumns + `) VALUES `)
		args := make([]any, 0, len(chunk)*cols)
		for i := range chunk {
			tf := chunk[i]
			if tf.LastSyncedAt.IsZero() {
				tf.LastSyncedAt = now
			}
			if i > 0 {
				qb.WriteString(",")
			}
			qb.WriteString(rowPlaceholder)
			args = append(args,
				tf.BackupRuleID,
				tf.RelPath,
				tf.AbsPath,
				tf.Size,
				tf.MtimeNs,
				strings.ToLower(strings.TrimSpace(tf.MD5)),
				strings.TrimSpace(tf.RemoteNodeID),
				string(tf.Status),
				formatTime(tf.LastSyncedAt),
			)
		}
		qb.WriteString(`
		ON CONFLICT(backup_rule_id, rel_path) DO UPDATE SET
			abs_path = excluded.abs_path,
			size = excluded.size,
			mtime_ns = excluded.mtime_ns,
			md5 = excluded.md5,
			remote_node_id = excluded.remote_node_id,
			status = excluded.status,
			last_synced_at = excluded.last_synced_at`)
		stmt, ok := chunkStmts[len(chunk)]
		if !ok {
			var err error
			stmt, err = tx.PrepareContext(ctx, qb.String())
			if err != nil {
				return fmt.Errorf("prepare upsert tracked files: %w", err)
			}
			chunkStmts[len(chunk)] = stmt
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return fmt.Errorf("upsert tracked files: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit upsert tracked files tx: %w", err)
	}
	return nil
}

func upsertTrackedFile(ctx context.Context, db sqlExecutor, tf TrackedFile) error {
	if tf.LastSyncedAt.IsZero() {
		tf.LastSyncedAt = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO tracked_files (
			`+trackedFileColumns+`
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(backup_rule_id, rel_path) DO UPDATE SET
			abs_path = excluded.abs_path,
			size = excluded.size,
			mtime_ns = excluded.mtime_ns,
			md5 = excluded.md5,
			remote_node_id = excluded.remote_node_id,
			status = excluded.status,
			last_synced_at = excluded.last_synced_at
	`,
		tf.BackupRuleID,
		tf.RelPath,
		tf.AbsPath,
		tf.Size,
		tf.MtimeNs,
		strings.ToLower(strings.TrimSpace(tf.MD5)),
		strings.TrimSpace(tf.RemoteNodeID),
		string(tf.Status),
		formatTime(tf.LastSyncedAt),
	)
	if err != nil {
		return fmt.Errorf("upsert tracked file: %w", err)
	}
	return nil
}

func (s *Store) GetTrackedFile(ctx context.Context, ruleID, relPath string) (TrackedFile, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+trackedFileColumns+`
		FROM tracked_files WHERE backup_rule_id = ? AND rel_path = ?
	`, ruleID, relPath)
	tf, err := scanTrackedFile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TrackedFile{}, ErrNotFound
	}
	if err != nil {
		return TrackedFile{}, fmt.Errorf("get tracked file: %w", err)
	}
	return tf, nil
}

func (s *Store) ListTrackedFiles(ctx context.Context, ruleID string) ([]TrackedFile, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tracked_files WHERE backup_rule_id = ?`, ruleID).Scan(&count); err != nil {
		return nil, fmt.Errorf("count tracked files: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+trackedFileColumns+`
		FROM tracked_files WHERE backup_rule_id = ? ORDER BY rel_path ASC
	`, ruleID)
	if err != nil {
		return nil, fmt.Errorf("list tracked files: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]TrackedFile, 0, count)
	for rows.Next() {
		tf, sErr := scanTrackedFile(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, tf)
	}
	return out, rows.Err()
}
