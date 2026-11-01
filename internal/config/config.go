// Package config 负责加载 goWebDav 的运行配置。
//
// 优先级（高 → 低）：命令行参数 > 环境变量 > JSON 配置文件 > 默认值。
// 命令行与原版 hetykai/goWebDav 保持兼容（-dir/-http/-user/-password/-read-only），
// 旧 HTTPS 参数仍被接受但会被忽略并打印告警。
package config

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Version 是本项目版本号。
//
// 必须是 var 而非 const：const 无法被链接器改写，release 流水线用
//
//	go build -ldflags "-X github.com/db-one/gowebdav/internal/config.Version=v2.0.0"
//
// 把 git tag 注入进来。注入失败时保持下面的默认值，不会导致构建失败。
var Version = "2.0.0"

// Config 是解析完成后的最终配置。
type Config struct {
	// 存储
	Root           string // WebDAV 根目录（绝对路径）
	Addr           string // 监听地址，例如 ":80"
	BasePath       string // URL 前缀，默认 "/"
	ReadOnly       bool   // 只读模式

	// 认证（单一凭据，不做多用户/权限）
	User           string        // WebDAV Basic 用户名
	Password       string        // 明文密码
	PasswordBcrypt string        // bcrypt 哈希，优先于明文
	SessionTTL     time.Duration // 管理界面登录有效期
	AllowAnonUI    bool          // 无密码时也允许打开管理界面

	// 管理界面
	UIEnabled     bool
	MaxUploadSize int64 // 单文件上限（字节），<=0 表示不限制
	Thumbnails    bool
	ThumbCacheDir string

	// 回收站
	TrashEnabled bool
	TrashDirName string        // 位于 Root 下的目录名
	TrashKeepFor time.Duration // 保留时长

	// 搜索与统计
	SearchLimit  int
	WalkMaxFiles int

	// 日志
	LogLevel  string // debug | info | warn | error
	LogFormat string // text | json
	LogFile   string // 审计日志（JSON Lines），空则不落盘
	LogRing   int    // 内存环形缓冲条数

	// 其它
	TrustedProxy bool
	WriteTimeout time.Duration
	ConfigFile   string

	// 分享下载令牌
	ShareTTL time.Duration // 分享链接有效期，默认 1 小时

	// DeprecatedHTTPS 为 true 时表示用户传入了旧版 HTTPS 参数。
	DeprecatedHTTPS bool

	// 未解析前的开关字符串
	uiSwitch, trashSwitch, thumbSwitch string
}

// fileConfig 对应 JSON 配置文件；全部用指针以区分「未设置」。
type fileConfig struct {
	Dir            *string `json:"dir"`
	HTTP           *string `json:"http"`
	BasePath       *string `json:"base_path"`
	User           *string `json:"user"`
	Password       *string `json:"password"`
	PasswordBcrypt *string `json:"password_bcrypt"`
	ReadOnly       *bool   `json:"readonly"`
	

	UI            *string `json:"ui"` // auto|on|off
	AllowAnonUI   *bool   `json:"allow_anonymous_ui"`
	MaxUploadMB   *int64  `json:"max_upload_mb"`
	Thumbnails    *string `json:"thumbnails"` // on|off
	ThumbCacheDir *string `json:"thumb_cache_dir"`
	SessionHours  *int    `json:"session_hours"`

	Trash          *string `json:"trash"` // on|off
	TrashDirName   *string `json:"trash_dir_name"`
	TrashKeepHours *int    `json:"trash_keep_hours"`

	SearchLimit  *int `json:"search_limit"`
	WalkMaxFiles *int `json:"walk_max_files"`

	LogLevel  *string `json:"log_level"`
	LogFormat *string `json:"log_format"`
	LogFile   *string `json:"log_file"`
	LogRing   *int    `json:"log_ring_size"`

	TrustedProxy    *bool `json:"trusted_proxy"`
	WriteTimeoutSec *int  `json:"write_timeout_seconds"`

	HTTPSMode *bool   `json:"https_mode"` // 已废弃
	CertFile  *string `json:"https_cert_file"`
	KeyFile   *string `json:"https_key_file"`
}

