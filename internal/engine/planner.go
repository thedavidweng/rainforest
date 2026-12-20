package engine

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/store"
)

const (
	maxPlanPreviewThumbs = 32
)

var photoExtensions = map[string]bool{
	".jpg":  true,
	".jpeg": true,
	".png":  true,
	".gif":  true,
	".webp": true,
	".heic": true,
	".heif": true,
	".avif": true,
	".bmp":  true,
	".tif":  true,
	".tiff": true,
	".dng":  true,
	".cr2":  true,
	".cr3":  true,
	".nef":  true,
	".arw":  true,
	".orf":  true,
	".rw2":  true,
	".raf":  true,
}

var videoExtensions = map[string]bool{
	".mp4":  true,
	".mov":  true,
	".m4v":  true,
	".avi":  true,
	".mkv":  true,
	".webm": true,
	".3gp":  true,
	".mts":  true,
	".m2ts": true,
}

func ClassifyMediaFile(name string) (store.MediaType, bool) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	if photoExtensions[ext] {
		return store.MediaTypePhoto, true
	}
	if videoExtensions[ext] {
		return store.MediaTypeVideo, true
	}
	return "", false
}

type PlanItem struct {
	LocalPath string          `json:"localPath"`
	Name      string          `json:"name"`
	MediaType store.MediaType `json:"mediaType"`
	Size      int64           `json:"size"`
	Width     int             `json:"width,omitempty"`
	Height    int             `json:"height,omitempty"`
	Thumbnail []byte          `json:"-"`
	RemoteDir string          `json:"remoteDir,omitempty"`
}

type UploadPlan struct {
	SourceSummary       string                 `json:"sourceSummary"`
	PhotoCount          int                    `json:"photoCount"`
	VideoCount          int                    `json:"videoCount"`
	TotalCount          int                    `json:"totalCount"`
	TotalBytes          int64                  `json:"totalBytes"`
	SkippedUnsupported  int                    `json:"skippedUnsupported"`
	ConflictPolicy      aphotos.ConflictPolicy `json:"conflictPolicy"`
	KeepFolderStructure bool                   `json:"keepFolderStructure"`
	Destination         DestinationCapability  `json:"destination"`
	Items               []PlanItem             `json:"items"`
}

type PlanOptions struct {
	DestinationNodeID   string
	ConflictPolicy      aphotos.ConflictPolicy
	IncludeVideos       *bool
	IncludePreviews     bool
	KeepFolderStructure *bool
}

func (e *Engine) PlanUpload(ctx context.Context, paths []string, opts PlanOptions) (*UploadPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, &aphotos.ConfigError{
			Field:   "paths",
			Message: "at least one file or directory path is required",
		}
	}

	includeVideos := true
	if opts.IncludeVideos != nil {
		includeVideos = *opts.IncludeVideos
	}

	conflict := opts.ConflictPolicy
	if conflict == "" {
		if st := e.Store(); st != nil {
			if cfg, err := st.GetSettings(ctx); err == nil {
				conflict = cfg.DefaultConflictPolicy
			}
		}
		if conflict == "" {
			conflict = aphotos.ConflictSkip
		}
	}

	seen := make(map[string]struct{})
	hasDirectory := false
	var items []PlanItem
	var photoCount, videoCount, skipped int
	var totalBytes int64
	for _, rawPath := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cleaned := strings.TrimSpace(rawPath)
		if cleaned == "" {
			continue
		}
		absPath, err := filepath.Abs(cleaned)
		if err != nil {
			return nil, fmt.Errorf("resolve path %q: %w", cleaned, err)
		}
		info, err := os.Stat(absPath)
		if err != nil {
			return nil, fmt.Errorf("stat %q: %w", absPath, err)
		}

		if !info.IsDir() {
			if _, ok := seen[absPath]; ok {
				continue
			}
			seen[absPath] = struct{}{}
			mt, supported := ClassifyMediaFile(info.Name())
			if !supported || (!includeVideos && mt == store.MediaTypeVideo) {
				skipped++
				continue
			}
			it := e.buildPlanItem(absPath, info, mt)
			items = append(items, it)
			totalBytes += info.Size()
			if mt == store.MediaTypePhoto {
				photoCount++
			} else {
				videoCount++
			}
			continue
		}

		hasDirectory = true
		walkErr := filepath.WalkDir(absPath, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() {
				if p != absPath && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if _, ok := seen[p]; ok {
				return nil
			}
			seen[p] = struct{}{}

			mt, supported := ClassifyMediaFile(d.Name())
			if !supported || (!includeVideos && mt == store.MediaTypeVideo) {
				skipped++
				return nil
			}
			fInfo, iErr := d.Info()
			if iErr != nil {
				return iErr
			}
			it := e.buildPlanItem(p, fInfo, mt)
			it.RemoteDir = mirroredRemoteDir(absPath, p)
			items = append(items, it)
			totalBytes += fInfo.Size()
			if mt == store.MediaTypePhoto {
				photoCount++
			} else {
				videoCount++
			}
			return nil
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].LocalPath < items[j].LocalPath
	})

	if opts.IncludePreviews {
		e.decodePlanPreviews(ctx, items)
	}

	destCap := e.ProbeDestination(ctx, opts.DestinationNodeID)
	keepStructure := hasDirectory
	if opts.KeepFolderStructure != nil {
		keepStructure = *opts.KeepFolderStructure
	}
	keepStructure = keepStructure && destCap.StructureSupported
	if !keepStructure {
		for i := range items {
			items[i].RemoteDir = ""
		}
	}
	summary := summarizePaths(paths, len(items))

	return &UploadPlan{
		SourceSummary:       summary,
		PhotoCount:          photoCount,
		VideoCount:          videoCount,
		TotalCount:          len(items),
		TotalBytes:          totalBytes,
		SkippedUnsupported:  skipped,
		ConflictPolicy:      conflict,
		KeepFolderStructure: keepStructure,
		Destination:         destCap,
		Items:               items,
	}, nil
}

