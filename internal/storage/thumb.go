package storage

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"time"

	// 注册解码器。
	_ "image/gif"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"

	"golang.org/x/image/draw"

	"github.com/hetykai/gowebdav/internal/filekind"
)

// Thumbs 图片缩略图生成与磁盘缓存。
type Thumbs struct {
	enabled bool
	cache   string // 缓存目录
	maxPx   int64
	mu      sync.Mutex
}

// NewThumbs 创建缩略图服务。cacheDir 为空则使用系统临时目录。
func NewThumbs(enabled bool, cacheDir string, maxPx int64) (*Thumbs, error) {
	if maxPx <= 0 {
		maxPx = filekind.ThumbnailMaxPixels
	}
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "gowebdav-thumbs")
	}
	if err := os.MkdirAll(cacheDir, 0o750); err != nil {
		return nil, fmt.Errorf("创建缩略图缓存目录失败: %w", err)
	}
	return &Thumbs{enabled: enabled, cache: cacheDir, maxPx: maxPx}, nil
}

// Enabled 报告是否启用。
func (t *Thumbs) Enabled() bool { return t != nil && t.enabled }

// CacheDir 返回缓存目录。
func (t *Thumbs) CacheDir() string { return t.cache }

// ErrNotThumbable 非可缩略类型。
var ErrNotThumbable = errors.New("非可缩略图片类型")

// Get 获取（必要时生成）缩略图。返回 JPEG 字节。
// absPath 为物理路径；size 为期望边长（16..1024，会做钳制）。
func (t *Thumbs) Get(absPath string, size int) ([]byte, error) {
	if !t.enabled {
		return nil, errors.New("缩略图已禁用")
	}
	fi, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, ErrNotThumbable
	}
	kind := filekind.Classify(fi.Name(), fi.Size())
	if !kind.IsThumbable() {
		return nil, ErrNotThumbable
	}
	size = clampInt(size, 16, 1024)

	key := thumbKey(absPath, size, fi)
	cacheFile := filepath.Join(t.cache, key+".jpg")
	if b, err := os.ReadFile(cacheFile); err == nil && len(b) > 0 {
		return b, nil
	}

	img, err := t.decode(absPath, fi)
	if err != nil {
		return nil, err
	}
	out := resizeToFit(img, size)

	// 写缓存（临时文件 + rename，避免并发半截读）
	jb, err := encodeJPEG(out)
	if err != nil {
		return nil, err
	}
	tmp := cacheFile + fmt.Sprintf(".%d.tmp", time.Now().UnixNano())
	if err := os.WriteFile(tmp, jb, 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, cacheFile); err != nil {
		os.Remove(tmp)
		// 缓存失败不影响返回
	}
	return jb, nil
}

// decode 解码前先用 DecodeConfig 检查像素数，防解压炸弹。
func (t *Thumbs) decode(absPath string, fi os.FileInfo) (image.Image, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, fmt.Errorf("无法识别图片: %w", err)
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if pixels <= 0 {
		return nil, errors.New("图片尺寸非法")
	}
	if pixels > t.maxPx {
		return nil, fmt.Errorf("图片过大(%d 像素)，已跳过", pixels)
	}
	// 0 字节/过大文件直接拒
	if fi.Size() > 512<<20 {
		return nil, errors.New("图片文件过大")
	}

	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(f)
	return img, err
}

// resizeToFit 等比缩放到 size×size 的边界内；已小于 size 则原样返回。
func resizeToFit(img image.Image, size int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= size && h <= size {
		return img
	}
	scale := float64(size) / float64(w)
	if hs := float64(size) / float64(h); hs < scale {
		scale = hs
	}
	nw := int(float64(w) * scale)
	nh := int(float64(h) * scale)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	// 白色底：JPEG 无 alpha，透明 PNG 合成到白底
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}

func encodeJPEG(img image.Image) ([]byte, error) {
	w := &bytes.Buffer{}
	if err := jpeg.Encode(w, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

// PNGEncode 编码 PNG（保留透明，给小图标用）。
func PNGEncode(img image.Image) ([]byte, error) {
	w := &bytes.Buffer{}
	if err := png.Encode(w, img); err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

func thumbKey(absPath string, size int, fi os.FileInfo) string {
	h := sha1.New()
	fmt.Fprintf(h, "%s|%d|%d|%d", absPath, size, fi.ModTime().UnixNano(), fi.Size())
	return hex.EncodeToString(h.Sum(nil))[:40]
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
