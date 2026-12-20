package store

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
)

const transferColumns = `id, kind, stage, source_summary, dest_node_id, dest_local_dir,
	conflict_policy, bytes_done, bytes_total, items_done, items_skipped,
	items_failed, items_unconfirmed, items_total, error_code,
	error_message, created_at, updated_at, finished_at`

const transferItemColumns = `id, transfer_id, local_path, name, media_type, size,
	md5, remote_node_id, status, bytes_done, error_message, updated_at, remote_dir`

const backupRuleColumns = `id, local_path, include_videos, schedule_mode, interval_minutes,
	conflict_policy, destination_node_id, paused, keep_folder_structure, status,
	last_scan_at, last_error, created_at, updated_at`

const trackedFileColumns = `backup_rule_id, rel_path, abs_path, size, mtime_ns,
	md5, remote_node_id, status, last_synced_at`

var ErrNotFound = errors.New("record not found")

type ScheduleMode string

const (
	ScheduleImmediate ScheduleMode = "immediate"
	ScheduleInterval  ScheduleMode = "interval"
)

type BackupStatus string

const (
	BackupStatusActive            BackupStatus = "active"
	BackupStatusPaused            BackupStatus = "paused"
	BackupStatusScanning          BackupStatus = "scanning"
	BackupStatusSourceUnavailable BackupStatus = "source_unavailable"
	BackupStatusError             BackupStatus = "error"
)

type TransferKind string

const (
	TransferKindUpload   TransferKind = "upload"
	TransferKindBackup   TransferKind = "backup"
	TransferKindDownload TransferKind = "download"
)

type TransferStage string

const (
	StageQueued      TransferStage = "queued"
	StageRunning     TransferStage = "running"
	StagePaused      TransferStage = "paused"
	StageCompleted   TransferStage = "completed"
	StagePartial     TransferStage = "partial"
	StageFailed      TransferStage = "failed"
	StageCancelled   TransferStage = "cancelled"
	StageUnconfirmed TransferStage = "unconfirmed"
)

func IsTerminalStage(stage TransferStage) bool {
	switch stage {
	case StageCompleted, StagePartial, StageFailed, StageCancelled, StageUnconfirmed:
		return true
	default:
		return false
	}
}

type ItemStatus string

const (
	ItemStatusAlbumPending ItemStatus = "album_pending"
	ItemStatusQueued       ItemStatus = "queued"
	ItemStatusRunning      ItemStatus = "running"
	ItemStatusConfirmed    ItemStatus = "confirmed"
	ItemStatusUnconfirmed  ItemStatus = "unconfirmed"
	ItemStatusSkipped      ItemStatus = "skipped"
	ItemStatusFailed       ItemStatus = "failed"
	ItemStatusCancelled    ItemStatus = "cancelled"
)

type MediaType string

const (
	MediaTypePhoto MediaType = "photo"
	MediaTypeVideo MediaType = "video"
)

type Settings struct {
	Region                 string                 `json:"region"`
	MaxMetadataConcurrency int                    `json:"maxMetadataConcurrency"`
	MaxUploadConcurrency   int                    `json:"maxUploadConcurrency"`
	DefaultConflictPolicy  aphotos.ConflictPolicy `json:"defaultConflictPolicy"`
	LaunchAtLogin          bool                   `json:"launchAtLogin"`
	CloseToTray            bool                   `json:"closeToTray"`
	NotificationsEnabled   bool                   `json:"notificationsEnabled"`
	BackupsStopped         bool                   `json:"backupsStopped"`
}

func DefaultSettings() Settings {
	return Settings{
		Region:                 "",
		MaxMetadataConcurrency: 4,
		MaxUploadConcurrency:   2,
		DefaultConflictPolicy:  aphotos.ConflictSkip,
		LaunchAtLogin:          false,
		CloseToTray:            true,
		NotificationsEnabled:   true,
		BackupsStopped:         false,
	}
}

type BackupRule struct {
	ID                  string                 `json:"id"`
	LocalPath           string                 `json:"localPath"`
	IncludeVideos       bool                   `json:"includeVideos"`
	ScheduleMode        ScheduleMode           `json:"scheduleMode"`
	IntervalMinutes     int                    `json:"intervalMinutes"`
	ConflictPolicy      aphotos.ConflictPolicy `json:"conflictPolicy"`
	DestinationNodeID   string                 `json:"destinationNodeId"`
	Paused              bool                   `json:"paused"`
	KeepFolderStructure bool                   `json:"keepFolderStructure"`
	Status              BackupStatus           `json:"status"`
	LastScanAt          *time.Time             `json:"lastScanAt,omitempty"`
	LastError           string                 `json:"lastError,omitempty"`
	CreatedAt           time.Time              `json:"createdAt"`
	UpdatedAt           time.Time              `json:"updatedAt"`
}

