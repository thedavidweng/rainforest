package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalThumbnailAllowsFileLargerThanFormerByteCap(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 32, 24))
	img.Set(1, 1, color.RGBA{R: 240, G: 10, B: 10, A: 255})
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, enc.Len()+21<<20)
	copy(raw, enc.Bytes())
	path := filepath.Join(t.TempDir(), "padded.jpg")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := New(Config{}).LocalThumbnail(path)
	if err != nil {
		t.Fatalf("LocalThumbnail: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(th.Data))
	if err != nil || cfg.Width != 32 || cfg.Height != 24 {
		t.Fatalf("thumbnail = %dx%d (%v), want 32x24", cfg.Width, cfg.Height, err)
	}
}

func TestLocalThumbnailScalesOversizedJPEG(t *testing.T) {
	t.Parallel()
	const w, h = 2400, 1600
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		img.Set(x, 0, color.RGBA{R: uint8(x % 255), A: 255})
	}
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, &jpeg.Options{Quality: 50}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "wide.jpg")
	if err := os.WriteFile(path, enc.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := New(Config{}).LocalThumbnail(path)
	if err != nil {
		t.Fatalf("LocalThumbnail: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(th.Data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 320 || cfg.Height != 213 {
		t.Fatalf("thumbnail = %dx%d, want 320x213", cfg.Width, cfg.Height)
	}
	if th.Width != w || th.Height != h {
		t.Fatalf("source dims = %dx%d, want %dx%d", th.Width, th.Height, w, h)
	}
}

func TestLocalThumbnailUsesEmbeddedJPEG(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	img.Set(0, 0, color.RGBA{G: 200, A: 255})
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, nil); err != nil {
		t.Fatal(err)
	}
	raw := append([]byte("heic-container-placeholder"), enc.Bytes()...)
	path := filepath.Join(t.TempDir(), "shot.heic")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := New(Config{}).LocalThumbnail(path)
	if err != nil {
		t.Fatalf("LocalThumbnail: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(th.Data))
	if err != nil || cfg.Width != 40 || cfg.Height != 20 {
		t.Fatalf("thumbnail = %dx%d (%v), want 40x20", cfg.Width, cfg.Height, err)
	}
}

func TestLocalThumbnailSkipsInvalidEmbeddedJPEGCandidate(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 24, 12))
	img.Set(0, 0, color.RGBA{R: 180, A: 255})
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, nil); err != nil {
		t.Fatal(err)
	}
	raw := append([]byte{'x', 0xFF, 0xD8, 0xFF, 0x00, 'x', 'x'}, enc.Bytes()...)
	path := filepath.Join(t.TempDir(), "shot.heic")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := New(Config{}).LocalThumbnail(path)
	if err != nil {
		t.Fatalf("LocalThumbnail: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(th.Data))
	if err != nil || cfg.Width != 24 || cfg.Height != 12 {
		t.Fatalf("thumbnail = %dx%d (%v), want 24x12", cfg.Width, cfg.Height, err)
	}
}

func TestLocalThumbnailUsesTIFFPreview(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 48, 32))
	img.Set(2, 2, color.RGBA{B: 220, A: 255})
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "preview.dng")
	if err := os.WriteFile(path, tiffWithJPEG(enc.Bytes()), 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := New(Config{}).LocalThumbnail(path)
	if err != nil {
		t.Fatalf("LocalThumbnail: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(th.Data))
	if err != nil || cfg.Width != 48 || cfg.Height != 32 {
		t.Fatalf("thumbnail = %dx%d (%v), want 48x32", cfg.Width, cfg.Height, err)
	}
}

func TestLocalThumbnailHonorsEXIFOrientation(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rotated.jpg")
	if err := os.WriteFile(path, jpegWithOrientation(t, 6), 0o644); err != nil {
		t.Fatal(err)
	}
	th, err := New(Config{}).LocalThumbnail(path)
	if err != nil {
		t.Fatalf("LocalThumbnail: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(th.Data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 2 || cfg.Height != 4 {
		t.Fatalf("thumbnail = %dx%d, want 2x4", cfg.Width, cfg.Height)
	}
}

func TestJPEGOrientationReadsEXIFWithoutAllocations(t *testing.T) {
	data := benchmarkEXIFJPEG()
	if got := jpegOrientation(data); got != 6 {
		t.Fatalf("jpegOrientation = %d, want 6", got)
	}
	if allocs := testing.AllocsPerRun(100, func() { jpegOrientation(data) }); allocs != 0 {
		t.Fatalf("jpegOrientation allocations = %v, want 0", allocs)
	}
}

func TestOrientCopiesEveryPixel(t *testing.T) {
	t.Parallel()
	const w, h = 3, 2
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x + 1), G: uint8(y + 1), B: 90, A: 255})
		}
	}
	for orientation := 2; orientation <= 8; orientation++ {
		got, ok := orient(src, orientation).(*image.RGBA)
		if !ok {
			t.Fatalf("orientation %d result type = %T", orientation, got)
		}
		wantW, wantH := w, h
		if orientation >= 5 {
			wantW, wantH = h, w
		}
		if got.Bounds().Dx() != wantW || got.Bounds().Dy() != wantH {
			t.Fatalf("orientation %d dimensions = %dx%d, want %dx%d", orientation, got.Bounds().Dx(), got.Bounds().Dy(), wantW, wantH)
		}
		for y := range h {
			for x := range w {
				nx, ny := orientedCoordinates(x, y, w, h, orientation)
				if got.RGBAAt(nx, ny) != src.RGBAAt(x, y) {
					t.Fatalf("orientation %d pixel (%d,%d) = %v, want %v", orientation, nx, ny, got.RGBAAt(nx, ny), src.RGBAAt(x, y))
				}
			}
		}
	}
}

