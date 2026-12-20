package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/rainforest/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestLaunchTransferDeduplicatesActiveRun(t *testing.T) {
	eng := New(Config{})
	t.Cleanup(func() { _ = eng.Close() })

	var starts atomic.Int32
	release := make(chan struct{})
	run := func(ctx context.Context, ctrl *activeTransferControl) {
		starts.Add(1)
		<-release
	}

	eng.launchTransfer("tr-1", run)
	eng.launchTransfer("tr-1", run)
	eng.launchTransfer("tr-1", run)

	deadline := time.Now().Add(time.Second)
	for starts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	eng.Close()

	if got := starts.Load(); got != 1 {
		t.Fatalf("transfer started %d times, want exactly 1 (duplicate launch bug)", got)
	}
}

func TestConcurrentCompletionsKeepAccurateCounts(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	eng := New(Config{Store: st})
	t.Cleanup(func() { _ = eng.Close() })

	const n = 64
	now := time.Now().UTC()
	trID := uuid.NewString()
	items := make([]store.TransferItem, 0, n)
	for i := range n {
		items = append(items, store.TransferItem{
			ID:         fmt.Sprintf("item-%d", i),
			TransferID: trID,
			LocalPath:  fmt.Sprintf("/tmp/f%d.jpg", i),
			Name:       fmt.Sprintf("f%d.jpg", i),
			Size:       100,
			Status:     store.ItemStatusQueued,
			UpdatedAt:  now,
		})
	}
	tr, err := st.CreateTransfer(ctx, store.Transfer{
		ID: trID, Kind: store.TransferKindUpload, Stage: store.StageRunning,
		BytesTotal: int64(n * 100), ItemsTotal: n,
		CreatedAt: now, UpdatedAt: now,
	}, items)
	if err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}
	eng.seedLive(tr, items)

	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			done := items[idx]
			done.Status = store.ItemStatusConfirmed
			done.BytesDone = done.Size
			done.RemoteNodeID = "node-" + done.ID
			done.UpdatedAt = time.Now().UTC()
			_ = st.UpdateTransferItem(context.Background(), done)
			eng.completeTransferItem(st, trID, store.ItemStatusQueued, 0, done)
		}(i)
	}
	wg.Wait()

	finalTr, err := eng.recomputeAndSeed(ctx, st, trID, "")
	if err != nil {
		t.Fatalf("recomputeAndSeed: %v", err)
	}
	if finalTr.Stage != store.StageCompleted {
		t.Fatalf("stage = %s, want completed", finalTr.Stage)
	}
	if finalTr.ItemsDone != n || finalTr.BytesDone != int64(n*100) {
		t.Fatalf("counts done=%d bytes=%d, want %d/%d", finalTr.ItemsDone, finalTr.BytesDone, n, n*100)
	}
	if eng.lookupLive(trID) != nil {
		t.Fatalf("live entry for terminal transfer %s was not pruned", trID)
	}
}

func TestMixedOutcomeCountsMatchFullRecompute(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	eng := New(Config{Store: st})
	t.Cleanup(func() { _ = eng.Close() })

	now := time.Now().UTC()
	trID := uuid.NewString()
	statuses := []store.ItemStatus{
		store.ItemStatusConfirmed, store.ItemStatusFailed, store.ItemStatusSkipped,
		store.ItemStatusConfirmed, store.ItemStatusCancelled,
	}
	total := len(statuses) + 1
	items := make([]store.TransferItem, 0, total)
	for i := range total {
		items = append(items, store.TransferItem{
			ID:         fmt.Sprintf("item-%d", i),
			TransferID: trID,
			Name:       fmt.Sprintf("f%d.jpg", i),
			Size:       50,
			Status:     store.ItemStatusQueued,
			UpdatedAt:  now,
		})
	}
	tr, err := st.CreateTransfer(ctx, store.Transfer{
		ID: trID, Kind: store.TransferKindUpload, Stage: store.StageRunning,
		BytesTotal: int64(total * 50), ItemsTotal: total,
		CreatedAt: now, UpdatedAt: now,
	}, items)
	if err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}
	eng.seedLive(tr, items)

	for i, final := range statuses {
		done := items[i]
		done.Status = final
		if final == store.ItemStatusConfirmed || final == store.ItemStatusSkipped {
			done.BytesDone = done.Size
		}
		if final == store.ItemStatusFailed {
			done.ErrorMessage = "boom"
		}
		_ = st.UpdateTransferItem(ctx, done)
		eng.completeTransferItem(st, trID, store.ItemStatusQueued, 0, done)
	}

	lv := eng.lookupLive(trID)
	if lv != nil {
		lv.mu.Lock()
		got := lv.counts
		lv.mu.Unlock()
		fresh, ferr := st.ListTransferItems(ctx, trID)
		if ferr != nil {
			t.Fatalf("ListTransferItems: %v", ferr)
		}
		for i := range statuses {
			fresh[i].Status = statuses[i]
			if statuses[i] == store.ItemStatusConfirmed || statuses[i] == store.ItemStatusSkipped {
				fresh[i].BytesDone = fresh[i].Size
			}
			if statuses[i] == store.ItemStatusFailed {
				fresh[i].ErrorMessage = "boom"
			}
		}
		want := countsFromItems(fresh)
		if got != want {
			t.Fatalf("incremental counts %+v diverged from full recompute %+v", got, want)
		}
	}

	last := items[len(items)-1]
	last.Status = store.ItemStatusConfirmed
	last.BytesDone = last.Size
	_ = st.UpdateTransferItem(ctx, last)
	eng.completeTransferItem(st, trID, store.ItemStatusQueued, 0, last)

	finalTr, err := eng.recomputeAndSeed(ctx, st, trID, "")
	if err != nil {
		t.Fatalf("recomputeAndSeed: %v", err)
	}
	if finalTr.Stage != store.StagePartial {
		t.Fatalf("stage = %s, want partial", finalTr.Stage)
	}
	if eng.lookupLive(trID) != nil {
		t.Fatalf("live entry for terminal transfer %s was not pruned", trID)
	}
}

func BenchmarkComputeFileMD5(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "big.bin")
	data := make([]byte, 8<<20)
	for i := range data {
		data[i] = byte(i * 31)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		b.Fatalf("WriteFile: %v", err)
	}
	b.ResetTimer()
	for range b.N {
		if _, err := computeFileMD5(path); err != nil {
			b.Fatalf("computeFileMD5: %v", err)
		}
	}
}