type TrackedFile struct {
	BackupRuleID string     `json:"backupRuleId"`
	RelPath      string     `json:"relPath"`
	AbsPath      string     `json:"absPath"`
	Size         int64      `json:"size"`
	MtimeNs      int64      `json:"mtimeNs"`
	MD5          string     `json:"md5"`
	RemoteNodeID string     `json:"remoteNodeId"`
	Status       ItemStatus `json:"status"`
	LastSyncedAt time.Time  `json:"lastSyncedAt"`
}

type Transfer struct {
	ID               string                 `json:"id"`
	Kind             TransferKind           `json:"kind"`
	Stage            TransferStage          `json:"stage"`
	SourceSummary    string                 `json:"sourceSummary"`
	DestNodeID       string                 `json:"destNodeId"`
	DestLocalDir     string                 `json:"destLocalDir"`
	ConflictPolicy   aphotos.ConflictPolicy `json:"conflictPolicy"`
	BytesDone        int64                  `json:"bytesDone"`
	BytesTotal       int64                  `json:"bytesTotal"`
	ItemsDone        int                    `json:"itemsDone"`
	ItemsSkipped     int                    `json:"itemsSkipped"`
	ItemsFailed      int                    `json:"itemsFailed"`
	ItemsUnconfirmed int                    `json:"itemsUnconfirmed"`
	ItemsTotal       int                    `json:"itemsTotal"`
	ErrorCode        string                 `json:"errorCode,omitempty"`
	ErrorMessage     string                 `json:"errorMessage,omitempty"`
	CreatedAt        time.Time              `json:"createdAt"`
	UpdatedAt        time.Time              `json:"updatedAt"`
	FinishedAt       *time.Time             `json:"finishedAt,omitempty"`
}

type TransferItem struct {
	ID           string     `json:"id"`
	TransferID   string     `json:"transferId"`
	LocalPath    string     `json:"localPath"`
	Name         string     `json:"name"`
	MediaType    MediaType  `json:"mediaType"`
	Size         int64      `json:"size"`
	MD5          string     `json:"md5"`
	RemoteNodeID string     `json:"remoteNodeId"`
	Status       ItemStatus `json:"status"`
	BytesDone    int64      `json:"bytesDone"`
	ErrorMessage string     `json:"errorMessage,omitempty"`
	UpdatedAt    time.Time  `json:"updatedAt"`
	RemoteDir    string     `json:"remoteDir,omitempty"`
}

