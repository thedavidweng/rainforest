package store_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/store"
	_ "modernc.org/sqlite"
)

func TestStoreSettingsCacheInvalidatesAcrossHandles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")

	a, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open a: %v", err)
	}
	defer func() { _ = a.Close() }()
	b, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open b: %v", err)
	}
	defer func() { _ = b.Close() }()

	cfg, err := a.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	cfg.Region = "us"
	if err := a.UpdateSettings(ctx, cfg); err != nil {
		t.Fatalf("UpdateSettings a: %v", err)
	}
	if _, err := a.GetSettings(ctx); err != nil {
		t.Fatalf("prime cache: %v", err)
	}

	other, err := b.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings b: %v", err)
	}
	other.Region = "eu"
	if err := b.UpdateSettings(ctx, other); err != nil {
		t.Fatalf("UpdateSettings b: %v", err)
	}

	seen, err := a.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings a after external write: %v", err)
	}
	if seen.Region != "eu" {
		t.Errorf("stale cache: region = %q, want %q", seen.Region, "eu")
	}

	seen.NotificationsEnabled = !seen.NotificationsEnabled
	if err := a.UpdateSettings(ctx, seen); err != nil {
		t.Fatalf("UpdateSettings a prefs: %v", err)
	}
	final, err := b.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings b final: %v", err)
	}
	if final.Region != "eu" {
		t.Errorf("region overwritten by stale write-back: %q, want eu", final.Region)
	}
}

func TestStoreSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	def, err := st.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings default: %v", err)
	}
	if def.MaxMetadataConcurrency != 4 || def.MaxUploadConcurrency != 2 {
		t.Errorf("default concurrencies = (%d, %d), want (4, 2)", def.MaxMetadataConcurrency, def.MaxUploadConcurrency)
	}
	if def.DefaultConflictPolicy != aphotos.ConflictSkip {
		t.Errorf("default conflict policy = %q, want %q", def.DefaultConflictPolicy, aphotos.ConflictSkip)
	}
	if !def.CloseToTray || !def.NotificationsEnabled || def.BackupsStopped {
		t.Errorf("unexpected default flags: %+v", def)
	}

	updated := store.Settings{
		Region:                 "ca",
		MaxMetadataConcurrency: 3,
		MaxUploadConcurrency:   1,
		DefaultConflictPolicy:  aphotos.ConflictRename,
		LaunchAtLogin:          true,
		CloseToTray:            false,
		NotificationsEnabled:   false,
		BackupsStopped:         true,
	}
	if err := st.UpdateSettings(ctx, updated); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	got, err := st.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings after update: %v", err)
	}
	if got != updated {
		t.Errorf("got settings %+v, want %+v", got, updated)
	}
}

func TestStoreBackupRulesAndTrackedFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	rule, err := st.CreateBackupRule(ctx, store.BackupRule{
		ID:                "rule-1",
		LocalPath:         "/Users/test/Pictures",
		IncludeVideos:     true,
		ScheduleMode:      store.ScheduleInterval,
		IntervalMinutes:   30,
		ConflictPolicy:    aphotos.ConflictSkip,
		DestinationNodeID: "root-id",
		Paused:            false,
		Status:            store.BackupStatusActive,
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	if err != nil {
		t.Fatalf("CreateBackupRule: %v", err)
	}
	if rule.ID != "rule-1" || !rule.IncludeVideos || rule.IntervalMinutes != 30 {
		t.Fatalf("unexpected created rule: %+v", rule)
	}

	tf := store.TrackedFile{
		BackupRuleID: "rule-1",
		RelPath:      "2026/IMG_0001.JPG",
		AbsPath:      "/Users/test/Pictures/2026/IMG_0001.JPG",
		Size:         123456,
		MtimeNs:      1700000000123456789,
		MD5:          "d41d8cd98f00b204e9800998ecf8427e",
		RemoteNodeID: "node-abc",
		Status:       store.ItemStatusConfirmed,
		LastSyncedAt: now,
	}
	if err := st.UpsertTrackedFile(ctx, tf); err != nil {
		t.Fatalf("UpsertTrackedFile: %v", err)
	}

	gotTF, err := st.GetTrackedFile(ctx, "rule-1", "2026/IMG_0001.JPG")
	if err != nil {
		t.Fatalf("GetTrackedFile: %v", err)
	}
	if gotTF.RemoteNodeID != "node-abc" || gotTF.Size != 123456 || gotTF.MtimeNs != 1700000000123456789 {
		t.Errorf("unexpected tracked file: %+v", gotTF)
	}

	files, err := st.ListTrackedFiles(ctx, "rule-1")
	if err != nil {
		t.Fatalf("ListTrackedFiles: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("len(files) = %d, want 1", len(files))
	}

	scanTime := now.Add(5 * time.Minute)
	if err := st.SetBackupRuleStatus(ctx, "rule-1", store.BackupStatusSourceUnavailable, "mount missing", &scanTime); err != nil {
		t.Fatalf("SetBackupRuleStatus: %v", err)
	}
	updatedRule, err := st.GetBackupRule(ctx, "rule-1")
	if err != nil {
		t.Fatalf("GetBackupRule: %v", err)
	}
	if updatedRule.Status != store.BackupStatusSourceUnavailable || updatedRule.LastError != "mount missing" {
		t.Errorf("unexpected rule status/error: %+v", updatedRule)
	}
	if updatedRule.LastScanAt == nil || !updatedRule.LastScanAt.Equal(scanTime) {
		t.Errorf("LastScanAt = %v, want %v", updatedRule.LastScanAt, scanTime)
	}

	if err := st.DeleteBackupRule(ctx, "rule-1"); err != nil {
		t.Fatalf("DeleteBackupRule: %v", err)
	}
	remaining, err := st.ListTrackedFiles(ctx, "rule-1")
	if err != nil {
		t.Fatalf("ListTrackedFiles after delete: %v", err)
	}
	if len(remaining) != 0 {
		t.Errorf("expected tracked files cascade deleted, got %d", len(remaining))
	}
}

func TestStoreTransfersAndItemsLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	tr := store.Transfer{
		ID:             "tr-1",
		Kind:           store.TransferKindUpload,
		Stage:          store.StageRunning,
		SourceSummary:  "2 files",
		DestNodeID:     "root-1",
		ConflictPolicy: aphotos.ConflictSkip,
		BytesTotal:     3000,
		ItemsTotal:     2,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	items := []store.TransferItem{
		{
			ID:         "item-1",
			TransferID: "tr-1",
			LocalPath:  "/tmp/a.jpg",
			Name:       "a.jpg",
			MediaType:  store.MediaTypePhoto,
			Size:       1000,
			MD5:        "11111111111111111111111111111111",
			Status:     store.ItemStatusRunning,
			UpdatedAt:  now,
		},
		{
			ID:         "item-2",
			TransferID: "tr-1",
			LocalPath:  "/tmp/b.mp4",
			Name:       "b.mp4",
			MediaType:  store.MediaTypeVideo,
			Size:       2000,
			MD5:        "22222222222222222222222222222222",
			Status:     store.ItemStatusQueued,
			UpdatedAt:  now,
		},
	}

	if _, err := st.CreateTransfer(ctx, tr, items); err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}

	reconcileList, err := st.ListTransfersNeedingReconciliation(ctx)
	if err != nil {
		t.Fatalf("ListTransfersNeedingReconciliation: %v", err)
	}
	if len(reconcileList) != 1 || reconcileList[0].ID != "tr-1" {
		t.Fatalf("unexpected reconcileList: %+v", reconcileList)
	}

	// Update item-1 to confirmed and item-2 to unconfirmed
	items[0].Status = store.ItemStatusConfirmed
	items[0].RemoteNodeID = "remote-node-1"
	items[0].BytesDone = 1000
	if err := st.UpdateTransferItem(ctx, items[0]); err != nil {
		t.Fatalf("UpdateTransferItem 0: %v", err)
	}

	items[1].Status = store.ItemStatusUnconfirmed
	items[1].ErrorMessage = "connection reset after body write"
	if err := st.UpdateTransferItem(ctx, items[1]); err != nil {
		t.Fatalf("UpdateTransferItem 1: %v", err)
	}

	tr.Stage = store.StageUnconfirmed
	tr.BytesDone = 1000
	tr.ItemsDone = 1
	tr.ItemsUnconfirmed = 1
	if err := st.UpdateTransfer(ctx, tr); err != nil {
		t.Fatalf("UpdateTransfer: %v", err)
	}

	confirmed, err := st.ListConfirmedItems(ctx, 10)
	if err != nil {
		t.Fatalf("ListConfirmedItems: %v", err)
	}
	if len(confirmed) != 1 || confirmed[0].RemoteNodeID != "remote-node-1" {
		t.Fatalf("unexpected confirmed items: %+v", confirmed)
	}
}

func TestStoreKeepFolderStructureAndRemoteDirRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	rule, err := st.CreateBackupRule(ctx, store.BackupRule{ID: "r1", LocalPath: "/src", KeepFolderStructure: true})
	if err != nil || !rule.KeepFolderStructure {
		t.Fatalf("CreateBackupRule: %+v, %v", rule, err)
	}
	if err := st.UpsertTrackedFile(ctx, store.TrackedFile{BackupRuleID: "r1", RelPath: "a.jpg", AbsPath: "/src/a.jpg", Status: store.ItemStatusConfirmed, LastSyncedAt: time.Now().UTC()}); err != nil {
		t.Fatalf("track: %v", err)
	}
	rule.KeepFolderStructure = false
	updated, err := st.UpdateBackupRule(ctx, rule)
	if err != nil || updated.KeepFolderStructure {
		t.Fatalf("UpdateBackupRule: %+v, %v", updated, err)
	}
	files, _ := st.ListTrackedFiles(ctx, "r1")
	if len(files) != 0 {
		t.Errorf("changing KeepFolderStructure must reset tracked files, got %d", len(files))
	}

	now := time.Now().UTC()
	if _, err := st.CreateTransfer(ctx, store.Transfer{ID: "t1", Kind: store.TransferKindUpload, Stage: store.StageQueued}, []store.TransferItem{
		{ID: "i1", Name: "a.jpg", RemoteDir: "Trips/sub", Status: store.ItemStatusQueued, UpdatedAt: now},
	}); err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}
	it, err := st.GetTransferItem(ctx, "i1")
	if err != nil || it.RemoteDir != "Trips/sub" {
		t.Fatalf("GetTransferItem: %+v, %v", it, err)
	}
	it.Status = store.ItemStatusConfirmed
	if err := st.UpdateTransferItem(ctx, it); err != nil {
		t.Fatal(err)
	}
	if again, _ := st.GetTransferItem(ctx, "i1"); again.RemoteDir != "Trips/sub" {
		t.Errorf("RemoteDir lost on update: %+v", again)
	}
}

