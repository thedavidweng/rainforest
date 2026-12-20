package engine

import (
	"context"
	"sync"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/store"
)

type activeTransferControl struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	paused   bool
	resumeCh chan struct{}
	doneCh   chan struct{}
}

func newTransferControl(cancel context.CancelFunc) *activeTransferControl {
	ch := make(chan struct{})
	close(ch)
	return &activeTransferControl{
		cancel:   cancel,
		paused:   false,
		resumeCh: ch,
		doneCh:   make(chan struct{}),
	}
}

func (c *activeTransferControl) setPaused(paused bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if paused && !c.paused {
		c.paused = true
		c.resumeCh = make(chan struct{})
	} else if !paused && c.paused {
		c.paused = false
		close(c.resumeCh)
	}
}

func (c *activeTransferControl) isPaused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused
}

func (c *activeTransferControl) waitIfPaused(ctx context.Context) error {
	for {
		c.mu.Lock()
		paused := c.paused
		ch := c.resumeCh
		c.mu.Unlock()
		if !paused {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

type transferLive struct {
	mu          sync.Mutex
	base        store.Transfer
	inflight    map[string]int64
	counts      liveCounts
	seeded      bool
	lastPersist time.Time
	dirtyItems  int
}

type liveCounts struct {
	bytesDone    int64
	bytesTotal   int64
	total        int
	done         int
	skipped      int
	failed       int
	unconfirmed  int
	cancelled    int
	active       int
	albumPending int
	firstErr     string
}

func (c *liveCounts) addItem(it store.TransferItem, sign int) {
	switch it.Status {
	case store.ItemStatusAlbumPending:
		c.albumPending += sign
		c.bytesDone += int64(sign) * it.Size
	case store.ItemStatusConfirmed:
		c.done += sign
		c.bytesDone += int64(sign) * it.Size
	case store.ItemStatusSkipped:
		c.skipped += sign
		c.bytesDone += int64(sign) * it.Size
	case store.ItemStatusFailed:
		c.failed += sign
	case store.ItemStatusUnconfirmed:
		c.unconfirmed += sign
	case store.ItemStatusCancelled:
		c.cancelled += sign
	case store.ItemStatusRunning, store.ItemStatusQueued:
		c.active += sign
		c.bytesDone += int64(sign) * it.BytesDone
	}
	if sign > 0 && c.firstErr == "" {
		switch it.Status {
		case store.ItemStatusAlbumPending, store.ItemStatusFailed, store.ItemStatusUnconfirmed:
			c.firstErr = it.ErrorMessage
		}
	}
}

func countsFromItems(items []store.TransferItem) liveCounts {
	var c liveCounts
	c.total = len(items)
	for i := range items {
		c.bytesTotal += items[i].Size
		c.addItem(items[i], 1)
	}
	return c
}

func deriveStage(forceStage store.TransferStage, c liveCounts, prev store.TransferStage) store.TransferStage {
	switch {
	case forceStage != "":
		return forceStage
	case c.active > 0:
		if prev == store.StagePaused {
			return store.StagePaused
		}
		return store.StageRunning
	case c.albumPending > 0:
		return store.StagePartial
	case c.unconfirmed > 0:
		return store.StageUnconfirmed
	case c.cancelled > 0 && c.done == 0 && c.failed == 0:
		return store.StageCancelled
	case c.failed > 0 && (c.done > 0 || c.skipped > 0):
		return store.StagePartial
	case c.failed > 0:
		return store.StageFailed
	default:
		return store.StageCompleted
	}
}

func applyCounts(tr *store.Transfer, c liveCounts, forceStage store.TransferStage) {
	tr.BytesDone = c.bytesDone
	if c.bytesTotal > 0 {
		tr.BytesTotal = c.bytesTotal
	}
	tr.ItemsDone = c.done
	tr.ItemsSkipped = c.skipped
	tr.ItemsFailed = c.failed
	tr.ItemsUnconfirmed = c.unconfirmed + c.albumPending
	tr.ItemsTotal = c.total
	tr.Stage = deriveStage(forceStage, c, tr.Stage)
	if c.firstErr != "" && tr.ErrorMessage == "" {
		tr.ErrorMessage = aphotos.Redact(c.firstErr)
	}
	now := time.Now().UTC()
	tr.UpdatedAt = now
	if store.IsTerminalStage(tr.Stage) && tr.FinishedAt == nil {
		tr.FinishedAt = &now
	}
}

func (e *Engine) markTerminal(id string) {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	if e.terminalIDs == nil {
		e.terminalIDs = map[string]struct{}{}
	}
	if _, ok := e.terminalIDs[id]; ok {
		return
	}
	e.terminalIDs[id] = struct{}{}
	e.terminalQ = append(e.terminalQ, id)
	if len(e.terminalQ) > 512 {
		delete(e.terminalIDs, e.terminalQ[0])
		e.terminalQ = e.terminalQ[1:]
	}
}

func (e *Engine) isTerminal(id string) bool {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	_, ok := e.terminalIDs[id]
	return ok
}

func (e *Engine) unmarkTerminal(id string) {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	delete(e.terminalIDs, id)
}

func (e *Engine) lookupLive(id string) *transferLive {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	return e.live[id]
}

func (e *Engine) pruneLive(id string) {
	e.liveMu.Lock()
	delete(e.live, id)
	e.liveMu.Unlock()
}

func (e *Engine) seedLive(tr store.Transfer, items []store.TransferItem) {
	e.unmarkTerminal(tr.ID)
	lv := e.transferLive(tr.ID)
	lv.mu.Lock()
	lv.counts = countsFromItems(items)
	lv.seeded = true
	lv.base = tr
	applyCounts(&lv.base, lv.counts, "")
	lv.mu.Unlock()
}

func (e *Engine) recomputeAndSeed(ctx context.Context, st *store.Store, transferID string, forceStage store.TransferStage) (store.Transfer, error) {
	tr, counts, err := recomputeAndPersistTransfer(ctx, st, transferID, forceStage)
	if err != nil {
		return tr, err
	}
	lv := e.transferLive(transferID)
	lv.mu.Lock()
	lv.counts = counts
	lv.seeded = true
	lv.base = tr
	if store.IsTerminalStage(tr.Stage) {
		lv.inflight = nil
	}
	lv.mu.Unlock()
	if store.IsTerminalStage(tr.Stage) {
		e.pruneLive(transferID)
	} else {
		e.unmarkTerminal(transferID)
	}
	return tr, nil
}

func (e *Engine) completeTransferItem(st *store.Store, transferID string, prevStatus store.ItemStatus, prevBytes int64, item store.TransferItem) {
	lv := e.lookupLive(transferID)
	if lv == nil {
		if tr, err := e.recomputeAndSeed(context.Background(), st, transferID, ""); err == nil {
			e.emitTransferProgress(tr, item)
		}
		return
	}
	lv.mu.Lock()
	if !lv.seeded {
		lv.mu.Unlock()
		return
	}
	lv.counts.addItem(store.TransferItem{Status: prevStatus, Size: item.Size, BytesDone: prevBytes}, -1)
	lv.counts.addItem(item, 1)
	tr := lv.base
	applyCounts(&tr, lv.counts, "")
	terminal := store.IsTerminalStage(tr.Stage)
	lv.dirtyItems++
	due := terminal || lv.dirtyItems >= 25 || time.Since(lv.lastPersist) >= 100*time.Millisecond
	var err error
	if due {
		err = st.UpdateTransfer(context.Background(), tr)
		if err == nil {
			lv.lastPersist = time.Now()
			lv.dirtyItems = 0
		}
	}
	lv.base = tr
	lv.mu.Unlock()
	if err != nil {
		return
	}
	if terminal {
		e.pruneLive(transferID)
		e.emitTransferStage(tr)
		return
	}
	e.emitTransferProgress(tr, item)
}

func (e *Engine) launchTransfer(transferID string, run func(ctx context.Context, ctrl *activeTransferControl)) {
	runCtx, cancel := context.WithCancel(context.Background())
	ctrl := newTransferControl(cancel)

	e.activeMu.Lock()
	if existing := e.active[transferID]; existing != nil {
		existing.setPaused(false)
		e.activeMu.Unlock()
		cancel()
		return
	}
	e.active[transferID] = ctrl
	e.activeMu.Unlock()

	e.bgWG.Go(func() {
		defer func() {
			e.activeMu.Lock()
			if e.active[transferID] == ctrl {
				delete(e.active, transferID)
			}
			e.activeMu.Unlock()
			close(ctrl.doneCh)
			cancel()
		}()
		run(runCtx, ctrl)
	})
}

func resolveWorkerCount(ctx context.Context, st *store.Store, itemCount int) int {
	workerCount := 2
	if cfg, sErr := st.GetSettings(ctx); sErr == nil && cfg.MaxUploadConcurrency > 0 {
		workerCount = cfg.MaxUploadConcurrency
	}
	if workerCount > itemCount && itemCount > 0 {
		workerCount = itemCount
	}
	if workerCount <= 0 {
		workerCount = 1
	}
	return workerCount
}

func runWorkerPool(ctx context.Context, ctrl *activeTransferControl, workers int, indexes []int, fn func(idx int) bool) {
	indexCh := make(chan int, len(indexes))
	for _, i := range indexes {
		indexCh <- i
	}
	close(indexCh)

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for idx := range indexCh {
				if wErr := ctrl.waitIfPaused(ctx); wErr != nil {
					return
				}
				if !fn(idx) {
					return
				}
			}
		})
	}
	wg.Wait()
}

