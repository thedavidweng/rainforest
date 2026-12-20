package view

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/rainforest/internal/gui"
	"github.com/thedavidweng/rainforest/locales"
)

type restoreChoice struct {
	label string
	id    string
	album bool
}

type restoreState struct {
	mode              int
	selected          map[string]*bool
	list              ui.ListState
	container         string
	folderID          string
	ids               string
	dest              string
	conflict          string
	starting          bool
	itemsSrc          *gui.RecoverySourcesDTO
	itemsCache        []gui.TransferItemDTO
	choiceSrc         *gui.RecoverySourcesDTO
	choiceLang        locales.Messages
	choiceCache       []restoreChoice
	choiceLabels      []string
	idsInput          string
	idsCache          []string
	selectionRevision int
	summaryRevision   int
	summaryItems      []gui.TransferItemDTO
	summaryValid      bool
	summaryCount      int
	summarySize       int64
}

func (a *App) restoreItems() []gui.TransferItemDTO {
	rec := a.recovery
	if rec == nil {
		return nil
	}
	rs := &a.restore
	if rs.itemsSrc == rec {
		return rs.itemsCache
	}
	var out []gui.TransferItemDTO
	for i := range rec.ConfirmedItems {
		if rec.ConfirmedItems[i].RemoteNodeID != "" {
			out = append(out, rec.ConfirmedItems[i])
		}
	}
	rs.itemsSrc, rs.itemsCache = rec, out
	return out
}

func (a *App) restoreFlag(id string) *bool {
	rs := &a.restore
	if rs.selected == nil {
		rs.selected = map[string]*bool{}
	}
	if rs.selected[id] == nil {
		rs.selected[id] = new(bool)
	}
	return rs.selected[id]
}

func sameTransferItems(left, right []gui.TransferItemDTO) bool {
	if len(left) != len(right) {
		return false
	}
	return len(left) == 0 || &left[0] == &right[0]
}

func (a *App) restoreSelectionSummary(items []gui.TransferItemDTO) (count int, size int64) {
	rs := &a.restore
	if rs.summaryValid && rs.summaryRevision == rs.selectionRevision && sameTransferItems(rs.summaryItems, items) {
		return rs.summaryCount, rs.summarySize
	}
	for i := range items {
		if f := rs.selected[items[i].ID]; f != nil && *f {
			count++
			size += items[i].Size
		}
	}
	rs.summaryRevision = rs.selectionRevision
	rs.summaryItems = items
	rs.summaryValid = true
	rs.summaryCount = count
	rs.summarySize = size
	return count, size
}

//nolint:unparam // Click-time item construction keeps the same byte total the frame summary renders.
func (a *App) restoreSelection(items []gui.TransferItemDTO) (picked []gui.TransferItemDTO, size int64) {
	for i := range items {
		if f := a.restore.selected[items[i].ID]; f != nil && *f {
			picked = append(picked, items[i])
			size += items[i].Size
		}
	}
	return picked, size
}

func (a *App) restoreChoices(m locales.Messages) []restoreChoice {
	rec := a.recovery
	rs := &a.restore
	if rec == nil {
		rs.choiceSrc, rs.choiceCache, rs.choiceLabels = nil, nil, nil
		return nil
	}
	if rs.choiceSrc == rec && rs.choiceLang == m {
		return rs.choiceCache
	}
	seen := map[string]int{}
	var out []restoreChoice
	add := func(label, id string, album bool) {
		seen[label]++
		if n := seen[label]; n > 1 {
			label = label + " (" + strconv.Itoa(n) + ")"
		}
		out = append(out, restoreChoice{label: label, id: id, album: album})
	}
	for _, al := range rec.Albums {
		add(m.RestoreAlbumOption(al.Name), al.ID, true)
	}
	for _, f := range rec.Folders {
		add(m.RestoreFolderOption(f.Name), f.ID, false)
	}
	labels := make([]string, len(out))
	for i := range out {
		labels[i] = out[i].label
	}
	rs.choiceSrc, rs.choiceLang, rs.choiceCache, rs.choiceLabels = rec, m, out, labels
	return out
}

func parseNodeIDs(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t' || r == '\r' }) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (a *App) restoreNodeIDs() []string {
	rs := &a.restore
	if rs.idsInput != rs.ids {
		rs.idsInput = rs.ids
		rs.idsCache = parseNodeIDs(rs.ids)
	}
	return rs.idsCache
}