// Parse 解析命令行、配置文件与环境变量。
func Parse(args []string) (*Config, error) {
	fs := flag.NewFlagSet("goWebDav", flag.ContinueOnError)
	fs.Usage = func() { printUsage(fs.Output()) }

	var (
		fDir      = fs.String("dir", "", "WebDAV 根目录（绝对路径）")
		fHTTP     = fs.String("http", "", "监听地址（默认 :80）")
		fBase     = fs.String("base-path", "", "URL 路径前缀（默认 /）")
		fUser     = fs.String("user", "", "WebDAV Basic 用户名")
		fPass     = fs.String("password", "", "密码（同时用于管理界面登录）")
		fBcrypt   = fs.String("password-bcrypt", "", "密码的 bcrypt 哈希（优先于 -password）")
		fRO       = fs.Bool("read-only", false, "只读模式")
		fUI       = fs.String("ui", "", "管理界面 auto|on|off（默认 auto）")
		fAnon     = fs.Bool("allow-anonymous-ui", false, "无密码时也允许打开管理界面（不安全）")
		fUpload   = fs.Int64("max-upload-mb", 0, "单文件上传上限(MB)，<=0 不限制")
		fThumb    = fs.String("thumbnails", "", "缩略图 on|off（默认 on）")
		fThumbDir = fs.String("thumb-cache-dir", "", "缩略图缓存目录")
		fSess     = fs.Int("session-hours", 0, "登录有效期(小时)，默认 168")
		fTrash    = fs.String("trash", "", "回收站 on|off（默认 on）")
		fTrashDir = fs.String("trash-dir", "", "回收站目录名（默认 .gowebdav_trash）")
		fTrashKp  = fs.Int("trash-keep-hours", 0, "回收站保留小时数，默认 720")
		fSrch     = fs.Int("search-limit", 0, "搜索结果上限，默认 2000")
		fWalk     = fs.Int("walk-max-files", 0, "统计快照最多遍历的文件数，默认 500000")
		fLL       = fs.String("log-level", "", "日志级别 debug|info|warn|error")
		fLF       = fs.String("log-format", "", "日志格式 text|json")
		fLFile    = fs.String("log-file", "", "审计日志文件路径（JSON Lines）")
		fLRing    = fs.Int("log-ring", 0, "内存日志条数，默认 5000")
		fProxy    = fs.Bool("trusted-proxy", false, "信任 X-Forwarded-For")
		fTimeout  = fs.Int("write-timeout-seconds", 3600, "写超时(秒)，默认 3600（60 分钟），0 表示不限制")
		fConfig   = fs.String("config", "", "JSON 配置文件路径")
		fVer      = fs.Bool("version", false, "打印版本信息后退出")

		// 兼容旧参数：接受但忽略
		fHTTPS = fs.Bool("https-mode", false, "[已废弃并被忽略] 本项目不再提供 HTTPS/TLS")
		fCert  = fs.String("https-cert-file", "cert.pem", "[已废弃并被忽略]")
		fKey   = fs.String("https-key-file", "key.pem", "[已废弃并被忽略]")
	)
	_ = fCert
	_ = fKey

	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	c := &Config{}
	c.setDefaults()

	if *fVer {
		return c, ErrPrintVersion
	}

	// 1) 配置文件
	cfgPath := *fConfig
	if cfgPath == "" {
		cfgPath = os.Getenv("GOWEBDAV_CONFIG")
	}
	if cfgPath != "" {
		if err := c.applyFile(cfgPath); err != nil {
			return nil, err
		}
		c.ConfigFile = cfgPath
	}

	// 2) 环境变量
	c.applyEnv()

	// 3) 命令行
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "dir":
			c.Root = *fDir
		case "http":
			c.Addr = *fHTTP
		case "base-path":
			c.BasePath = *fBase
		case "user":
			c.User = *fUser
		case "password":
			c.Password = *fPass
		case "password-bcrypt":
			c.PasswordBcrypt = *fBcrypt
		case "read-only":
			c.ReadOnly = *fRO
		case "ui":
			c.uiSwitch = *fUI
		case "allow-anonymous-ui":
			c.AllowAnonUI = *fAnon
		case "max-upload-mb":
			c.MaxUploadSize = *fUpload * 1024 * 1024
		case "thumbnails":
			c.thumbSwitch = *fThumb
		case "thumb-cache-dir":
			c.ThumbCacheDir = *fThumbDir
		case "session-hours":
			c.SessionTTL = time.Duration(*fSess) * time.Hour
		case "trash":
			c.trashSwitch = *fTrash
		case "trash-dir":
			c.TrashDirName = *fTrashDir
		case "trash-keep-hours":
			c.TrashKeepFor = time.Duration(*fTrashKp) * time.Hour
		case "search-limit":
			c.SearchLimit = *fSrch
		case "walk-max-files":
			c.WalkMaxFiles = *fWalk
		case "log-level":
			c.LogLevel = *fLL
		case "log-format":
			c.LogFormat = *fLF
		case "log-file":
			c.LogFile = *fLFile
		case "log-ring":
			c.LogRing = *fLRing
		case "trusted-proxy":
			c.TrustedProxy = *fProxy
		case "write-timeout-seconds":
			c.WriteTimeout = time.Duration(*fTimeout) * time.Second
		case "https-mode":
			c.DeprecatedHTTPS = *fHTTPS
		}
	})
	if *fHTTPS {
		c.DeprecatedHTTPS = true
	}

	if err := c.normalize(); err != nil {
		return nil, err
	}
	return c, nil
}

