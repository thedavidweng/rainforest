package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/engine"
	"github.com/thedavidweng/rainforest/internal/store"
)

func BenchmarkTransfer500Items(b *testing.B) {
	ctx := context.Background()
	srcDir := b.TempDir()
	paths := make([]string, 0, 500)
	for i := range 500 {
		p := filepath.Join(srcDir, fmt.Sprintf("photo-%03d.jpg", i))
		writeRawFile(b, p, []byte(fmt.Sprintf("tiny-image-payload-%d", i)))
		paths = append(paths, p)
	}

	b.ResetTimer()
	for range b.N {
		drive := newFakeDrive()
		client := newTestClient(b, aphotos.RegionUS, drive.transport(b))
		eng, st := newTestEngine(b, client)

		tr, err := eng.StartUpload(ctx, engine.UploadJobRequest{
			Paths:          paths,
			ConflictPolicy: aphotos.ConflictSkip,
		})
		if err != nil {
			b.Fatalf("StartUpload: %v", err)
		}

		deadline := time.Now().Add(60 * time.Second)
		for {
			got, gErr := eng.GetTransfer(ctx, tr.ID)
			if gErr == nil && store.IsTerminalStage(got.Stage) {
				if got.Stage != store.StageCompleted {
					b.Fatalf("stage = %s, want completed (err=%s)", got.Stage, got.ErrorMessage)
				}
				if got.ItemsDone != 500 {
					b.Fatalf("ItemsDone = %d, want 500", got.ItemsDone)
				}
				break
			}
			if time.Now().After(deadline) {
				b.Fatalf("timed out waiting for 500-item transfer")
			}
			time.Sleep(10 * time.Millisecond)
		}
		_ = st.Close()
		_ = eng.Close()
	}
}

func BenchmarkCancelTransfer500Items(b *testing.B) {
	ctx := context.Background()
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		drive := newFakeDrive()
		client := newTestClient(b, aphotos.RegionUS, drive.transport(b))
		eng, st := newTestEngine(b, client)
		now := time.Now().UTC()
		items := make([]store.TransferItem, 0, 500)
		for i := range 500 {
			items = append(items, store.TransferItem{
				ID:         fmt.Sprintf("cancel-item-%d-%d", b.N, i),
				TransferID: "cancel-tr",
				Name:       fmt.Sprintf("f%d.jpg", i),
				Size:       100,
				Status:     store.ItemStatusQueued,
				UpdatedAt:  now,
			})
		}
		if _, err := st.CreateTransfer(ctx, store.Transfer{
			ID: "cancel-tr", Kind: store.TransferKindUpload, Stage: store.StageRunning,
			BytesTotal: 50000, ItemsTotal: 500, CreatedAt: now, UpdatedAt: now,
		}, items); err != nil {
			b.Fatalf("CreateTransfer: %v", err)
		}
		b.StartTimer()
		if err := eng.CancelTransfer(ctx, "cancel-tr"); err != nil {
			b.Fatalf("CancelTransfer: %v", err)
		}
		b.StopTimer()
		_ = st.Close()
		_ = eng.Close()
	}
}

func BenchmarkPlanUploadWithPreviews(b *testing.B) {
	ctx := context.Background()
	srcDir := b.TempDir()
	paths := make([]string, 0, 32)
	for i := range 32 {
		p := filepath.Join(srcDir, fmt.Sprintf("photo-%02d.png", i))
		writePNGFile(b, p, 640, 480)
		paths = append(paths, p)
	}

	b.ResetTimer()
	for range b.N {
		drive := newFakeDrive()
		client := newTestClient(b, aphotos.RegionUS, drive.transport(b))
		eng, st := newTestEngine(b, client)
		plan, err := eng.PlanUpload(ctx, paths, engine.PlanOptions{IncludePreviews: true})
		if err != nil {
			b.Fatalf("PlanUpload: %v", err)
		}
		if len(plan.Items) != 32 {
			b.Fatalf("plan items = %d, want 32", len(plan.Items))
		}
		_ = st.Close()
		_ = eng.Close()
	}
}

func BenchmarkRecompute500ItemsBaseline(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		b.Fatalf("store.Open: %v", err)
	}
	b.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC()
	items := make([]store.TransferItem, 0, 500)
	for i := range 500 {
		items = append(items, store.TransferItem{
			ID:         fmt.Sprintf("item-%d", i),
			TransferID: "bench-tr",
			Name:       fmt.Sprintf("f%d.jpg", i),
			Size:       100,
			Status:     store.ItemStatusConfirmed,
			BytesDone:  100,
			UpdatedAt:  now,
		})
	}
	if _, err := st.CreateTransfer(ctx, store.Transfer{
		ID: "bench-tr", Kind: store.TransferKindUpload, Stage: store.StageRunning,
		BytesTotal: 50000, ItemsTotal: 500, CreatedAt: now, UpdatedAt: now,
	}, items); err != nil {
		b.Fatalf("CreateTransfer: %v", err)
	}

	b.ResetTimer()
	for range b.N {
		if _, err := st.ListTransferItems(ctx, "bench-tr"); err != nil {
			b.Fatalf("ListTransferItems: %v", err)
		}
	}
}