type TransferItemsSummary struct {
	ItemsTotal       int   `json:"itemsTotal"`
	ItemsDone        int   `json:"itemsDone"`
	ItemsSkipped     int   `json:"itemsSkipped"`
	ItemsFailed      int   `json:"itemsFailed"`
	ItemsUnconfirmed int   `json:"itemsUnconfirmed"`
	BytesDone        int64 `json:"bytesDone"`
	BytesTotal       int64 `json:"bytesTotal"`
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBackupRule(r rowScanner) (BackupRule, error) {
	var rule BackupRule
	var incVideos, paused, keep int
	var sched, conflict, statusStr, lastScanStr, createdStr, updatedStr string
	err := r.Scan(
		&rule.ID,
		&rule.LocalPath,
		&incVideos,
		&sched,
		&rule.IntervalMinutes,
		&conflict,
		&rule.DestinationNodeID,
		&paused,
		&keep,
		&statusStr,
		&lastScanStr,
		&rule.LastError,
		&createdStr,
		&updatedStr,
	)
	if err != nil {
		return BackupRule{}, err
	}
	rule.IncludeVideos = incVideos != 0
	rule.ScheduleMode = ScheduleMode(sched)
	rule.ConflictPolicy = normalizeConflict(aphotos.ConflictPolicy(conflict))
	rule.Paused = paused != 0
	rule.KeepFolderStructure = keep != 0
	rule.Status = BackupStatus(statusStr)
	rule.LastScanAt = parseTimePtr(lastScanStr)
	rule.CreatedAt = parseTime(createdStr)
	rule.UpdatedAt = parseTime(updatedStr)
	return rule, nil
}

func scanTrackedFile(r rowScanner) (TrackedFile, error) {
	var tf TrackedFile
	var statusStr, syncedStr string
	err := r.Scan(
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
	if err != nil {
		return TrackedFile{}, err
	}
	tf.Status = ItemStatus(statusStr)
	tf.LastSyncedAt = parseTime(syncedStr)
	return tf, nil
}

func scanTransfer(r rowScanner) (Transfer, error) {
	var tr Transfer
	var kindStr, stageStr, conflictStr, createdStr, updatedStr, finishedStr string
	err := r.Scan(
		&tr.ID,
		&kindStr,
		&stageStr,
		&tr.SourceSummary,
		&tr.DestNodeID,
		&tr.DestLocalDir,
		&conflictStr,
		&tr.BytesDone,
		&tr.BytesTotal,
		&tr.ItemsDone,
		&tr.ItemsSkipped,
		&tr.ItemsFailed,
		&tr.ItemsUnconfirmed,
		&tr.ItemsTotal,
		&tr.ErrorCode,
		&tr.ErrorMessage,
		&createdStr,
		&updatedStr,
		&finishedStr,
	)
	if err != nil {
		return Transfer{}, err
	}
	tr.Kind = TransferKind(kindStr)
	tr.Stage = TransferStage(stageStr)
	tr.ConflictPolicy = normalizeConflict(aphotos.ConflictPolicy(conflictStr))
	tr.CreatedAt = parseTime(createdStr)
	tr.UpdatedAt = parseTime(updatedStr)
	tr.FinishedAt = parseTimePtr(finishedStr)
	return tr, nil
}

func scanTransferItem(r rowScanner) (TransferItem, error) {
	var it TransferItem
	var mediaStr, statusStr, updatedStr string
	err := r.Scan(
		&it.ID,
		&it.TransferID,
		&it.LocalPath,
		&it.Name,
		&mediaStr,
		&it.Size,
		&it.MD5,
		&it.RemoteNodeID,
		&statusStr,
		&it.BytesDone,
		&it.ErrorMessage,
		&updatedStr,
		&it.RemoteDir,
	)
	if err != nil {
		return TransferItem{}, err
	}
	it.MediaType = MediaType(mediaStr)
	it.Status = ItemStatus(statusStr)
	it.UpdatedAt = parseTime(updatedStr)
	return it, nil
}

func normalizeBackupRule(rule *BackupRule) {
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
}

func normalizeConflict(p aphotos.ConflictPolicy) aphotos.ConflictPolicy {
	switch p {
	case aphotos.ConflictFail, aphotos.ConflictSkip, aphotos.ConflictRename:
		return p
	default:
		return aphotos.ConflictSkip
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func formatTimePtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTimeFast(s string) (time.Time, bool) {
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' {
		return time.Time{}, false
	}
	if s[len(s)-1] != 'Z' {
		return time.Time{}, false
	}
	dig := func(i, n int) (int, bool) {
		v := 0
		for j := i; j < i+n; j++ {
			c := s[j]
			if c < '0' || c > '9' {
				return 0, false
			}
			v = v*10 + int(c-'0')
		}
		return v, true
	}
	year, ok := dig(0, 4)
	if !ok {
		return time.Time{}, false
	}
	mon, ok := dig(5, 2)
	if !ok || mon < 1 || mon > 12 {
		return time.Time{}, false
	}
	day, ok := dig(8, 2)
	if !ok {
		return time.Time{}, false
	}
	hour, ok := dig(11, 2)
	if !ok {
		return time.Time{}, false
	}
	minute, ok := dig(14, 2)
	if !ok {
		return time.Time{}, false
	}
	sec, ok := dig(17, 2)
	if !ok {
		return time.Time{}, false
	}
	nsec := 0
	if s[19] == '.' {
		i := 20
		frac := 0
		ndig := 0
		for i < len(s)-1 && s[i] >= '0' && s[i] <= '9' {
			if ndig < 9 {
				frac = frac*10 + int(s[i]-'0')
				ndig++
			}
			i++
		}
		if i != len(s)-1 || ndig == 0 {
			return time.Time{}, false
		}
		for ndig < 9 {
			frac *= 10
			ndig++
		}
		nsec = frac
	} else if s[19] != 'Z' || len(s) != 20 {
		return time.Time{}, false
	}
	return time.Date(year, time.Month(mon), day, hour, minute, sec, nsec, time.UTC), true
}

func parseTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	if t, ok := parseTimeFast(raw); ok {
		return t
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

func parseTimePtr(raw string) *time.Time {
	t := parseTime(raw)
	if t.IsZero() {
		return nil
	}
	return &t
}