// ErrPrintVersion 表示用户请求打印版本。
var ErrPrintVersion = fmt.Errorf("--version")

func (c *Config) setDefaults() {
	*c = Config{
		Addr:          ":80",
		BasePath:      "/",
		SessionTTL:    168 * time.Hour,
		TrashDirName:  ".gowebdav_trash",
		TrashKeepFor:  30 * 24 * time.Hour,
		SearchLimit:   2000,
		WalkMaxFiles:  500000,
		LogLevel:      "info",
		LogFormat:     "text",
		LogRing:       5000,
		MaxUploadSize: 0,
		ShareTTL:      time.Hour, // 分享链接默认 1 小时有效
		uiSwitch:      "auto",
		trashSwitch:   "on",
		thumbSwitch:   "on",
	}
}

func (c *Config) applyFile(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}
	var fc fileConfig
	if err := json.Unmarshal(b, &fc); err != nil {
		return fmt.Errorf("解析配置文件 %s 失败: %w", path, err)
	}

	set := func(p *string, t *string) {
		if p != nil && *p != "" {
			*t = *p
		}
	}
	setb := func(p *bool, t *bool) {
		if p != nil {
			*t = *p
		}
	}

	set(fc.Dir, &c.Root)
	set(fc.HTTP, &c.Addr)
	set(fc.BasePath, &c.BasePath)
	set(fc.User, &c.User)
	set(fc.Password, &c.Password)
	set(fc.PasswordBcrypt, &c.PasswordBcrypt)
	set(fc.TrashDirName, &c.TrashDirName)
	set(fc.ThumbCacheDir, &c.ThumbCacheDir)
	set(fc.LogLevel, &c.LogLevel)
	set(fc.LogFormat, &c.LogFormat)
	set(fc.LogFile, &c.LogFile)
	set(fc.UI, &c.uiSwitch)
	set(fc.Trash, &c.trashSwitch)
	set(fc.Thumbnails, &c.thumbSwitch)
	setb(fc.ReadOnly, &c.ReadOnly)
	setb(fc.AllowAnonUI, &c.AllowAnonUI)
	setb(fc.TrustedProxy, &c.TrustedProxy)
	setb(fc.HTTPSMode, &c.DeprecatedHTTPS)
	if fc.SessionHours != nil && *fc.SessionHours > 0 {
		c.SessionTTL = time.Duration(*fc.SessionHours) * time.Hour
	}
	if fc.TrashKeepHours != nil && *fc.TrashKeepHours > 0 {
		c.TrashKeepFor = time.Duration(*fc.TrashKeepHours) * time.Hour
	}
	if fc.MaxUploadMB != nil {
		c.MaxUploadSize = *fc.MaxUploadMB * 1024 * 1024
	}
	if fc.LogRing != nil && *fc.LogRing > 0 {
		c.LogRing = *fc.LogRing
	}
	if fc.WalkMaxFiles != nil && *fc.WalkMaxFiles > 0 {
		c.WalkMaxFiles = *fc.WalkMaxFiles
	}
	if fc.SearchLimit != nil && *fc.SearchLimit > 0 {
		c.SearchLimit = *fc.SearchLimit
	}
	if fc.WriteTimeoutSec != nil && *fc.WriteTimeoutSec > 0 {
		c.WriteTimeout = time.Duration(*fc.WriteTimeoutSec) * time.Second
	}
	return nil
}

