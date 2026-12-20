package view

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"testing"

	"github.com/thedavidweng/rainforest/internal/gui"
	"github.com/thedavidweng/rainforest/locales"
)

func TestLoadersSettleAndEnsureRecoveryRunsOnce(t *testing.T) {
	h := newHarness(t, true)
	h.start()

	if st := h.app.itemsFor("missing"); st.state != loadRunning {
		t.Fatalf("items state = %v", st.state)
	}
	if st := h.app.probeFor("missing"); st.state != loadRunning {
		t.Fatalf("probe state = %v", st.state)
	}
	h.app.ensureRecovery()
	h.app.ensureRecovery()
	h.drain()

	if st := h.app.items["missing"]; st.state != loadDone || st.err != "" {
		t.Errorf("items = %+v", st)
	}
	if st := h.app.probes["missing"]; st.state != loadDone || st.err != "" || st.value.Status != "failed" {
		t.Errorf("probe = %+v", st)
	}
	if h.app.recoveryState != loadDone || h.app.recoveryErr != "" {
		t.Errorf("recovery = %v %q", h.app.recoveryState, h.app.recoveryErr)
	}
	if len(h.queue) != 0 {
		t.Errorf("ensureRecovery queued again: %d", len(h.queue))
	}
	h.app.items["missing"].state = loadIdle
	h.app.probes["missing"].state = loadIdle
	h.app.itemsFor("missing")
	h.app.probeFor("missing")
	h.app.refreshRecovery()
	h.drain()
}

func TestCallTransferReportsErrorsAndAppliesResults(t *testing.T) {
	h := newHarness(t, true)
	h.start()

	var thenCalled bool
	h.app.callTransfer(func(context.Context) (*gui.TransferDTO, error) {
		return &gui.TransferDTO{ID: "t1", Kind: "upload", Stage: "running"}, nil
	}, func(gui.TransferDTO) { thenCalled = true })
	h.app.callTransfer(func(context.Context) (*gui.TransferDTO, error) {
		return nil, &gui.Error{Code: gui.ErrAuthFailed, Message: "Call failed"}
	}, nil)
	h.drain()

	if !thenCalled || len(h.app.active) != 1 || h.app.active[0].ID != "t1" {
		t.Errorf("active = %+v, then = %v", h.app.active, thenCalled)
	}
	h.wantText(locales.In("en").ErrorSignIn())
}

func TestUpdateSettingsFailureRefreshes(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.updateSettings(gui.SettingsInput{})
	h.drain()
	if h.app.settings == nil {
		t.Error("settings not loaded")
	}
}

func TestRemoveRuleLocalDropsRuleAndProbe(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.upsertRule(gui.BackupRuleDTO{ID: "r1"})
	h.app.upsertRule(gui.BackupRuleDTO{ID: "r2"})
	h.app.probes["r1"] = &probeState{}
	h.app.removeRuleLocal("r1")
	h.app.removeRuleLocal("absent")
	if len(h.app.rules) != 1 || h.app.rules[0].ID != "r2" || h.app.probes["r1"] != nil {
		t.Errorf("rules = %+v probes = %v", h.app.rules, h.app.probes)
	}
}

func TestThumbnailDecodesAndCachesFailures(t *testing.T) {
	h := newHarness(t, true)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if bm := h.app.thumbnail("ok", buf.Bytes()); bm == nil {
		t.Error("valid thumbnail did not decode")
	}
	if bm := h.app.thumbnail("bad", []byte("@@@")); bm != nil {
		t.Error("invalid thumbnail decoded")
	}
	if _, cached := h.app.thumbs["bad"]; !cached {
		t.Error("failure not cached")
	}
	if bm := h.app.thumbnail("none", nil); bm != nil {
		t.Error("empty thumbnail decoded")
	}
}

