package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/credstore"
	"github.com/thedavidweng/rainforest/internal/store"
)

var (
	ErrOffline               = errors.New("account credentials not configured")
	errFileModifiedMidFlight = errors.New("file modified while upload was in progress")
)

type Observer struct {
	OnTransferStage    func(tr store.Transfer)
	OnTransferProgress func(tr store.Transfer, item store.TransferItem)
	OnBackupStatus     func(rule store.BackupRule)
}

type Config struct {
	Store        *store.Store
	CredStore    credstore.Store
	Client       *aphotos.Client
	Observer     Observer
	PollInterval time.Duration
}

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

type Engine struct {
	mu           sync.RWMutex
	store        *store.Store
	credStore    credstore.Store
	client       *aphotos.Client
	observer     Observer
	pollInterval time.Duration

	activeMu sync.Mutex
	active   map[string]*activeTransferControl

	liveMu      sync.Mutex
	live        map[string]*transferLive
	terminalIDs map[string]struct{}
	terminalQ   []string

	thumbs thumbnailCache

	backupsStopped atomic.Bool

	scanMu   sync.Mutex
	scanning map[string]string
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup
}

func New(cfg Config) *Engine {
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = 30 * time.Second
	}
	return &Engine{
		store:        cfg.Store,
		credStore:    cfg.CredStore,
		client:       cfg.Client,
		observer:     cfg.Observer,
		pollInterval: poll,
		active:       make(map[string]*activeTransferControl),
		scanning:     make(map[string]string),
	}
}

func (e *Engine) Store() *store.Store {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.store
}

func (e *Engine) CredStore() credstore.Store {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.credStore
}

func (e *Engine) Client() *aphotos.Client {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.client
}

func (e *Engine) SetClient(c *aphotos.Client) {
	e.mu.Lock()
	old := e.client
	e.client = c
	e.mu.Unlock()
	if old != c {
		e.activeMu.Lock()
		for _, ctrl := range e.active {
			ctrl.setPaused(false)
			ctrl.cancel()
		}
		e.activeMu.Unlock()
	}
	if old != nil && old != c {
		_ = old.Close()
	}
}

func (e *Engine) SetObserver(obs Observer) {
	e.mu.Lock()
	e.observer = obs
	e.mu.Unlock()
}

func (e *Engine) emitTransferStage(tr store.Transfer) {
	if tr.ID != "" {
		terminal := store.IsTerminalStage(tr.Stage)
		st := e.transferLive(tr.ID)
		st.mu.Lock()
		if st.base.ID == "" || !tr.UpdatedAt.Before(st.base.UpdatedAt) {
			st.base = tr
		}
		if terminal {
			st.inflight = nil
		}
		st.mu.Unlock()
		if terminal {
			e.markTerminal(tr.ID)
			e.pruneLive(tr.ID)
		}
	}
	e.mu.RLock()
	fn := e.observer.OnTransferStage
	e.mu.RUnlock()
	if fn != nil {
		fn(tr)
	}
}

func (e *Engine) emitTransferProgress(tr store.Transfer, item store.TransferItem) {
	out := tr
	if tr.ID != "" {
		if st := e.lookupLive(tr.ID); st != nil {
			st.mu.Lock()
			delete(st.inflight, item.ID)
			st.base = tr
			out = st.snapshotLocked()
			st.mu.Unlock()
		}
	}
	e.emitTransferProgressRaw(out, item)
}

// emitLiveByteProgress folds one in-flight item into the last aggregate.
// The transfer value captured when a batch starts stays at zero done-counts,
// and publishing it replaces newer totals in the UI.
func (e *Engine) emitLiveByteProgress(fallback store.Transfer, item store.TransferItem) {
	if fallback.ID == "" {
		e.emitTransferProgressRaw(fallback, item)
		return
	}
	if e.isTerminal(fallback.ID) {
		return
	}
	st := e.transferLive(fallback.ID)
	st.mu.Lock()
	if store.IsTerminalStage(st.base.Stage) {
		st.mu.Unlock()
		return
	}
	if st.base.ID == "" {
		st.base = fallback
	}
	if st.inflight == nil {
		st.inflight = map[string]int64{}
	}
	st.inflight[item.ID] = item.BytesDone
	out := st.snapshotLocked()
	st.mu.Unlock()
	e.emitTransferProgressRaw(out, item)
}

