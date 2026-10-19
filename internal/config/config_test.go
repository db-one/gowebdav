package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withRoot 在临时目录上生成必要的环境与参数。
func withRoot(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func TestParseRequiredDir(t *testing.T) {
	if _, err := Parse([]string{}); err == nil {
		t.Fatal("缺 -dir 应报错")
	} else if !strings.Contains(err.Error(), "根目录") {
		t.Errorf("错误信息应提示根目录: %v", err)
	}
}

func TestParseLegacyFlags(t *testing.T) {
	root := withRoot(t)
	cfg, err := Parse([]string{
		"-dir", root,
		"-http", ":8080",
		"-user", "someone",
		"-password", "pw123",
		"-read-only",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Addr != ":8080" || cfg.User != "someone" || cfg.Password != "pw123" || !cfg.ReadOnly {
		t.Errorf("旧参数未生效: %+v", cfg)
	}
	if !cfg.AuthEnabled() {
		t.Error("配置密码后应启用认证")
	}
	// 默认值
	if !cfg.TrashEnabled || cfg.TrashDirName != ".gowebdav_trash" {
		t.Errorf("回收站默认值错误: %v %s", cfg.TrashEnabled, cfg.TrashDirName)
	}
	if cfg.TrashKeepFor != 720*time.Hour {
		t.Errorf("TrashKeepFor = %v, want 720h", cfg.TrashKeepFor)
	}
	if cfg.LogLevel != "info" || cfg.LogFormat != "text" || cfg.LogRing != 5000 {
		t.Errorf("日志默认值错误: %s %s %d", cfg.LogLevel, cfg.LogFormat, cfg.LogRing)
	}
	if cfg.SearchLimit != 2000 || cfg.SessionTTL != 168*time.Hour {
		t.Errorf("默认值错误: search=%d sess=%v", cfg.SearchLimit, cfg.SessionTTL)
	}
}

func TestParseDeprecatedHTTPSAccepted(t *testing.T) {
	root := withRoot(t)
	cfg, err := Parse([]string{"-dir", root, "-https-mode", "-https-cert-file", "c.pem"})
	if err != nil {
		t.Fatalf("旧 HTTPS 参数应被接受: %v", err)
	}
	if !cfg.DeprecatedHTTPS {
		t.Error("应标记 DeprecatedHTTPS 以告警")
	}
}

func TestEnvOverrides(t *testing.T) {
	root := withRoot(t)
	t.Setenv("GOWEBDAV_DIR", root)
	t.Setenv("GOWEBDAV_HTTP", ":9090")
	t.Setenv("GOWEBDAV_PASSWORD", "envpass")
	t.Setenv("GOWEBDAV_READONLY", "true")
	t.Setenv("GOWEBDAV_MAX_UPLOAD_MB", "17")
	t.Setenv("GOWEBDAV_LOG_LEVEL", "DEBUG")

	cfg, err := Parse(nil)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Addr != ":9090" || cfg.Password != "envpass" || !cfg.ReadOnly {
		t.Errorf("环境变量未生效: %+v", cfg)
	}
	if cfg.MaxUploadSize != 17<<20 {
		t.Errorf("MaxUploadSize = %d", cfg.MaxUploadSize)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %s", cfg.LogLevel)
	}
}

func TestFlagBeatsEnv(t *testing.T) {
	root := withRoot(t)
	other := withRoot(t)
	t.Setenv("GOWEBDAV_DIR", root)
	t.Setenv("GOWEBDAV_HTTP", ":9090")

	cfg, err := Parse([]string{"-dir", other, "-http", ":7070"})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Root != filepath.Clean(other) {
		t.Errorf("命令行应覆盖环境变量: got %s want %s", cfg.Root, other)
	}
	if cfg.Addr != ":7070" {
		t.Errorf("Addr = %s", cfg.Addr)
	}
}

func TestConfigFile(t *testing.T) {
	root := withRoot(t)
	dir := withRoot(t)
	p := filepath.Join(dir, "config.json")
	body := `{
		"dir": "` + root + `",
		"http": ":6060",
		"password": "filepass",
		"readonly": true,
		"trash": "off",
		"max_upload_mb": 5,
		"session_hours": 12,
		"trash_keep_hours": 48,
		"log_level": "warn",
		"https_mode": true
	}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse([]string{"-config", p})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Addr != ":6060" || cfg.Password != "filepass" || !cfg.ReadOnly {
		t.Errorf("配置文件字段错误: %+v", cfg)
	}
	if cfg.TrashEnabled {
		t.Error(`trash:"off" 应禁用`)
	}
	if cfg.MaxUploadSize != 5<<20 {
		t.Errorf("max_upload_mb 未生效: %d", cfg.MaxUploadSize)
	}
	if cfg.SessionTTL != 12*time.Hour || cfg.TrashKeepFor != 48*time.Hour {
		t.Errorf("时长字段错误: %v %v", cfg.SessionTTL, cfg.TrashKeepFor)
	}
	if cfg.LogLevel != "warn" {
		t.Errorf("log_level = %s", cfg.LogLevel)
	}
	if !cfg.DeprecatedHTTPS {
		t.Error("配置文件 https_mode 应被接受")
	}
	// 命令行仍可覆盖配置文件
	cfg2, err := Parse([]string{"-config", p, "-http", ":5050"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Addr != ":5050" {
		t.Error("命令行应覆盖配置文件")
	}
}

func TestInvalidValues(t *testing.T) {
	root := withRoot(t)
	if _, err := Parse([]string{"-dir", root, "-log-level", "loud"}); err == nil {
		t.Error("非法日志级别应报错")
	}
	if _, err := Parse([]string{"-dir", root, "-log-format", "xml"}); err == nil {
		t.Error("非法日志格式应报错")
	}
	if _, err := Parse([]string{"-dir", root, "-trash-dir", "../escape"}); err == nil {
		t.Error("非法回收站目录名应报错")
	}
	if _, err := Parse([]string{"-dir", filepath.Join(root, "nope")}); err == nil {
		t.Error("不存在的根目录应报错")
	}
}

func TestUIModeAuto(t *testing.T) {
	root := withRoot(t)

	// 无密码 + auto → UI 关闭
	cfg, err := Parse([]string{"-dir", root})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UIEnabled {
		t.Error("auto 且无密码时 UI 应关闭")
	}

	// 无密码 + on → UI 开启（匿名）
	cfg, _ = Parse([]string{"-dir", root, "-ui", "on"})
	if !cfg.UIEnabled {
		t.Error("-ui on 应强制开启")
	}

	// 有密码 + auto → UI 开启
	cfg, _ = Parse([]string{"-dir", root, "-password", "x"})
	if !cfg.UIEnabled {
		t.Error("有密码时 auto 应开启 UI")
	}

	// off → 永远关闭
	cfg, _ = Parse([]string{"-dir", root, "-password", "x", "-ui", "off"})
	if cfg.UIEnabled {
		t.Error("-ui off 应关闭")
	}
}

func TestVersionFlag(t *testing.T) {
	if _, err := Parse([]string{"-version"}); err != ErrPrintVersion {
		t.Errorf("-version 应返回 ErrPrintVersion，得到 %v", err)
	}
}

func TestBasePathNormalize(t *testing.T) {
	root := withRoot(t)
	cfg, err := Parse([]string{"-dir", root, "-base-path", "dav/"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BasePath != "/dav" {
		t.Errorf("BasePath = %q, want /dav", cfg.BasePath)
	}
}
