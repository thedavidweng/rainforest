package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func openBenchStore(b *testing.B) *Store {
	b.Helper()
	st, err := Open(context.Background(), ":memory:")
	if err != nil {
		b.Fatalf("open store: %v", err)
	}
	b.Cleanup(func() { _ = st.Close() })
	return st
}

func benchItems(n int) []TransferItem {
	items := make([]TransferItem, n)
	for i := range items {
		items[i] = TransferItem{
			LocalPath: fmt.Sprintf("/photos/img-%04d.jpg", i),
			Name:      fmt.Sprintf("img-%04d.jpg", i),
			MediaType: MediaTypePhoto,
			Size:      1024 * 1024,
			MD5:       fmt.Sprintf("%032x", i),
		}
	}
	return items
}

func seedTransfer(b *testing.B, st *Store, nItems int) Transfer {
	b.Helper()
	tr, err := st.CreateTransfer(context.Background(), Transfer{
		Kind:  TransferKindUpload,
		Stage: StageRunning,
	}, benchItems(nItems))
	if err != nil {
		b.Fatalf("seed transfer: %v", err)
	}
	return tr
}

func BenchmarkCreateTransfer1000Items(b *testing.B) {
	ctx := context.Background()
	items := benchItems(1000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		st := openBenchStore(b)
		b.StartTimer()
		if _, err := st.CreateTransfer(ctx, Transfer{Kind: TransferKindUpload, Stage: StageQueued}, items); err != nil {
			b.Fatalf("create transfer: %v", err)
		}
	}
}

func BenchmarkGetSettings(b *testing.B) {
	ctx := context.Background()
	st := openBenchStore(b)
	if err := st.UpdateSettings(ctx, DefaultSettings()); err != nil {
		b.Fatalf("update settings: %v", err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.GetSettings(ctx); err != nil {
			b.Fatalf("get settings: %v", err)
		}
	}
}

func BenchmarkUpdateTransferItem(b *testing.B) {
	ctx := context.Background()
	st := openBenchStore(b)
	tr := seedTransfer(b, st, 1)
	items, err := st.ListTransferItems(ctx, tr.ID)
	if err != nil {
		b.Fatalf("list items: %v", err)
	}
	item := items[0]
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		item.BytesDone = int64(i)
		if err := st.UpdateTransferItem(ctx, item); err != nil {
			b.Fatalf("update item: %v", err)
		}
	}
}

func BenchmarkUpsertTrackedFiles(b *testing.B) {
	ctx := context.Background()
	st := openBenchStore(b)
	rule, err := st.CreateBackupRule(ctx, BackupRule{LocalPath: "/photos"})
	if err != nil {
		b.Fatalf("create rule: %v", err)
	}
	files := make([]TrackedFile, 200)
	for i := range files {
		files[i] = TrackedFile{
			BackupRuleID: rule.ID,
			RelPath:      fmt.Sprintf("img-%04d.jpg", i),
			AbsPath:      fmt.Sprintf("/photos/img-%04d.jpg", i),
			Size:         2048,
			MtimeNs:      time.Now().UnixNano(),
			Status:       ItemStatusConfirmed,
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := st.UpsertTrackedFiles(ctx, files); err != nil {
			b.Fatalf("upsert tracked files: %v", err)
		}
	}
}

func BenchmarkListTransferItems(b *testing.B) {
	ctx := context.Background()
	st := openBenchStore(b)
	tr := seedTransfer(b, st, 1000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.ListTransferItems(ctx, tr.ID); err != nil {
			b.Fatalf("list items: %v", err)
		}
	}
}

func BenchmarkSummarizeTransferItems(b *testing.B) {
	ctx := context.Background()
	st := openBenchStore(b)
	tr := seedTransfer(b, st, 1000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.SummarizeTransferItems(ctx, tr.ID); err != nil {
			b.Fatalf("summarize: %v", err)
		}
	}
}