func summarizePaths(paths []string, itemCount int) string {
	if len(paths) == 1 {
		base := filepath.Base(strings.TrimSpace(paths[0]))
		if base != "" && base != "." {
			return fmt.Sprintf("%s (%d items)", base, itemCount)
		}
	}
	return fmt.Sprintf("%d selected paths (%d items)", len(paths), itemCount)
}

func (e *Engine) decodePlanPreviews(ctx context.Context, items []PlanItem) {
	var idxs []int
	for i := range items {
		if len(idxs) >= maxPlanPreviewThumbs {
			break
		}
		if items[i].MediaType == store.MediaTypePhoto {
			idxs = append(idxs, i)
		}
	}
	workers := min(4, len(idxs))
	if workers == 0 {
		return
	}
	idxCh := make(chan int, len(idxs))
	for _, i := range idxs {
		idxCh <- i
	}
	close(idxCh)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range idxCh {
				if ctx.Err() != nil {
					return
				}
				thumb, err := e.LocalThumbnail(items[i].LocalPath)
				if err != nil {
					continue
				}
				items[i].Width = thumb.Width
				items[i].Height = thumb.Height
				items[i].Thumbnail = thumb.Data
			}
		})
	}
	wg.Wait()
}

func (e *Engine) buildPlanItem(absPath string, info os.FileInfo, mt store.MediaType) PlanItem {
	return PlanItem{
		LocalPath: absPath,
		Name:      info.Name(),
		MediaType: mt,
		Size:      info.Size(),
	}
}

func mirroredRemoteDir(selectedRoot, filePath string) string {
	rel, err := filepath.Rel(selectedRoot, filepath.Dir(filePath))
	if err != nil {
		return ""
	}
	var parts []string
	if base := filepath.Base(selectedRoot); base != "." && base != string(filepath.Separator) {
		parts = append(parts, base)
	}
	if rel != "." {
		parts = append(parts, filepath.ToSlash(rel))
	}
	return strings.Join(parts, "/")
}

var md5BufPool = sync.Pool{New: func() any {
	b := make([]byte, 128*1024)
	return &b
}}

func computeFileMD5(path string) (string, error) {
	infoBefore, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := md5.New()
	bufp, _ := md5BufPool.Get().(*[]byte)
	n, err := io.CopyBuffer(h, f, *bufp)
	md5BufPool.Put(bufp)
	if err != nil {
		return "", err
	}
	infoAfter, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if infoBefore.Size() != infoAfter.Size() || infoBefore.ModTime().UnixNano() != infoAfter.ModTime().UnixNano() || n != infoBefore.Size() {
		return "", errFileModifiedMidFlight
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