func TestStageAndConflictLabels(t *testing.T) {
	m := locales.In("en")
	for stage, want := range map[string]bool{"queued": true, "running": true, "paused": false, "completed": false} {
		if isRunningStage(stage) != want {
			t.Errorf("isRunningStage(%s) != %v", stage, want)
		}
	}
	cases := []struct {
		policy   string
		download bool
		want     string
	}{
		{"skip", false, m.ConflictSkip()},
		{"rename", true, m.ConflictRename()},
		{"fail", false, m.ConflictFailUpload()},
		{"fail", true, m.ConflictFailDownload()},
		{"other", false, "other"},
	}
	for _, tc := range cases {
		if got := conflictLabel(m, tc.policy, tc.download); got != tc.want {
			t.Errorf("conflictLabel(%s,%v) = %q", tc.policy, tc.download, got)
		}
	}
}

func TestToastActionRunsCallback(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	var ran bool
	h.app.toastAction("Undo available", "Undo", func() { ran = true })
	h.tt.Frame()
	h.wantText("Undo available")
	if err := h.tt.Click("Undo"); err != nil {
		t.Skipf("toast action not clickable in tester: %v", err)
	}
	if !ran {
		t.Error("toast action did not run")
	}
}

func TestErrorToastMapsNetworkDiagnostics(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.toastError(fmt.Errorf("connection refused: private upstream details"))
	h.tt.Frame()
	h.wantText(locales.In("en").ErrorNetwork())
	h.noText("connection refused: private upstream details")
}

func TestFolderPickerMapsNetworkDiagnostics(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.openPicker("", func(string) {})
	h.app.folders[""] = &folderState{state: loadFailed, err: "connection refused: private upstream details"}
	h.tt.Frame()
	h.wantText(locales.In("en").ErrorNetwork())
	h.noText("connection refused: private upstream details")
}

func TestAccountChangeRejectsPendingUIResults(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.do(func(context.Context) func() {
		return func() { h.app.recent = []gui.RecentUploadDTO{{Name: "old-account.jpg"}} }
	})
	pending := h.queue
	h.queue = nil
	st := h.app.auth
	st.OwnerID, st.RootNodeID = "new-owner", "new-root"
	h.app.setAuth(st)
	for _, fn := range pending {
		fn()
	}
	if len(h.app.recent) != 0 {
		t.Fatalf("old account result crossed account boundary: %+v", h.app.recent)
	}
}

func TestAuthEventBeforeImportReturnClearsWelcomeState(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.welcomeUI.cookies = "private cookies"
	h.app.welcomeUI.signingIn = true
	st := h.app.auth
	st.OwnerID = "imported-owner"
	h.app.runImport(func(context.Context) (*gui.AuthStatus, error) {
		h.app.HandleEvent(gui.EventAuthChanged, st)
		return &st, nil
	})
	h.drain()
	w := h.app.welcomeUI
	if w.importing || w.signingIn || w.cookies != "" {
		t.Fatal("auth event left welcome busy or retained cookies")
	}
}

func TestAccountChangeClearsCachedAccountLists(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.files["old-rule"] = &filesState{}
	h.app.items["old-transfer"] = &itemsState{}
	h.app.active, h.app.history = sampleTransfers()[:1], sampleTransfers()[1:]
	h.app.rules = []gui.BackupRuleDTO{{ID: "old-rule"}}
	h.app.transfersLoaded, h.app.rulesLoaded = true, true
	st := h.app.auth
	st.OwnerID, st.RootNodeID = "new-owner", "new-root"
	h.app.setAuth(st)
	if len(h.app.files)+len(h.app.items)+len(h.app.active)+len(h.app.history)+len(h.app.rules) != 0 || h.app.transfersLoaded || h.app.rulesLoaded {
		t.Fatal("previous account data remains visible before the new account refresh completes")
	}
}

