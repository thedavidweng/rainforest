package store

import (
	"errors"
	"strings"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
)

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

func parseTime(raw string) time.Time {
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
