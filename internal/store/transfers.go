package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
)

func (s *Store) CreateTransfer(ctx context.Context, tr Transfer, items []TransferItem) (Transfer, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(tr.ID) == "" {
		tr.ID = uuid.NewString()
	}
	if tr.CreatedAt.IsZero() {
		tr.CreatedAt = now
	}
	if tr.UpdatedAt.IsZero() {
		tr.UpdatedAt = tr.CreatedAt
	}
	tr.ConflictPolicy = normalizeConflict(tr.ConflictPolicy)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Transfer{}, fmt.Errorf("begin transfer tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO transfers (
			id, kind, stage, source_summary, dest_node_id, dest_local_dir,
			conflict_policy, bytes_done, bytes_total, items_done, items_skipped,
			items_failed, items_unconfirmed, items_total, error_code,
			error_message, created_at, updated_at, finished_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		tr.ID,
		string(tr.Kind),
		string(tr.Stage),
		tr.SourceSummary,
		tr.DestNodeID,
		tr.DestLocalDir,
		string(tr.ConflictPolicy),
		tr.BytesDone,
		tr.BytesTotal,
		tr.ItemsDone,
		tr.ItemsSkipped,
		tr.ItemsFailed,
		tr.ItemsUnconfirmed,
		tr.ItemsTotal,
		tr.ErrorCode,
		aphotos.Redact(tr.ErrorMessage),
		formatTime(tr.CreatedAt),
		formatTime(tr.UpdatedAt),
		formatTimePtr(tr.FinishedAt),
	)
	if err != nil {
		return Transfer{}, fmt.Errorf("insert transfer: %w", err)
	}

	const itemCols = 13
	const chunkSize = 75

	rowPlaceholder := "(" + strings.TrimSuffix(strings.Repeat("?,", itemCols), ",") + ")"
	args := make([]any, 0, chunkSize*itemCols)
	chunkStmts := map[int]*sql.Stmt{}
	defer func() {
		for _, stmt := range chunkStmts {
			_ = stmt.Close()
		}
	}()
	insertChunk := func(rows []TransferItem) error {
		if len(rows) == 0 {
			return nil
		}
		var qb strings.Builder
		qb.WriteString(`INSERT INTO transfer_items (` + transferItemColumns + `) VALUES `)
		args = args[:0]
		for i := range rows {
			it := rows[i]
			if strings.TrimSpace(it.ID) == "" {
				it.ID = uuid.NewString()
			}
			it.TransferID = tr.ID
			if it.UpdatedAt.IsZero() {
				it.UpdatedAt = now
			}
			if it.MediaType == "" {
				it.MediaType = MediaTypePhoto
			}
			if it.Status == "" {
				it.Status = ItemStatusQueued
			}
			if i > 0 {
				qb.WriteString(",")
			}
			qb.WriteString(rowPlaceholder)
			args = append(args,
				it.ID,
				it.TransferID,
				it.LocalPath,
				it.Name,
				string(it.MediaType),
				it.Size,
				strings.ToLower(strings.TrimSpace(it.MD5)),
				strings.TrimSpace(it.RemoteNodeID),
				string(it.Status),
				it.BytesDone,
				aphotos.Redact(it.ErrorMessage),
				formatTime(it.UpdatedAt),
				it.RemoteDir,
			)
		}
		stmt, ok := chunkStmts[len(rows)]
		if !ok {
			var err error
			stmt, err = tx.PrepareContext(ctx, qb.String())
			if err != nil {
				return fmt.Errorf("prepare transfer items insert: %w", err)
			}
			chunkStmts[len(rows)] = stmt
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return fmt.Errorf("insert transfer items: %w", err)
		}
		return nil
	}
	for start := 0; start < len(items); start += chunkSize {
		end := start + chunkSize
		if end > len(items) {
			end = len(items)
		}
		if err := insertChunk(items[start:end]); err != nil {
			return Transfer{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return Transfer{}, fmt.Errorf("commit transfer tx: %w", err)
	}
	return tr, nil
}

func (s *Store) UpdateTransfer(ctx context.Context, tr Transfer) error {
	if tr.UpdatedAt.IsZero() {
		tr.UpdatedAt = time.Now().UTC()
	}
	res, err := s.execPrepared(ctx, &s.prepUpdateTransfer, updateTransferSQL,
		string(tr.Stage),
		tr.SourceSummary,
		tr.DestNodeID,
		tr.DestLocalDir,
		string(normalizeConflict(tr.ConflictPolicy)),
		tr.BytesDone,
		tr.BytesTotal,
		tr.ItemsDone,
		tr.ItemsSkipped,
		tr.ItemsFailed,
		tr.ItemsUnconfirmed,
		tr.ItemsTotal,
		tr.ErrorCode,
		aphotos.Redact(tr.ErrorMessage),
		formatTime(tr.UpdatedAt),
		formatTimePtr(tr.FinishedAt),
		tr.ID,
	)
	if err != nil {
		return fmt.Errorf("update transfer: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetTransfer(ctx context.Context, id string) (Transfer, error) {
	row := s.queryRowPrepared(ctx, &s.prepGetTransfer, getTransferSQL, id)
	tr, err := scanTransfer(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Transfer{}, ErrNotFound
	}
	return tr, err
}

func (s *Store) ListTransfers(ctx context.Context, limit int) ([]Transfer, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+transferColumns+`
		FROM transfers ORDER BY created_at DESC, id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("list transfers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]Transfer, 0, limit)
	for rows.Next() {
		tr, sErr := scanTransfer(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (s *Store) ListTransfersNeedingReconciliation(ctx context.Context) ([]Transfer, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.kind, t.stage, t.source_summary, t.dest_node_id, t.dest_local_dir,
		       t.conflict_policy, t.bytes_done, t.bytes_total, t.items_done, t.items_skipped,
		       t.items_failed, t.items_unconfirmed, t.items_total, t.error_code,
		       t.error_message, t.created_at, t.updated_at, t.finished_at
		FROM transfers t
		WHERE t.stage IN ('running', 'queued', 'unconfirmed')
		   OR EXISTS (
		       SELECT 1 FROM transfer_items i
		       WHERE i.transfer_id = t.id AND i.status IN ('running', 'unconfirmed')
		   )
		ORDER BY t.created_at ASC, t.id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list transfers needing reconciliation: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Transfer
	for rows.Next() {
		tr, sErr := scanTransfer(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (s *Store) GetTransferItem(ctx context.Context, itemID string) (TransferItem, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+transferItemColumns+`
		FROM transfer_items WHERE id = ?
	`, itemID)
	it, err := scanTransferItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return TransferItem{}, ErrNotFound
	}
	return it, err
}

func (s *Store) ListTransferItems(ctx context.Context, transferID string) ([]TransferItem, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transfer_items WHERE transfer_id = ?`, transferID).Scan(&count); err != nil {
		return nil, fmt.Errorf("count transfer items: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+transferItemColumns+`
		FROM transfer_items WHERE transfer_id = ? ORDER BY id ASC
	`, transferID)
	if err != nil {
		return nil, fmt.Errorf("list transfer items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]TransferItem, 0, count)
	for rows.Next() {
		it, sErr := scanTransferItem(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) SummarizeTransferItems(ctx context.Context, transferID string) (TransferItemsSummary, error) {
	var sum TransferItemsSummary
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN status = 'confirmed' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN status = 'skipped' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN status = 'unconfirmed' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(bytes_done), 0),
		       COALESCE(SUM(size), 0)
		FROM transfer_items WHERE transfer_id = ?
	`, transferID).Scan(
		&sum.ItemsTotal,
		&sum.ItemsDone,
		&sum.ItemsSkipped,
		&sum.ItemsFailed,
		&sum.ItemsUnconfirmed,
		&sum.BytesDone,
		&sum.BytesTotal,
	)
	if err != nil {
		return TransferItemsSummary{}, fmt.Errorf("summarize transfer items: %w", err)
	}
	return sum, nil
}

func (s *Store) BulkUpdateTransferItemStatus(ctx context.Context, transferID string, fromStatuses []ItemStatus, toStatus ItemStatus, errMsg string, resetBytes bool) (int64, error) {
	if len(fromStatuses) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(fromStatuses))
	args := make([]any, 0, len(fromStatuses)+5)
	args = append(args, string(toStatus), aphotos.Redact(errMsg), boolToInt(resetBytes), formatTime(time.Now().UTC()), transferID)
	for i, st := range fromStatuses {
		placeholders[i] = "?"
		args = append(args, string(st))
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE transfer_items SET
			status = ?,
			error_message = ?,
			bytes_done = CASE WHEN ? != 0 THEN 0 ELSE bytes_done END,
			updated_at = ?
		WHERE transfer_id = ? AND status IN (`+strings.Join(placeholders, ", ")+`)
	`, args...)
	if err != nil {
		return 0, fmt.Errorf("bulk update transfer item status: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) UpdateTransferItem(ctx context.Context, item TransferItem) error {
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = time.Now().UTC()
	}
	res, err := s.execPrepared(ctx, &s.prepUpdateTransferItem, updateTransferItemSQL,
		item.LocalPath,
		item.Name,
		string(item.MediaType),
		item.Size,
		strings.ToLower(strings.TrimSpace(item.MD5)),
		strings.TrimSpace(item.RemoteNodeID),
		string(item.Status),
		item.BytesDone,
		aphotos.Redact(item.ErrorMessage),
		formatTime(item.UpdatedAt),
		item.RemoteDir,
		item.ID,
	)
	if err != nil {
		return fmt.Errorf("update transfer item: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func updateTransferItem(ctx context.Context, db sqlExecutor, item TransferItem) error {
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = time.Now().UTC()
	}
	res, err := db.ExecContext(ctx, updateTransferItemSQL,
		item.LocalPath,
		item.Name,
		string(item.MediaType),
		item.Size,
		strings.ToLower(strings.TrimSpace(item.MD5)),
		strings.TrimSpace(item.RemoteNodeID),
		string(item.Status),
		item.BytesDone,
		aphotos.Redact(item.ErrorMessage),
		formatTime(item.UpdatedAt),
		item.RemoteDir,
		item.ID,
	)
	if err != nil {
		return fmt.Errorf("update transfer item: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListConfirmedItems(ctx context.Context, limit int) ([]TransferItem, error) {
	if limit <= 0 {
		limit = 100
	}
	itemCols := strings.Split(transferItemColumns, ",")
	prefixed := make([]string, len(itemCols))
	for i, c := range itemCols {
		prefixed[i] = "i." + strings.TrimSpace(c)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+strings.Join(prefixed, ", ")+`, MAX(i.updated_at)
		FROM transfer_items i
		JOIN transfers t ON t.id = i.transfer_id
		WHERE i.status = 'confirmed' AND i.remote_node_id != '' AND t.kind IN ('upload', 'backup')
		GROUP BY i.remote_node_id
		ORDER BY MAX(i.updated_at) DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("list confirmed items: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]TransferItem, 0, limit)
	for rows.Next() {
		var it TransferItem
		var mediaStr, statusStr, updatedStr, maxUpdated string
		if sErr := rows.Scan(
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
			&maxUpdated,
		); sErr != nil {
			return nil, sErr
		}
		it.MediaType = MediaType(mediaStr)
		it.Status = ItemStatus(statusStr)
		it.UpdatedAt = parseTime(updatedStr)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) ClearFinishedTransfers(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM transfers WHERE stage IN ('completed', 'partial', 'failed', 'cancelled')
	`)
	return err
}