func (c *Config) applyEnv() {
	envSet := func(keys []string, target *string) {
		for _, k := range keys {
			if v := os.Getenv(k); v != "" {
				*target = v
				return
			}
		}
	}
	envBool := func(key string, target *bool) {
		if v := os.Getenv(key); v != "" {
			*target = parseBool(v)
		}
	}
	envInt := func(key string, fn func(int64)) {
		if v := os.Getenv(key); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				fn(n)
			}
		}
	}

	envSet([]string{"GOWEBDAV_DIR", "WEBDAV_DIR"}, &c.Root)
	if c.Root == "" {
		// 兼容某些镜像使用 GOWEBDAV_ROOT / ROOT
		envSet([]string{"GOWEBDAV_ROOT"}, &c.Root)
	}
	envSet([]string{"GOWEBDAV_HTTP"}, &c.Addr)
	if v := os.Getenv("PORT"); v != "" && os.Getenv("GOWEBDAV_HTTP") == "" {
		c.Addr = ":" + v
	}
	envSet([]string{"GOWEBDAV_USER"}, &c.User)
	envSet([]string{"GOWEBDAV_PASSWORD"}, &c.Password)
	envSet([]string{"GOWEBDAV_PASSWORD_BCRYPT"}, &c.PasswordBcrypt)
	envSet([]string{"GOWEBDAV_BASE_PATH"}, &c.BasePath)
	envSet([]string{"GOWEBDAV_UI"}, &c.uiSwitch)
	envSet([]string{"GOWEBDAV_TRASH"}, &c.trashSwitch)
	envSet([]string{"GOWEBDAV_THUMBNAILS", "GOWEBDAV_THUMBS"}, &c.thumbSwitch)
	envSet([]string{"GOWEBDAV_TRASH_DIR"}, &c.TrashDirName)
	envSet([]string{"GOWEBDAV_THUMB_CACHE_DIR"}, &c.ThumbCacheDir)
	envSet([]string{"GOWEBDAV_LOG_LEVEL"}, &c.LogLevel)
	envSet([]string{"GOWEBDAV_LOG_FORMAT"}, &c.LogFormat)
	envSet([]string{"GOWEBDAV_LOG_FILE"}, &c.LogFile)

	envBool("GOWEBDAV_READONLY", &c.ReadOnly)
	envBool("GOWEBDAV_TRUSTED_PROXY", &c.TrustedProxy)
	envBool("GOWEBDAV_ALLOW_ANON_UI", &c.AllowAnonUI)

	envInt("GOWEBDAV_MAX_UPLOAD_MB", func(n int64) { c.MaxUploadSize = n * 1024 * 1024 })
	envInt("GOWEBDAV_SESSION_HOURS", func(n int64) { c.SessionTTL = time.Duration(n) * time.Hour })
	envInt("GOWEBDAV_TRASH_KEEP_HOURS", func(n int64) { c.TrashKeepFor = time.Duration(n) * time.Hour })
	envInt("GOWEBDAV_SEARCH_LIMIT", func(n int64) { c.SearchLimit = int(n) })
	envInt("GOWEBDAV_LOG_RING", func(n int64) { c.LogRing = int(n) })
	envInt("GOWEBDAV_WRITE_TIMEOUT_SECONDS", func(n int64) { c.WriteTimeout = time.Duration(n) * time.Second })
	envInt("GOWEBDAV_SHARE_HOURS", func(n int64) { c.ShareTTL = time.Duration(n) * time.Hour })
}

