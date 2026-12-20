package gui

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/credstore"
	"github.com/thedavidweng/rainforest/internal/store"
)

func benchmarkServices(b *testing.B) (svc *Services, closeSvc func()) {
	b.Helper()
	dir := b.TempDir()
	vault := credstore.NewFileStore(filepath.Join(dir, "credentials.json"))
	if err := vault.Save(credstore.Credentials{
		Region: aphotos.RegionUS,
		Cookies: map[string]string{
			"session-id": "140-bench-111",
			"ubid-main":  "130-bench-222",
			"at-main":    "Atza|Benchmark",
		},
	}); err != nil {
		b.Fatalf("Save credentials: %v", err)
	}
	svc, closeSvc, err := Open(Options{DBPath: filepath.Join(dir, "state.db"), VaultPath: vault.Path(), PollInterval: time.Hour})
	if err != nil {
		b.Fatalf("Open services: %v", err)
	}
	return svc, closeSvc
}

func BenchmarkSettingsGet(b *testing.B) {
	svc, closeSvc := benchmarkServices(b)
	defer closeSvc()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := svc.Settings.Get(ctx); err != nil {
			b.Fatalf("Settings.Get: %v", err)
		}
	}
}

func BenchmarkToTransferDTO(b *testing.B) {
	tr := store.Transfer{
		ID:               "transfer-bench",
		Kind:             store.TransferKindUpload,
		Stage:            store.StageRunning,
		SourceSummary:    "bench source",
		ConflictPolicy:   aphotos.ConflictRename,
		BytesDone:        128,
		BytesTotal:       512,
		ItemsDone:        1,
		ItemsSkipped:     2,
		ItemsFailed:      3,
		ItemsUnconfirmed: 4,
		ItemsTotal:       10,
		CreatedAt:        time.Unix(1700000000, 0),
		UpdatedAt:        time.Unix(1700000100, 0),
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = toTransferDTO(tr)
	}
}