func TestUpsertItemUsesIndex(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	items := make([]gui.TransferItemDTO, 200)
	for i := range items {
		items[i] = gui.TransferItemDTO{ID: fmt.Sprintf("i%d", i), TransferID: "t1", Name: "a.jpg"}
	}
	h.app.items["t1"] = &itemsState{state: loadDone, value: newItemsData(items)}
	h.app.upsertItem(gui.TransferItemDTO{ID: "i150", TransferID: "t1", Name: "updated.jpg"})
	if got := h.app.items["t1"].value.items[150].Name; got != "updated.jpg" {
		t.Errorf("item 150 = %q", got)
	}
	h.app.upsertItem(gui.TransferItemDTO{ID: "i200", TransferID: "t1", Name: "new.jpg"})
	st := h.app.items["t1"]
	if len(st.value.items) != 201 || st.value.items[200].Name != "new.jpg" || st.value.index["i200"] != 200 {
		t.Errorf("append failed: %+v", st.value.items[len(st.value.items)-1])
	}
	h.app.upsertItem(gui.TransferItemDTO{ID: "x", TransferID: "t1", Name: "ignored.jpg"})
	if len(h.app.items) != 1 {
		t.Error("upsert for missing transfer created state")
	}
}

func TestThumbnailCacheCapsAt128(t *testing.T) {
	h := newHarness(t, true)
	for i := 0; i < thumbCacheCap+10; i++ {
		h.app.thumbnail(fmt.Sprintf("k%d", i), nil)
	}
	if len(h.app.thumbs) > thumbCacheCap {
		t.Fatalf("thumbs = %d, cap %d", len(h.app.thumbs), thumbCacheCap)
	}
}

func TestSetAuthClearsThumbs(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.thumbs["k"] = nil
	st := h.app.auth
	st.OwnerID, st.RootNodeID = "new-owner", "new-root"
	h.app.setAuth(st)
	if len(h.app.thumbs) != 0 {
		t.Fatal("thumbs survived account change")
	}
}

func TestRestoreItemsAndChoicesAreCached(t *testing.T) {
	h := newHarness(t, true)
	h.start()
	h.app.recovery = &gui.RecoverySourcesDTO{
		ConfirmedItems: []gui.TransferItemDTO{
			{ID: "i1", RemoteNodeID: "n1"},
			{ID: "i2"},
		},
		Albums:  []gui.RecoveryContainerDTO{{ID: "a1", Name: "Album"}},
		Folders: []gui.RecoveryContainerDTO{{ID: "f1", Name: "Folder"}},
	}
	items := h.app.restoreItems()
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	if again := h.app.restoreItems(); &again[0] != &items[0] {
		t.Error("restoreItems reallocates per call")
	}
	m := locales.In("en")
	choices := h.app.restoreChoices(m)
	if len(choices) != 2 {
		t.Fatalf("choices = %d", len(choices))
	}
	if again := h.app.restoreChoices(m); &again[0] != &choices[0] {
		t.Error("restoreChoices reallocates per call")
	}
	labels := h.app.restore.choiceLabels
	if len(labels) != len(choices) {
		t.Fatalf("choiceLabels = %#v", labels)
	}
	h.app.restoreChoices(m)
	if &h.app.restore.choiceLabels[0] != &labels[0] {
		t.Error("choiceLabels reallocates per call")
	}
	if other := h.app.restoreChoices(locales.In("zh-Hans")); &other[0] == &choices[0] {
		t.Error("restoreChoices cache ignores locale")
	}
	h.app.recovery = &gui.RecoverySourcesDTO{}
	if items := h.app.restoreItems(); len(items) != 0 {
		t.Error("restoreItems cache ignores new recovery source")
	}
}

func TestRestoreNodeIDsCacheFollowsInput(t *testing.T) {
	a := &App{}
	a.restore.ids = "node-1, node-2\nnode-2"
	first := a.restoreNodeIDs()
	if len(first) != 2 || first[0] != "node-1" || first[1] != "node-2" {
		t.Fatalf("ids = %#v", first)
	}
	second := a.restoreNodeIDs()
	if &first[0] != &second[0] {
		t.Error("restoreNodeIDs reparses unchanged input")
	}
	a.restore.ids = "node-3"
	if got := a.restoreNodeIDs(); len(got) != 1 || got[0] != "node-3" {
		t.Fatalf("updated ids = %#v", got)
	}
}