func TestThumbnailCacheLRUEviction(t *testing.T) {
	t.Parallel()
	var cache thumbnailCache
	key := func(i int) thumbnailKey {
		return thumbnailKey{path: string(rune('a' + i)), size: int64(i), mtime: int64(i)}
	}
	for i := range thumbnailCacheEntries {
		cache.put(key(i), Thumbnail{Data: []byte{byte(i)}})
	}
	first := key(0)
	if _, ok := cache.get(first); !ok {
		t.Fatal("first entry missing before eviction")
	}
	cache.put(key(thumbnailCacheEntries), Thumbnail{Data: []byte{1}})
	if _, ok := cache.get(key(1)); ok {
		t.Fatal("least recently used entry was not evicted")
	}
	if _, ok := cache.get(first); !ok {
		t.Fatal("recently used entry was evicted")
	}
}

func TestThumbnailCacheDeduplicatesInFlight(t *testing.T) {
	t.Parallel()
	var cache thumbnailCache
	key := thumbnailKey{path: "photo.jpg", size: 1, mtime: 1}
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	renderErr := errors.New("render failed")
	render := func() (Thumbnail, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return Thumbnail{Data: []byte{1}}, renderErr
	}
	var wg sync.WaitGroup
	var ready sync.WaitGroup
	begin := make(chan struct{})
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		ready.Add(1)
		go func() {
			defer wg.Done()
			ready.Done()
			<-begin
			_, err := cache.load(key, render)
			errs <- err
		}()
	}
	ready.Wait()
	close(begin)
	<-started
	time.Sleep(10 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, renderErr) {
			t.Fatalf("load error = %v, want %v", err, renderErr)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("render calls = %d, want 1", got)
	}
}

func BenchmarkThumbnailJPEGOrientation(b *testing.B) {
	data := benchmarkEXIFJPEG()
	b.ReportAllocs()
	for b.Loop() {
		if jpegOrientation(data) != 6 {
			b.Fatal("bad orientation")
		}
	}
}