func TestStoreOpensDatabaseCreatedBeforeFolderColumns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE backup_rules (id TEXT PRIMARY KEY, local_path TEXT NOT NULL, include_videos INTEGER NOT NULL DEFAULT 1, schedule_mode TEXT NOT NULL DEFAULT 'immediate', interval_minutes INTEGER NOT NULL DEFAULT 15, conflict_policy TEXT NOT NULL DEFAULT 'skip', destination_node_id TEXT NOT NULL DEFAULT '', paused INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'active', last_scan_at TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`INSERT INTO backup_rules (id, local_path, created_at, updated_at) VALUES ('r', '/x', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`CREATE TABLE transfers (id TEXT PRIMARY KEY, kind TEXT NOT NULL, stage TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE transfer_items (id TEXT PRIMARY KEY, transfer_id TEXT NOT NULL, name TEXT NOT NULL, status TEXT NOT NULL, updated_at TEXT NOT NULL)`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_ = raw.Close()

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	r, err := st.GetBackupRule(ctx, "r")
	if err != nil || r.KeepFolderStructure {
		t.Errorf("GetBackupRule: %+v, %v", r, err)
	}
}

func TestSummarizeTransferItems(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC()
	items := []store.TransferItem{
		{ID: "s1", Name: "a", Size: 100, Status: store.ItemStatusConfirmed, BytesDone: 100, UpdatedAt: now},
		{ID: "s2", Name: "b", Size: 200, Status: store.ItemStatusSkipped, UpdatedAt: now},
		{ID: "s3", Name: "c", Size: 300, Status: store.ItemStatusFailed, BytesDone: 150, UpdatedAt: now},
		{ID: "s4", Name: "d", Size: 400, Status: store.ItemStatusUnconfirmed, BytesDone: 400, UpdatedAt: now},
		{ID: "s5", Name: "e", Size: 500, Status: store.ItemStatusQueued, UpdatedAt: now},
	}
	if _, err := st.CreateTransfer(ctx, store.Transfer{ID: "sum-tr", Kind: store.TransferKindUpload, Stage: store.StageRunning}, items); err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}

	sum, err := st.SummarizeTransferItems(ctx, "sum-tr")
	if err != nil {
		t.Fatalf("SummarizeTransferItems: %v", err)
	}
	want := store.TransferItemsSummary{ItemsTotal: 5, ItemsDone: 1, ItemsSkipped: 1, ItemsFailed: 1, ItemsUnconfirmed: 1, BytesDone: 650, BytesTotal: 1500}
	if sum != want {
		t.Errorf("summary = %+v, want %+v", sum, want)
	}

	empty, err := st.SummarizeTransferItems(ctx, "no-such-transfer")
	if err != nil {
		t.Fatalf("SummarizeTransferItems empty: %v", err)
	}
	if empty != (store.TransferItemsSummary{}) {
		t.Errorf("empty summary = %+v, want zero", empty)
	}
}

func TestBulkUpdateTransferItemStatus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC()
	items := []store.TransferItem{
		{ID: "b1", Name: "a", Status: store.ItemStatusRunning, BytesDone: 50, UpdatedAt: now},
		{ID: "b2", Name: "b", Status: store.ItemStatusUnconfirmed, BytesDone: 80, UpdatedAt: now},
		{ID: "b3", Name: "c", Status: store.ItemStatusConfirmed, BytesDone: 100, UpdatedAt: now},
	}
	if _, err := st.CreateTransfer(ctx, store.Transfer{ID: "bulk-tr", Kind: store.TransferKindUpload, Stage: store.StageRunning}, items); err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}

	n, err := st.BulkUpdateTransferItemStatus(ctx, "bulk-tr",
		[]store.ItemStatus{store.ItemStatusRunning, store.ItemStatusUnconfirmed},
		store.ItemStatusQueued, "interrupted", false)
	if err != nil {
		t.Fatalf("BulkUpdateTransferItemStatus: %v", err)
	}
	if n != 2 {
		t.Errorf("affected = %d, want 2", n)
	}

	it1, _ := st.GetTransferItem(ctx, "b1")
	if it1.Status != store.ItemStatusQueued || it1.BytesDone != 50 || it1.ErrorMessage != "interrupted" {
		t.Errorf("b1 = %+v, want queued/50 bytes preserved/interrupted", it1)
	}
	it3, _ := st.GetTransferItem(ctx, "b3")
	if it3.Status != store.ItemStatusConfirmed || it3.BytesDone != 100 {
		t.Errorf("b3 = %+v, confirmed item must be untouched", it3)
	}

	n, err = st.BulkUpdateTransferItemStatus(ctx, "bulk-tr",
		[]store.ItemStatus{store.ItemStatusQueued}, store.ItemStatusFailed, "boom", true)
	if err != nil || n != 2 {
		t.Fatalf("second bulk update: n=%d err=%v, want 2", n, err)
	}
	it2, _ := st.GetTransferItem(ctx, "b2")
	if it2.BytesDone != 0 {
		t.Errorf("b2 bytes = %d, want 0 when resetBytes=true", it2.BytesDone)
	}

	n, err = st.BulkUpdateTransferItemStatus(ctx, "bulk-tr", nil, store.ItemStatusQueued, "", false)
	if err != nil || n != 0 {
		t.Errorf("empty fromStatuses: n=%d err=%v, want 0 nil", n, err)
	}
}

func TestReconciliationNoDuplicates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	now := time.Now().UTC()
	items := []store.TransferItem{
		{ID: "d1", Name: "a", Status: store.ItemStatusRunning, UpdatedAt: now},
		{ID: "d2", Name: "b", Status: store.ItemStatusUnconfirmed, UpdatedAt: now},
		{ID: "d3", Name: "c", Status: store.ItemStatusUnconfirmed, UpdatedAt: now},
	}
	if _, err := st.CreateTransfer(ctx, store.Transfer{ID: "dup-tr", Kind: store.TransferKindBackup, Stage: store.StageCompleted}, items); err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}

	list, err := st.ListTransfersNeedingReconciliation(ctx)
	if err != nil {
		t.Fatalf("ListTransfersNeedingReconciliation: %v", err)
	}
	if len(list) != 1 || list[0].ID != "dup-tr" {
		t.Fatalf("reconciliation list = %+v, want exactly one row for dup-tr", list)
	}
}

func benchCreateTransfer(b *testing.B, itemCount int) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(b.TempDir(), "state.db"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		items := make([]store.TransferItem, itemCount)
		for j := range items {
			items[j] = store.TransferItem{Name: "file", Size: 1000}
		}
		b.StartTimer()
		if _, err := st.CreateTransfer(ctx, store.Transfer{Kind: store.TransferKindUpload, Stage: store.StageQueued}, items); err != nil {
			b.Fatalf("CreateTransfer: %v", err)
		}
	}
}

func BenchmarkCreateTransfer100Items(b *testing.B)  { benchCreateTransfer(b, 100) }
func BenchmarkCreateTransfer1000Items(b *testing.B) { benchCreateTransfer(b, 1000) }

func BenchmarkSummarizeTransferItems(b *testing.B) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(b.TempDir(), "state.db"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	items := make([]store.TransferItem, 1000)
	for j := range items {
		items[j] = store.TransferItem{Name: "file", Size: 1000, Status: store.ItemStatusConfirmed}
	}
	if _, err := st.CreateTransfer(ctx, store.Transfer{ID: "bench-tr", Kind: store.TransferKindUpload, Stage: store.StageRunning}, items); err != nil {
		b.Fatalf("CreateTransfer: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.SummarizeTransferItems(ctx, "bench-tr"); err != nil {
			b.Fatalf("SummarizeTransferItems: %v", err)
		}
	}
}

func BenchmarkListTransfersNeedingReconciliation(b *testing.B) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(b.TempDir(), "state.db"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	for k := 0; k < 50; k++ {
		items := make([]store.TransferItem, 100)
		for j := range items {
			st := store.ItemStatusConfirmed
			if j == 0 && k == 0 {
				st = store.ItemStatusRunning
			}
			items[j] = store.TransferItem{Name: "file", Size: 1000, Status: st}
		}
		stage := store.StageCompleted
		if k == 0 {
			stage = store.StageRunning
		}
		if _, err := st.CreateTransfer(ctx, store.Transfer{Kind: store.TransferKindUpload, Stage: stage}, items); err != nil {
			b.Fatalf("CreateTransfer: %v", err)
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.ListTransfersNeedingReconciliation(ctx); err != nil {
			b.Fatalf("ListTransfersNeedingReconciliation: %v", err)
		}
	}
}