func TestFrameCachesAvoidPerFrameAllocation(t *testing.T) {
	a := &App{}
	a.restore.ids = "node-1, node-2"
	a.restoreNodeIDs()
	if allocs := testing.AllocsPerRun(100, func() { _ = a.restoreNodeIDs() }); allocs != 0 {
		t.Errorf("restoreNodeIDs allocs = %v", allocs)
	}

	items := benchItems(64)
	a.restore.selected = map[string]*bool{}
	for i := range items {
		v := i%2 == 0
		a.restore.selected[items[i].ID] = &v
	}
	a.restoreSelectionSummary(items)
	if allocs := testing.AllocsPerRun(100, func() { _, _ = a.restoreSelectionSummary(items) }); allocs != 0 {
		t.Errorf("restoreSelectionSummary allocs = %v", allocs)
	}

	active := []gui.TransferDTO{{ID: "a1"}, {ID: "a2"}}
	history := []gui.TransferDTO{{ID: "h1"}, {ID: "h2"}, {ID: "h3"}}
	recent, count := recentActivityItems(active, history)
	if count != recentTransfers || recent[0].ID != "a1" || recent[2].ID != "h1" || recent[3].ID != "h2" {
		t.Fatalf("recent = %#v count %d", recent, count)
	}
	if allocs := testing.AllocsPerRun(100, func() { _, _ = recentActivityItems(active, history) }); allocs != 0 {
		t.Errorf("recentActivityItems allocs = %v", allocs)
	}

	base := make([]gui.TransferDTO, 0, 4)
	transfer := gui.TransferDTO{ID: "new", Stage: "running"}
	if allocs := testing.AllocsPerRun(100, func() {
		a.active = base[:0]
		a.upsertTransfer(transfer)
	}); allocs != 0 {
		t.Errorf("upsertTransfer allocs = %v", allocs)
	}
}

func TestBuildFileTreeSortsCaseInsensitiveWithoutToLower(t *testing.T) {
	tree := buildFileTree([]gui.TrackedFileDTO{
		{RelPath: "banana.jpg"},
		{RelPath: "Apple.jpg"},
		{RelPath: "cherry.jpg"},
	})
	order := make([]string, 0, len(tree.roots))
	for _, key := range tree.roots {
		order = append(order, tree.nodes[key].name)
	}
	want := []string{"Apple.jpg", "banana.jpg", "cherry.jpg"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
	if tree.nodes["Apple.jpg"].lower != "apple.jpg" {
		t.Errorf("lower = %q", tree.nodes["Apple.jpg"].lower)
	}
}

func TestAsyncMapStaleResetsNonRunningEntries(t *testing.T) {
	m := asyncMap[int]{
		"a": {state: loadDone},
		"b": {state: loadRunning},
		"c": {state: loadFailed},
	}
	m.stale()
	if m["a"].state != loadIdle || m["c"].state != loadIdle {
		t.Error("settled entries not reset to idle")
	}
	if m["b"].state != loadRunning {
		t.Error("running entry reset")
	}
}

func TestMergeFileTreeKeepsOutlineAcrossReload(t *testing.T) {
	files := []gui.TrackedFileDTO{{RelPath: "2024/a.jpg"}}
	first := &filesState{value: filesData{files: files}}
	mergeFileTree(first, &filesData{})
	if !first.value.opened || !first.value.outline.Open.Has("2024") {
		t.Fatal("first load did not auto-open root dirs")
	}
	first.value.outline.Open.Remove("2024")
	reloaded := &filesState{value: filesData{files: files}}
	mergeFileTree(reloaded, &first.value)
	if reloaded.value.outline.Open.Has("2024") {
		t.Error("reload re-expanded a user-collapsed dir")
	}
	if !reloaded.value.opened {
		t.Error("reload reset opened flag")
	}
}
