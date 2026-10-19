// Package filekind 负责 MIME 推断、预览/编辑能力判定与人类可读大小。
//
// 与 Web 管理界面契约（docs/API.md）中的 FileEntry 字段一一对应。
package filekind

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func init() {
	// 容器内 /etc/mime.types 可能不存在或过于精简，这里补齐常见类型。
	extra := map[string]string{
		".md":       "text/markdown; charset=utf-8",
		".markdown": "text/markdown; charset=utf-8",
		".toml":     "application/toml",
		".yaml":     "application/yaml",
		".yml":      "application/yaml",
		".jsonl":    "application/x-ndjson",
		".ts":       "text/typescript",
		".tsx":      "text/tsx",
		".vue":      "text/html",
		".svelte":   "text/plain",
		".ipynb":    "application/x-ipynb+json",
		".woff2":    "font/woff2",
		".zst":      "application/zstd",
		".7z":       "application/x-7z-compressed",
		".rar":      "application/vnd.rar",
		".deb":      "application/vnd.debian.binary-package",
		".apk":      "application/vnd.android.package-archive",
		".dmg":      "application/octet-stream",
		".iso":      "application/x-iso9660-image",
		".torrent":  "application/x-bittorrent",
		".srt":      "application/x-subrip",
		".ass":      "text/x-ssa",
		".vtt":      "text/vtt",
		".cbr":      "application/x-cbr",
		".cbz":      "application/x-cbz",
		".epub":     "application/epub+zip",
		".m3u8":     "application/vnd.apple.mpegurl",
	}
	for ext, typ := range extra {
		_ = mime.AddExtensionType(ext, typ)
	}
}

// 可预览/可编辑的阈值。
const (
	// MaxEditTextBytes 超过此大小的文本不通过 API 下发（契约中的 truncated）。
	MaxEditTextBytes = 2 << 20
	// MaxPreviewTextBytes 与 MaxEditTextBytes 同值，保持契约一致。
	MaxPreviewTextBytes = MaxEditTextBytes
	// ThumbnailMaxPixels 超过此像素数的图片跳过缩略图，避免解压炸弹。
	ThumbnailMaxPixels int64 = 60_000_000
)

var (
	// 图片扩展名 → 是否可直接在浏览器中渲染。
	browserImages = map[string]bool{
		".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
		".bmp": true, ".svg": true, ".ico": true, ".avif": true,
	}
	renderableImages = map[string]bool{
		".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true,
		".bmp": true, ".svg": true, ".ico": true,
	}
	textExts = map[string]bool{
		".txt": true, ".md": true, ".markdown": true, ".log": true, ".csv": true,
		".tsv": true, ".json": true, ".jsonl": true, ".ndjson": true, ".xml": true,
		".html": true, ".htm": true, ".xhtml": true, ".css": true, ".scss": true,
		".less": true, ".js": true, ".mjs": true, ".cjs": true, ".jsx": true,
		".ts": true, ".tsx": true, ".vue": true, ".svelte": true,
		".py": true, ".rb": true, ".go": true, ".rs": true, ".java": true,
		".kt": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true,
		".cs": true, ".php": true, ".pl": true, ".pm": true, ".lua": true,
		".r": true, ".swift": true, ".m": true, ".scala": true, ".groovy": true,
		".sh": true, ".bash": true, ".zsh": true, ".fish": true, ".ps1": true,
		".bat": true, ".cmd": true, ".ini": true, ".cfg": true, ".conf": true,
		".properties": true, ".toml": true, ".yaml": true, ".yml": true,
		".env": true, ".gitignore": true, ".gitattributes": true, ".editorconfig": true,
		".dockerfile": true, ".makefile": true, ".mk": true, ".cmake": true,
		".sql": true, ".tf": true, ".hcl": true, ".vim": true, ".el": true,
		".tex": true, ".bib": true, ".srt": true, ".vtt": true, ".ass": true,
		".svg": true, ".ical": true, ".ics": true, ".patch": true, ".diff": true,
		".asc": true, ".eml": true, ".mbox": true, ".reg": true,
	}
	noPreviewExts = map[string]bool{
		".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true,
		".7z": true, ".rar": true, ".zst": true, ".lz4": true, ".tar": true,
		".iso": true, ".dmg": true, ".exe": true, ".dll": true, ".so": true,
		".dylib": true, ".bin": true, ".dat": true, ".db": true, ".sqlite": true,
		"deb": true,
	}
	archiveExts = map[string]bool{
		".zip": true, ".tar": true, ".gz": true, ".tgz": true, ".bz2": true,
		".xz": true, ".7z": true, ".rar": true, ".zst": true,
	}
	videoExts = map[string]bool{
		".mp4": true, ".m4v": true, ".mkv": true, ".webm": true, ".avi": true,
		".mov": true, ".flv": true, ".wmv": true, ".ts": true, ".mpg": true,
		".mpeg": true, ".3gp": true,
	}
	audioExts = map[string]bool{
		".mp3": true, ".m4a": true, ".aac": true, ".ogg": true, ".oga": true,
		".opus": true, ".wav": true, ".flac": true, ".aiff": true, ".wma": true,
		".mid": true, ".midi": true,
	}
	sheetExts   = map[string]bool{".xlsx": true, ".xls": true, ".ods": true, ".xlsm": true, ".csv": true, ".tsv": true}
	docExts     = map[string]bool{".doc": true, ".docx": true, ".odt": true, ".rtf": true, ".pages": true}
	presentExts = map[string]bool{".ppt": true, ".pptx": true, ".odp": true, ".key": true}
)

