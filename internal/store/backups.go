package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
)

func (s *Store) GetSettings(ctx context.Context) (Settings, error) {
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
	return out, nil
}

func (s *Store) UpdateSettings(ctx context.Context, cfg Settings) error {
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
	return nil
}

func (s *Store) CreateBackupRule(ctx context.Context, rule BackupRule) (BackupRule, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(rule.ID) == "" {
		rule.ID = uuid.NewString()
	}
	rule.LocalPath = filepath.Clean(strings.TrimSpace(rule.LocalPath))
	if rule.ScheduleMode != ScheduleInterval {
		rule.ScheduleMode = ScheduleImmediate
	}
	if rule.IntervalMinutes <= 0 {
		rule.IntervalMinutes = 15
	}
	rule.ConflictPolicy = normalizeConflict(rule.ConflictPolicy)
	if rule.Status == "" {
		if rule.Paused {
			rule.Status = BackupStatusPaused
		} else {
			rule.Status = BackupStatusActive
		}
	}
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = now
	}
	if rule.UpdatedAt.IsZero() {
		rule.UpdatedAt = rule.CreatedAt
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO backup_rules (
			id, local_path, include_videos, schedule_mode, interval_minutes,
			conflict_policy, destination_node_id, paused, keep_folder_structure, status,
			last_scan_at, last_error, created_at, updated_at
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
	rule.LocalPath = filepath.Clean(strings.TrimSpace(rule.LocalPath))
	if rule.ScheduleMode != ScheduleInterval {
		rule.ScheduleMode = ScheduleImmediate
	}
	if rule.IntervalMinutes <= 0 {
		rule.IntervalMinutes = 15
	}
	rule.ConflictPolicy = normalizeConflict(rule.ConflictPolicy)
	if rule.Status == "" {
		if rule.Paused {
			rule.Status = BackupStatusPaused
		} else {
			rule.Status = BackupStatusActive
		}
	}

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
	return s.GetBackupRule(ctx, rule.ID)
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
		SELECT id, local_path, include_videos, schedule_mode, interval_minutes,
		       conflict_policy, destination_node_id, paused, keep_folder_structure, status,
		       last_scan_at, last_error, created_at, updated_at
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
		SELECT id, local_path, include_videos, schedule_mode, interval_minutes,
		       conflict_policy, destination_node_id, paused, keep_folder_structure, status,
		       last_scan_at, last_error, created_at, updated_at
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
	return upsertTrackedFile(ctx, s.db, tf)
}

func upsertTrackedFile(ctx context.Context, db sqlExecutor, tf TrackedFile) error {
	if tf.LastSyncedAt.IsZero() {
		tf.LastSyncedAt = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO tracked_files (
			backup_rule_id, rel_path, abs_path, size, mtime_ns,
			md5, remote_node_id, status, last_synced_at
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
	var tf TrackedFile
	var statusStr, syncedStr string
	err := s.db.QueryRowContext(ctx, `
		SELECT backup_rule_id, rel_path, abs_path, size, mtime_ns,
		       md5, remote_node_id, status, last_synced_at
		FROM tracked_files WHERE backup_rule_id = ? AND rel_path = ?
	`, ruleID, relPath).Scan(
		&tf.BackupRuleID,
		&tf.RelPath,
		&tf.AbsPath,
		&tf.Size,
		&tf.MtimeNs,
		&tf.MD5,
		&tf.RemoteNodeID,
		&statusStr,
		&syncedStr,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TrackedFile{}, ErrNotFound
	}
	if err != nil {
		return TrackedFile{}, fmt.Errorf("get tracked file: %w", err)
	}
	tf.Status = ItemStatus(statusStr)
	tf.LastSyncedAt = parseTime(syncedStr)
	return tf, nil
}

func (s *Store) ListTrackedFiles(ctx context.Context, ruleID string) ([]TrackedFile, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT backup_rule_id, rel_path, abs_path, size, mtime_ns,
		       md5, remote_node_id, status, last_synced_at
		FROM tracked_files WHERE backup_rule_id = ? ORDER BY rel_path ASC
	`, ruleID)
	if err != nil {
		return nil, fmt.Errorf("list tracked files: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []TrackedFile
	for rows.Next() {
		var tf TrackedFile
		var statusStr, syncedStr string
		if sErr := rows.Scan(
			&tf.BackupRuleID,
			&tf.RelPath,
			&tf.AbsPath,
			&tf.Size,
			&tf.MtimeNs,
			&tf.MD5,
			&tf.RemoteNodeID,
			&statusStr,
			&syncedStr,
		); sErr != nil {
			return nil, sErr
		}
		tf.Status = ItemStatus(statusStr)
		tf.LastSyncedAt = parseTime(syncedStr)
		out = append(out, tf)
	}
	return out, rows.Err()
}