func (e *Engine) emitTransferProgressRaw(tr store.Transfer, item store.TransferItem) {
	e.mu.RLock()
	fn := e.observer.OnTransferProgress
	e.mu.RUnlock()
	if fn != nil {
		fn(tr, item)
	}
}

type transferLive struct {
	mu       sync.Mutex
	base     store.Transfer
	inflight map[string]int64
	counts   liveCounts
	seeded   bool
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
	err := st.UpdateTransfer(context.Background(), tr)
	if err == nil {
		lv.base = tr
	}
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

func (e *Engine) emitBackupStatus(rule store.BackupRule) {
	e.mu.RLock()
	fn := e.observer.OnBackupStatus
	e.mu.RUnlock()
	if fn != nil {
		fn(rule)
	}
}

func (e *Engine) Close() error {
	e.mu.Lock()
	bgCancel := e.bgCancel
	e.bgCancel = nil
	c := e.client
	e.client = nil
	e.mu.Unlock()

	if bgCancel != nil {
		bgCancel()
	}

	e.activeMu.Lock()
	for _, ctrl := range e.active {
		ctrl.setPaused(false)
		ctrl.cancel()
	}
	e.activeMu.Unlock()

	e.bgWG.Wait()
	if c != nil {
		_ = c.Close()
	}
	return nil
}

func (e *Engine) StartBackground(ctx context.Context) {
	e.mu.Lock()
	if e.bgCancel != nil {
		e.mu.Unlock()
		return
	}
	bgCtx, cancel := context.WithCancel(ctx)
	e.bgCancel = cancel
	poll := e.pollInterval
	e.mu.Unlock()

	e.bgWG.Go(func() {
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-ticker.C:
				e.runScheduledBackupScans(bgCtx)
			}
		}
	})
}

func (e *Engine) ReconcileOnStartup(ctx context.Context) error {
	st := e.Store()
	if st == nil {
		return nil
	}
	transfers, err := st.ListTransfersNeedingReconciliation(ctx)
	if err != nil {
		return err
	}
	client := e.Client()
	var firstRemoteErr error

	for ti := range transfers {
		tr := &transfers[ti]
		if err := ctx.Err(); err != nil {
			return err
		}
		destination := DestinationCapability{}
		destinationReadable := false
		if client != nil && (tr.Kind == store.TransferKindUpload || tr.Kind == store.TransferKindBackup) {
			destination = e.probeDestination(ctx, client, tr.DestNodeID)
			probeErr := destination.requireReadable()
			if probeErr == nil {
				probeErr = e.bindDestination(ctx, "transfer:"+tr.ID, destination)
			}
			if probeErr != nil {
				if firstRemoteErr == nil {
					firstRemoteErr = probeErr
				}
			} else {
				destinationReadable = true
			}
		}
		items, iErr := st.ListTransferItems(ctx, tr.ID)
		if iErr != nil {
			return iErr
		}
		for i := range items {
			it := &items[i]
			if it.Status != store.ItemStatusRunning && it.Status != store.ItemStatusUnconfirmed && it.Status != store.ItemStatusQueued {
				continue
			}
			if tr.Kind == store.TransferKindUpload || tr.Kind == store.TransferKindBackup {
				if destinationReadable && (it.Status == store.ItemStatusRunning || it.Status == store.ItemStatusUnconfirmed) {
					node, fErr := findExistingInDestination(ctx, client, destination, *it)
					if fErr != nil && firstRemoteErr == nil {
						firstRemoteErr = fErr
					}
					if fErr == nil && node != nil && strings.TrimSpace(node.ID) != "" {
						it.Status = reconciledStatus(destination)
						it.RemoteNodeID = node.ID
						it.BytesDone = it.Size
						it.ErrorMessage = ""
						it.UpdatedAt = time.Now().UTC()
						_ = st.UpdateTransferItem(ctx, *it)
						continue
					}
				}
				switch it.Status {
				case store.ItemStatusRunning:
					it.Status = store.ItemStatusUnconfirmed
					if it.ErrorMessage == "" {
						it.ErrorMessage = "interrupted before upload confirmation; awaiting reconciliation or retry"
					}
					it.UpdatedAt = time.Now().UTC()
					_ = st.UpdateTransferItem(ctx, *it)
				case store.ItemStatusQueued:
					it.Status = store.ItemStatusUnconfirmed
					it.ErrorMessage = "transfer interrupted before item execution"
					it.UpdatedAt = time.Now().UTC()
					_ = st.UpdateTransferItem(ctx, *it)
				}
			} else if tr.Kind == store.TransferKindDownload {
				if it.Status == store.ItemStatusRunning || it.Status == store.ItemStatusQueued {
					it.Status = store.ItemStatusFailed
					it.ErrorMessage = "download interrupted before completion"
					it.UpdatedAt = time.Now().UTC()
					_ = st.UpdateTransferItem(ctx, *it)
				}
			}
		}

		updatedTr, rErr := e.recomputeAndSeed(ctx, st, tr.ID, "")
		if rErr != nil {
			return rErr
		}
		e.emitTransferStage(updatedTr)
	}
	return firstRemoteErr
}

