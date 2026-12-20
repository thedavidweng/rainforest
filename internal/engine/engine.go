package engine

import (
	"context"
	"errors"
	"fmt"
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
	e := &Engine{
		store:        cfg.Store,
		credStore:    cfg.CredStore,
		client:       cfg.Client,
		observer:     cfg.Observer,
		pollInterval: poll,
		active:       make(map[string]*activeTransferControl),
		scanning:     make(map[string]string),
	}
	if cfg.Store != nil {
		if settings, err := cfg.Store.GetSettings(context.Background()); err == nil {
			e.backupsStopped.Store(settings.BackupsStopped)
		}
	}
	return e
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