// normalize 归一化并校验。
func (c *Config) normalize() error {
	c.UIEnabled = switchOn(c.uiSwitch, true)
	if c.uiSwitch == "off" {
		c.UIEnabled = false
	} else if c.uiSwitch == "auto" {
		// auto：无密码时不开放管理界面，避免把整个网盘裸奔暴露
		c.UIEnabled = c.AuthEnabled() || c.AllowAnonUI
	}
	c.TrashEnabled = switchOn(c.trashSwitch, true)
	c.Thumbnails = switchOn(c.thumbSwitch, true)

	if c.Root == "" {
		return fmt.Errorf("必须指定 WebDAV 根目录：-dir /path 或环境变量 GOWEBDAV_DIR")
	}
	abs, err := filepath.Abs(c.Root)
	if err != nil {
		return fmt.Errorf("根目录解析失败: %w", err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("根目录不存在: %s（%v）", abs, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("根目录不是目录: %s", abs)
	}
	c.Root = filepath.Clean(abs)

	if c.TrashDirName == "" {
		c.TrashDirName = ".gowebdav_trash"
	}
	if strings.ContainsAny(c.TrashDirName, `/\`) || c.TrashDirName == "." || c.TrashDirName == ".." {
		return fmt.Errorf("回收站目录名不能包含路径分隔符: %q", c.TrashDirName)
	}

	if !strings.HasPrefix(c.BasePath, "/") {
		c.BasePath = "/" + c.BasePath
	}
	c.BasePath = strings.TrimRight(c.BasePath, "/")
	if c.BasePath == "" {
		c.BasePath = "/"
	}

	c.LogLevel = strings.ToLower(c.LogLevel)
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("无效日志级别 %q（可选 debug|info|warn|error）", c.LogLevel)
	}
	c.LogFormat = strings.ToLower(c.LogFormat)
	switch c.LogFormat {
	case "text", "json":
	default:
		return fmt.Errorf("无效日志格式 %q（可选 text|json）", c.LogFormat)
	}

	if c.SearchLimit < 1 {
		c.SearchLimit = 2000
	}
	if c.SearchLimit > 20000 {
		c.SearchLimit = 20000
	}
	if c.WalkMaxFiles < 1 {
		c.WalkMaxFiles = 500000
	}
	if c.LogRing < 100 {
		c.LogRing = 100
	}
	if c.LogRing > 100000 {
		c.LogRing = 100000
	}
	if c.Addr == "" {
		c.Addr = ":80"
	}
	if c.SessionTTL <= 0 {
		c.SessionTTL = 168 * time.Hour
	}
	if c.TrashKeepFor <= 0 {
		c.TrashKeepFor = 30 * 24 * time.Hour
	}
	return nil
}

// AuthEnabled 报告是否启用认证。与原版一致：需要密码才启用。
func (c *Config) AuthEnabled() bool {
	return c.Password != "" || c.PasswordBcrypt != ""
}

// HasBcrypt 报告是否使用 bcrypt 哈希存密码。
func (c *Config) HasBcrypt() bool { return c.PasswordBcrypt != "" }

func printUsage(w io.Writer) {
	fmt.Fprint(w, `goWebDav 2.0 —— 带 Web 管理界面的 WebDAV 服务器

用法: goWebDav [参数]

必填:
  -dir string           WebDAV 根目录（绝对路径）

监听:
  -http string          监听地址，默认 ":80"
  -base-path string     URL 前缀，默认 "/"
  -write-timeout-seconds n  写超时，默认 3600（60 分钟），0 表示不限制
  -trusted-proxy        信任 X-Forwarded-For 取真实客户端 IP

认证（单一凭据，不做多用户与权限）:
  -user string          WebDAV Basic 用户名
  -password string      密码（同时用于管理界面登录）
  -password-bcrypt s    密码的 bcrypt 哈希（优先于 -password）
  -allow-anonymous-ui   未设密码时也允许打开管理界面（不安全）

管理界面:
  -ui auto|on|off       默认 auto（配置了密码即启用）
  -max-upload-mb n      单文件上传上限，默认 0（不限制）
  -thumbnails on|off    图片缩略图，默认 on
  -thumb-cache-dir s    缩略图缓存目录
  -session-hours n      登录有效期，默认 168

回收站:
  -trash on|off         默认 on
  -trash-dir string     回收站目录名，默认 .gowebdav_trash
  -trash-keep-hours n   保留时长，默认 720（30 天）

日志:
  -log-level string     debug|info|warn|error，默认 info
  -log-format string    text|json，默认 text
  -log-file string      审计日志（JSON Lines），默认不落盘
  -log-ring n           内存日志条数，默认 5000

搜索 / 统计:
  -search-limit n       搜索结果上限，默认 2000
  -walk-max-files n     统计快照最多遍历文件数，默认 500000

其它:
  -read-only            只读模式
  -config string        JSON 配置文件
  -version              打印版本

已废弃（接受但忽略，仅为兼容旧 docker run 命令）:
  -https-mode -https-cert-file -https-key-file

环境变量: GOWEBDAV_DIR GOWEBDAV_HTTP GOWEBDAV_USER GOWEBDAV_PASSWORD
  GOWEBDAV_PASSWORD_BCRYPT GOWEBDAV_READONLY GOWEBDAV_UI GOWEBDAV_TRASH
  GOWEBDAV_LOG_LEVEL GOWEBDAV_LOG_FILE GOWEBDAV_MAX_UPLOAD_MB GOWEBDAV_CONFIG
  GOWEBDAV_WRITE_TIMEOUT_SECONDS ...

示例:
  goWebDav -dir /data -http :80 -user admin -password secret
  goWebDav -config /etc/gowebdav/config.json

Web 管理界面: 用浏览器直接访问本服务地址（与 WebDAV 同一端口，自动区分）
`)
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "y", "on", "t":
		return true
	}
	return false
}

func switchOn(v string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return def
	case "1", "true", "yes", "y", "on", "t", "auto":
		return true
	case "0", "false", "no", "n", "off", "f":
		return false
	}
	return def
}