func findRemoteNodeForItem(ctx context.Context, client *aphotos.Client, item store.TransferItem, parentNodeID string) (*aphotos.Node, error) {
	if client == nil {
		return nil, ErrOffline
	}
	md5Hex := strings.ToLower(strings.TrimSpace(item.MD5))
	if md5Hex == "" && strings.TrimSpace(item.LocalPath) != "" {
		if computed, err := computeFileMD5(item.LocalPath); err == nil {
			md5Hex = computed
		}
	}
	if md5Hex == "" {
		return nil, nil
	}

	parentID := strings.TrimSpace(parentNodeID)
	name := strings.TrimSpace(item.Name)

	matchesCandidate := func(cand *aphotos.Node) bool {
		if cand == nil || strings.TrimSpace(cand.ID) == "" || cand.Status == aphotos.NodeStatusTrash {
			return false
		}
		if cand.ContentProperties == nil {
			return false
		}
		candMD5 := strings.ToLower(strings.TrimSpace(cand.ContentProperties.MD5))
		if candMD5 == "" || !strings.EqualFold(candMD5, md5Hex) {
			return false
		}
		if item.Size > 0 && cand.ContentProperties.Size > 0 && cand.ContentProperties.Size != item.Size {
			return false
		}
		if parentID != "" && len(cand.Parents) > 0 {
			hasParent := slices.Contains(cand.Parents, parentID)
			if !hasParent {
				return false
			}
		}
		return true
	}

	fb := aphotos.NewFilter().Kind(aphotos.NodeKindFile).Status(aphotos.NodeStatusAvailable).MD5(md5Hex)
	if parentID != "" {
		fb = fb.ParentID(parentID)
	}
	page, err := client.QueryNodes(ctx, aphotos.NodeQueryOptions{
		Filter: fb,
		Limit:  10,
	})
	if err != nil {
		return nil, err
	}
	for i := range page.Items {
		cand := &page.Items[i]
		if matchesCandidate(cand) && (name == "" || cand.Name == name) {
			c := *cand
			return &c, nil
		}
	}
	for i := range page.Items {
		cand := &page.Items[i]
		if matchesCandidate(cand) {
			c := *cand
			return &c, nil
		}
	}

	if name != "" {
		nameFB := aphotos.NewFilter().Kind(aphotos.NodeKindFile).Status(aphotos.NodeStatusAvailable).NameExact(name)
		if parentID != "" {
			nameFB = nameFB.ParentID(parentID)
		}
		namePage, nErr := client.QueryNodes(ctx, aphotos.NodeQueryOptions{
			Filter: nameFB,
			Limit:  10,
		})
		if nErr != nil {
			return nil, nErr
		}
		for i := range namePage.Items {
			cand := &namePage.Items[i]
			if matchesCandidate(cand) {
				c := *cand
				return &c, nil
			}
		}
	}

	return nil, nil
}

func recomputeAndPersistTransfer(ctx context.Context, st *store.Store, transferID string, forceStage store.TransferStage) (store.Transfer, liveCounts, error) {
	tr, err := st.GetTransfer(ctx, transferID)
	if err != nil {
		return store.Transfer{}, liveCounts{}, err
	}
	items, err := st.ListTransferItems(ctx, transferID)
	if err != nil {
		return store.Transfer{}, liveCounts{}, err
	}

	counts := countsFromItems(items)
	applyCounts(&tr, counts, forceStage)

	if err := st.UpdateTransfer(ctx, tr); err != nil {
		return store.Transfer{}, liveCounts{}, err
	}
	return tr, counts, nil
}

func formatErrMsg(err error) string {
	if err == nil {
		return ""
	}
	return aphotos.Redact(fmt.Sprintf("%v", err))
}
