package engine

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/store"
)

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