func BenchmarkThumbnailOrient(b *testing.B) {
	src := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for y := range 240 {
		for x := range 320 {
			src.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 99, A: 255})
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = orient(src, 6)
	}
}

func BenchmarkThumbnailRenderJPEG(b *testing.B) {
	path := writeBenchmarkJPEG(b, 1200, 800, "bench.jpg")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := renderThumbnail(path, 320); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkThumbnailEmbeddedScan(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, nil); err != nil {
		b.Fatal(err)
	}
	raw := append(make([]byte, 1<<20), enc.Bytes()...)
	path := filepath.Join(b.TempDir(), "scan.heic")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := renderThumbnail(path, 320); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkThumbnailCacheHot(b *testing.B) {
	path := writeBenchmarkJPEG(b, 320, 240, "hot.jpg")
	eng := New(Config{})
	if _, err := eng.LocalThumbnail(path); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := eng.LocalThumbnail(path); err != nil {
			b.Fatal(err)
		}
	}
}

func orientedCoordinates(x, y, w, h, orientation int) (nx, ny int) {
	switch orientation {
	case 2:
		return w - 1 - x, y
	case 3:
		return w - 1 - x, h - 1 - y
	case 4:
		return x, h - 1 - y
	case 5:
		return y, x
	case 6:
		return h - 1 - y, x
	case 7:
		return h - 1 - y, w - 1 - x
	default:
		return y, w - 1 - x
	}
}

func jpegWithOrientation(t *testing.T, orientation uint16) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	img.Set(0, 0, color.RGBA{R: 250, A: 255})
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	_ = binary.Write(&tiff, binary.BigEndian, uint16(42))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(8))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(1))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(3))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(1))
	_ = binary.Write(&tiff, binary.BigEndian, orientation)
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(0))
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	var out bytes.Buffer
	out.Write(enc.Bytes()[:2])
	out.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, uint16(len(payload)+2))
	out.Write(payload)
	out.Write(enc.Bytes()[2:])
	return out.Bytes()
}

func benchmarkEXIFJPEG() []byte {
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xD8})
	for range 8 {
		payload := make([]byte, 4096)
		b.Write([]byte{0xFF, 0xE2})
		_ = binary.Write(&b, binary.BigEndian, uint16(len(payload)+2))
		b.Write(payload)
	}
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	_ = binary.Write(&tiff, binary.BigEndian, uint16(42))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(8))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(1))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(3))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(1))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(6))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(0))
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	b.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&b, binary.BigEndian, uint16(len(payload)+2))
	b.Write(payload)
	return b.Bytes()
}

func writeBenchmarkJPEG(tb testing.TB, w, h int, name string) string {
	tb.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 80, A: 255})
		}
	}
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, img, &jpeg.Options{Quality: 70}); err != nil {
		tb.Fatal(err)
	}
	path := filepath.Join(tb.TempDir(), name)
	if err := os.WriteFile(path, enc.Bytes(), 0o644); err != nil {
		tb.Fatal(err)
	}
	return path
}

func tiffWithJPEG(preview []byte) []byte {
	const ifd = 8
	jpegAt := ifd + 2 + 2*12 + 4
	var b bytes.Buffer
	b.Write([]byte{'I', 'I', '*', 0})
	_ = binary.Write(&b, binary.LittleEndian, uint32(ifd))
	_ = binary.Write(&b, binary.LittleEndian, uint16(2))
	writeLongTag(&b, 0x0201, uint32(jpegAt))
	writeLongTag(&b, 0x0202, uint32(len(preview)))
	_ = binary.Write(&b, binary.LittleEndian, uint32(0))
	b.Write(preview)
	return b.Bytes()
}

func writeLongTag(b *bytes.Buffer, tag uint16, value uint32) {
	_ = binary.Write(b, binary.LittleEndian, tag)
	_ = binary.Write(b, binary.LittleEndian, uint16(4))
	_ = binary.Write(b, binary.LittleEndian, uint32(1))
	_ = binary.Write(b, binary.LittleEndian, value)
}