func (e *Engine) transferLive(id string) *transferLive {
	e.liveMu.Lock()
	defer e.liveMu.Unlock()
	if e.live == nil {
		e.live = map[string]*transferLive{}
	}
	st := e.live[id]
	if st == nil {
		st = &transferLive{}
		e.live[id] = st
	}
	return st
}

func (st *transferLive) snapshotLocked() store.Transfer {
	tr := st.base
	for _, n := range st.inflight {
		tr.BytesDone += n
	}
	if tr.BytesTotal > 0 && tr.BytesDone > tr.BytesTotal {
		tr.BytesDone = tr.BytesTotal
	}
	return tr
}

func (e *Engine) setStatusAndEmit(ctx context.Context, st *store.Store, tr store.Transfer, stage store.TransferStage) {
	tr.Stage = stage
	tr.UpdatedAt = time.Now().UTC()
	_ = st.UpdateTransfer(ctx, tr)
	e.emitTransferStage(tr)
}

func (e *Engine) executeTransferItems(ctx context.Context, st *store.Store, transferID string, ctrl *activeTransferControl, filter func(store.TransferItem) bool, process func(store.TransferItem) store.TransferItem) {
	tr, err := st.GetTransfer(ctx, transferID)
	if err != nil {
		return
	}
	if !ctrl.isPaused() && tr.Stage != store.StagePaused {
		e.setStatusAndEmit(ctx, st, tr, store.StageRunning)
	}

	items, err := st.ListTransferItems(ctx, transferID)
	if err != nil {
		return
	}
	e.seedLive(tr, items)

	workerCount := resolveWorkerCount(ctx, st, len(items))

	var indexes []int
	for i := range items {
		if filter(items[i]) {
			indexes = append(indexes, i)
		}
	}

	runWorkerPool(ctx, ctrl, workerCount, indexes, func(idx int) bool {
		item := items[idx]
		prevStatus, prevBytes := item.Status, item.BytesDone
		updated := process(item)
		e.completeTransferItem(st, transferID, prevStatus, prevBytes, updated)
		return true
	})
}
