package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/store"
)

type BackupRuleInput struct {
	LocalPath           string                 `json:"localPath"`
	IncludeVideos       bool                   `json:"includeVideos"`
	ScheduleMode        store.ScheduleMode     `json:"scheduleMode"`
	IntervalMinutes     int                    `json:"intervalMinutes"`
	ConflictPolicy      aphotos.ConflictPolicy `json:"conflictPolicy"`
	DestinationNodeID   string                 `json:"destinationNodeId"`
	Paused              bool                   `json:"paused"`
	KeepFolderStructure *bool                  `json:"keepFolderStructure,omitempty"`
}

func (e *Engine) ListBackupRules(ctx context.Context) ([]store.BackupRule, error) {
	st := e.Store()
	if st == nil {
		return nil, nil
	}
	return st.ListBackupRules(ctx)
}

func (e *Engine) AddBackupRule(ctx context.Context, input BackupRuleInput) (store.BackupRule, error) {
	st := e.Store()
	if st == nil {
		return store.BackupRule{}, errors.New("state store is not initialized")
	}
	cleaned := strings.TrimSpace(input.LocalPath)
	if cleaned == "" {
		return store.BackupRule{}, &aphotos.ConfigError{
			Field:   "local_path",
			Message: "backup folder path is required",
		}
	}
	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return store.BackupRule{}, fmt.Errorf("resolve backup path %q: %w", cleaned, err)
	}

	destinationID := strings.TrimSpace(input.DestinationNodeID)
	status := store.BackupStatusActive
	if input.Paused {
		status = store.BackupStatusPaused
	}

	now := time.Now().UTC()
	rule, err := st.CreateBackupRule(ctx, store.BackupRule{
		ID:                  uuid.NewString(),
		LocalPath:           absPath,
		IncludeVideos:       input.IncludeVideos,
		ScheduleMode:        input.ScheduleMode,
		IntervalMinutes:     input.IntervalMinutes,
		ConflictPolicy:      input.ConflictPolicy,
		DestinationNodeID:   destinationID,
		Paused:              input.Paused,
		KeepFolderStructure: input.KeepFolderStructure == nil || *input.KeepFolderStructure,
		Status:              status,
		CreatedAt:           now,
		UpdatedAt:           now,
	})
	if err != nil {
		return store.BackupRule{}, err
	}
	e.emitBackupStatus(rule)

	if !rule.Paused && !e.isBackupsStopped() {
		e.scheduleScanAsync(rule.ID)
	}
	return rule, nil
}

func (e *Engine) UpdateBackupRule(ctx context.Context, ruleID string, input BackupRuleInput) (store.BackupRule, error) {
	st := e.Store()
	if st == nil {
		return store.BackupRule{}, errors.New("state store is not initialized")
	}
	e.scanMu.Lock()
	if _, busy := e.scanning[ruleID]; busy {
		e.scanMu.Unlock()
		return store.BackupRule{}, errors.New("backup is scanning; stop it before editing")
	}
	e.scanning[ruleID] = ""
	e.scanMu.Unlock()
	reserved := true
	defer func() {
		if reserved {
			e.scanMu.Lock()
			delete(e.scanning, ruleID)
			e.scanMu.Unlock()
		}
	}()
	existing, err := st.GetBackupRule(ctx, ruleID)
	if err != nil {
		return store.BackupRule{}, err
	}

	absPath := existing.LocalPath
	if cleaned := strings.TrimSpace(input.LocalPath); cleaned != "" {
		resolved, rErr := filepath.Abs(cleaned)
		if rErr != nil {
			return store.BackupRule{}, fmt.Errorf("resolve backup path %q: %w", cleaned, rErr)
		}
		absPath = resolved
	}

	destinationID := strings.TrimSpace(input.DestinationNodeID)
	status := store.BackupStatusActive
	if input.Paused {
		status = store.BackupStatusPaused
	}

	existing.LocalPath = absPath
	existing.IncludeVideos = input.IncludeVideos
	existing.ScheduleMode = input.ScheduleMode
	existing.IntervalMinutes = input.IntervalMinutes
	existing.ConflictPolicy = input.ConflictPolicy
	existing.DestinationNodeID = destinationID
	existing.Paused = input.Paused
	if input.KeepFolderStructure != nil {
		existing.KeepFolderStructure = *input.KeepFolderStructure
	}
	existing.Status = status
	existing.UpdatedAt = time.Now().UTC()

	updated, err := st.UpdateBackupRule(ctx, existing)
	if err != nil {
		return store.BackupRule{}, err
	}
	e.emitBackupStatus(updated)

	e.scanMu.Lock()
	delete(e.scanning, ruleID)
	e.scanMu.Unlock()
	reserved = false
	if !updated.Paused && !e.isBackupsStopped() {
		e.scheduleScanAsync(updated.ID)
	}
	return updated, nil
}