// Kind 文件大类。
type Kind string

// 大类常量。
const (
	KindDir     Kind = "dir"
	KindImage   Kind = "image"
	KindVideo   Kind = "video"
	KindAudio   Kind = "audio"
	KindText    Kind = "text"
	KindPDF     Kind = "pdf"
	KindArchive Kind = "archive"
	KindDoc     Kind = "document"
	KindSheet   Kind = "spreadsheet"
	KindPresent Kind = "presentation"
	KindOther   Kind = "other"
)

// Info 是判定结果。
type Info struct {
	MIME       string `json:"mime"`
	Ext        string `json:"ext"`
	Kind       Kind   `json:"kind"`
	IsImage    bool   `json:"isImage"`
	IsText     bool   `json:"isText"`
	IsPDF      bool   `json:"isPdf"`
	IsVideo    bool   `json:"isVideo"`
	IsAudio    bool   `json:"isAudio"`
	IsArchive  bool   `json:"isArchive"`
	CanPreview bool   `json:"canPreview"`
	CanEdit    bool   `json:"canEdit"`
}

// Classify 根据文件名与大小判定类型。size<0 表示未知。
func Classify(name string, size int64) Info {
	ext := strings.ToLower(filepath.Ext(name))
	base := strings.ToLower(filepath.Base(name))
	if ext == "" {
		switch base {
		case "dockerfile", "makefile", "readme", "license", "changelog",
			"contributing", "gemfile", "rakefile", "procfile", "cmakelists.txt",
			".gitignore", ".gitattributes", ".editorconfig", ".env":
			ext = "." + strings.TrimPrefix(base, ".")
		}
	}

	info := Info{Ext: ext, Kind: KindOther}
	// ".ts" 有歧义：TypeScript 源码 或 MPEG-TS 视频。以 1MB 为界区分。
	videoTS := ext == ".ts" && size >= 1<<20
	info.MIME = mime.TypeByExtension(ext)
	if info.MIME == "" {
		if textExts[ext] || textExts["."+base] {
			info.MIME = "text/plain; charset=utf-8"
		} else {
			info.MIME = "application/octet-stream"
		}
	}

	switch {
	case browserImages[ext]:
		info.Kind = KindImage
		info.IsImage = true
	case ext == ".pdf" || strings.HasPrefix(info.MIME, "application/pdf"):
		info.Kind = KindPDF
		info.IsPDF = true
	case videoExts[ext] || videoTS || strings.HasPrefix(info.MIME, "video/"):
		info.Kind = KindVideo
		info.IsVideo = true
	case audioExts[ext] || strings.HasPrefix(info.MIME, "audio/"):
		info.Kind = KindAudio
		info.IsAudio = true
	case sheetExts[ext]:
		info.Kind = KindSheet
	case presentExts[ext]:
		info.Kind = KindPresent
	case docExts[ext]:
		info.Kind = KindDoc
	case archiveExts[ext]:
		info.Kind = KindArchive
		info.IsArchive = true
		// 其余 noPreviewExts（.bin/.db/.iso…）不预览但保留 Kind=other
	}

	// 文本判定：显式扩展名，或 MIME 以 text/ 开头（.ts 视频除外）
	if (textExts[ext] || strings.HasPrefix(info.MIME, "text/")) && !videoTS {
		info.IsText = true
		if info.Kind == KindOther {
			info.Kind = KindText
		}
	}

	info.CanPreview = info.IsImage || info.IsPDF || info.IsText ||
		info.IsVideo || info.IsAudio
	info.CanEdit = info.IsText && (size <= 0 || size <= MaxEditTextBytes)

	return info
}

// IsThumbable 报告该图片是否应当生成缩略图。
func (i Info) IsThumbable() bool {
	switch i.Ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp", ".webp":
		return true
	}
	return false
}

// IsBinary 通过首块字节启发式判断是否二进制。
func IsBinary(head []byte) bool {
	if len(head) == 0 {
		return false
	}
	// BOM / 常见文本头
	if len(head) >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF {
		return false
	}
	var nonPrintable, nul int
	for _, b := range head {
		switch {
		case b == 0:
			nul++
		case b == '\t' || b == '\n' || b == '\r' || b >= 0x20 && b <= 0x7e:
		case b >= 0x80:
			// UTF-8 多字节
		default:
			nonPrintable++
		}
	}
	if nul > 0 {
		return true
	}
	return nonPrintable*10 > len(head)
}

// SniffMIME 读取文件头部推断真实 MIME，失败时回落到按扩展名推断。
func SniffMIME(path string, name string) string {
	f, err := os.Open(path)
	if err != nil {
		return mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, err := f.Read(buf)
	if err != nil || n == 0 {
		return "application/octet-stream"
	}
	return http.DetectContentType(buf[:n])
}

// HumanSize 把字节数格式化为人类可读（与契约中的展示一致）。
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	suffix := []string{"KB", "MB", "GB", "TB", "PB", "EB"}[exp]
	f := float64(n) / float64(div)
	prec := 1
	if f >= 100 {
		prec = 0
	}
	return strconv.FormatFloat(f, 'f', prec, 64) + " " + suffix
}
