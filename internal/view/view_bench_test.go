package view

import (
	"strconv"
	"testing"

	"github.com/thedavidweng/rainforest/internal/gui"
)

var benchInt int

func benchItems(n int) []gui.TransferItemDTO {
	items := make([]gui.TransferItemDTO, n)
	for i := range items {
		items[i] = gui.TransferItemDTO{ID: strconv.Itoa(i), Size: int64(i + 1)}
	}
	return items
}

func BenchmarkRestoreParseNodeIDs(b *testing.B) {
	input := "node-1, node-2;node-3\nnode-4 node-5\tnode-6"
	a := &App{}
	a.restore.ids = input
	a.restoreNodeIDs()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchInt = len(a.restoreNodeIDs())
	}
}

func BenchmarkRestoreSelectionSummary(b *testing.B) {
	items := benchItems(64)
	a := &App{}
	a.restore.selected = map[string]*bool{}
	for i := range items {
		v := i%2 == 0
		a.restore.selected[items[i].ID] = &v
	}
	a.restoreSelectionSummary(items)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		count, size := a.restoreSelectionSummary(items)
		benchInt = count + int(size)
	}
}

func BenchmarkRecentActivity(b *testing.B) {
	active := make([]gui.TransferDTO, 8)
	history := make([]gui.TransferDTO, 8)
	for i := range active {
		active[i].ID = "a" + strconv.Itoa(i)
		history[i].ID = "h" + strconv.Itoa(i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		recent, count := recentActivityItems(active, history)
		benchInt = count + len(recent[0].ID)
	}
}

func BenchmarkUpsertTransfer(b *testing.B) {
	base := make([]gui.TransferDTO, 0, 1024)
	a := &App{}
	transfer := gui.TransferDTO{ID: "new", Kind: "upload", Stage: "running"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.active = base[:0]
		a.upsertTransfer(transfer)
	}
}