func (e *Engine) scheduleScanAsync(ruleID string) {
	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		_, _ = e.ScanNow(context.Background(), ruleID)
	}()
}

func (e *Engine) PauseBackupRule(ctx context.Context, ruleID string) (store.BackupRule, error) {
	st := e.Store()
	if st == nil {
		return store.BackupRule{}, store.ErrNotFound
	}
	rule, err := st.GetBackupRule(ctx, ruleID)
	if err != nil {
		return store.BackupRule{}, err
	}
	rule.Paused = true
	rule.Status = store.BackupStatusPaused
	rule.UpdatedAt = time.Now().UTC()
	updated, err := st.UpdateBackupRule(ctx, rule)
	if err != nil {
		return store.BackupRule{}, err
	}
	e.cancelActiveBackupRuleTransfer(ctx, ruleID)
	e.emitBackupStatus(updated)
	return updated, nil
}

func (e *Engine) ResumeBackupRule(ctx context.Context, ruleID string) (store.BackupRule, error) {
	st := e.Store()
	if st == nil {
		return store.BackupRule{}, store.ErrNotFound
	}
	rule, err := st.GetBackupRule(ctx, ruleID)
	if err != nil {
		return store.BackupRule{}, err
	}
	rule.Paused = false
	rule.Status = store.BackupStatusActive
	rule.LastError = ""
	rule.UpdatedAt = time.Now().UTC()
	updated, err := st.UpdateBackupRule(ctx, rule)
	if err != nil {
		return store.BackupRule{}, err
	}
	e.emitBackupStatus(updated)

	if !e.isBackupsStopped() {
		e.scheduleScanAsync(updated.ID)
	}
	return updated, nil
}

func (e *Engine) RemoveBackupRule(ctx context.Context, ruleID string) error {
	st := e.Store()
	if st == nil {
		return store.ErrNotFound
	}
	e.cancelActiveBackupRuleTransfer(ctx, ruleID)
	return st.DeleteBackupRule(ctx, ruleID)
}

func (e *Engine) SetBackupsStopped(ctx context.Context, stopped bool) error {
	st := e.Store()
	if st == nil {
		return nil
	}
	cfg, err := st.GetSettings(ctx)
	if err != nil {
		return err
	}
	cfg.BackupsStopped = stopped
	if err := st.UpdateSettings(ctx, cfg); err != nil {
		return err
	}
	e.backupsStopped.Store(stopped)
	if stopped {
		e.cancelAllActiveBackupTransfers(ctx)
	}
	return nil
}

func (e *Engine) cancelActiveBackupRuleTransfer(ctx context.Context, ruleID string) {
	e.scanMu.Lock()
	trID := e.scanning[ruleID]
	e.scanMu.Unlock()
	if trID != "" {
		_ = e.CancelTransfer(ctx, trID)
	}
}

func (e *Engine) cancelAllActiveBackupTransfers(ctx context.Context) {
	e.scanMu.Lock()
	ids := make([]string, 0, len(e.scanning))
	for _, trID := range e.scanning {
		if trID != "" {
			ids = append(ids, trID)
		}
	}
	e.scanMu.Unlock()
	for _, trID := range ids {
		_ = e.CancelTransfer(ctx, trID)
	}
}

func (e *Engine) isBackupsStopped() bool {
	return e.backupsStopped.Load()
}

func (e *Engine) runScheduledBackupScans(ctx context.Context) {
	if e.isBackupsStopped() || e.Client() == nil {
		return
	}
	st := e.Store()
	if st == nil {
		return
	}
	rules, err := st.ListBackupRules(ctx)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for i := range rules {
		r := &rules[i]
		if r.Paused {
			continue
		}
		interval := time.Duration(max(1, r.IntervalMinutes)) * time.Minute
		if r.ScheduleMode == store.ScheduleImmediate {
			interval = 5 * time.Minute
		}
		if r.LastScanAt == nil || now.Sub(*r.LastScanAt) >= interval {
			_, _ = e.ScanNow(ctx, r.ID)
		}
	}
}
