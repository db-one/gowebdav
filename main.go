// goWebDav 2.0 —— 带 Web 管理界面的 WebDAV 服务器。
//
// 单一静态二进制：WebDAV 服务、Web 文件管理、回收站、日志、搜索均内嵌其中。
// 兼容原版 hetykai/goWebDav 的命令行参数，可直接替换旧镜像。
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hetykai/gowebdav/internal/config"
	"github.com/hetykai/gowebdav/internal/logging"
	"github.com/hetykai/gowebdav/internal/server"
	// 仅为副作用导入：内嵌 IANA 时区库，使 TZ=Asia/Shanghai 在
	// 未安装 tzdata 的极简镜像里也能正确生效（详见包注释）。
	_ "github.com/hetykai/gowebdav/internal/tzdata"
)

func main() {
	cfg, err := config.Parse(os.Args[1:])
	if err != nil {
		if errors.Is(err, config.ErrPrintVersion) {
			fmt.Printf("goWebDav %s\n", config.Version)
			return
		}
		fmt.Fprintf(os.Stderr, "参数错误: %v\n", err)
		os.Exit(2)
	}

	logger := logging.New(cfg.LogRing, logging.ParseLevel(cfg.LogLevel), cfg.LogFormat)
	if cfg.LogFile != "" {
		if err := logger.EnableAuditFile(cfg.LogFile); err != nil {
			fmt.Fprintf(os.Stderr, "无法打开审计日志 %s: %v\n", cfg.LogFile, err)
			os.Exit(1)
		}
		defer logger.Close()
	}

	if cfg.DeprecatedHTTPS {
		logger.Warnf("已忽略旧版 HTTPS 参数：本项目不提供 TLS，请在反向代理层终结 HTTPS")
	}

	srv, err := server.New(cfg, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}

	// 启动时的状态提示（帮助容器日志快速定位问题）
	if !cfg.AuthEnabled() {
		if cfg.UIEnabled {
			logger.Warnf("未配置密码，管理界面处于匿名开放状态（仅建议本机/内网使用）")
		} else {
			logger.Warnf("未配置密码且未显式开启界面 (-ui on / --allow-anonymous-ui)，管理界面已禁用")
		}
	}
	if cfg.ReadOnly {
		logger.Infof("只读模式已启用：所有写操作将被拒绝")
	}
	if cfg.TrashEnabled {
		logger.Infof("回收站已启用：目录 %s，保留 %s", cfg.TrashDirName, cfg.TrashKeepFor)
	} else {
		logger.Infof("回收站已禁用：删除操作为永久删除")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 后台任务：统计快照 / 回收站过期清理 / 会话 GC
	go srv.Stats().Run(ctx)
	go trashCleaner(ctx, srv, logger)
	go sessionGC(ctx, srv)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv,
		ReadHeaderTimeout: 30 * time.Second,
		WriteTimeout:      cfg.WriteTimeout, // 0 = 不限制（大文件下载）
		IdleTimeout:       120 * time.Second,
		ErrorLog:          nil,
	}

	// 拦截 Listen 错误（原版直接吞掉，这里必须显式退出）
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		logger.Errorf("监听 %s 失败: %v", cfg.Addr, err)
		fmt.Fprintf(os.Stderr, "监听 %s 失败: %v\n", cfg.Addr, err)
		os.Exit(1)
	}

	base := cfg.BasePath
	if base == "/" {
		base = ""
	}
	// 用实际绑定地址而非配置字符串，避免 -http 127.0.0.1:18080 时提示 0.0.0.0。
	bound := ln.Addr().String()
	url := listenURL(bound, base)
	logger.Infof("goWebDav %s 启动", config.Version)
	logger.Infof("  根目录 : %s", cfg.Root)
	logger.Infof("  监听   : %s", url)
	logger.Infof("  管理界面: %s", map[bool]string{true: "已启用，浏览器打开 " + url + "/", false: "已禁用"}[cfg.UIEnabled])
	logger.Infof("  WebDAV : 与管理界面同一端口，客户端地址同上（把 localhost 换成服务器 IP 即可）")
	if cfg.AuthEnabled() {
		logger.Infof("  认证   : 已启用（用户名 %q，WebDAV 与界面共用同一密码）", cfg.User)
	} else {
		logger.Infof("  认证   : 未启用（任何人都可访问）")
	}

	go func() {
		<-ctx.Done()
		logger.Infof("收到退出信号，正在优雅关闭…")
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Errorf("服务异常退出: %v", err)
		os.Exit(1)
	}
	logger.Infof("已退出")
}

func trashCleaner(ctx context.Context, srv *server.Server, logger *logging.Logger) {
	if srv.Trash() == nil {
		return
	}
	t := time.NewTicker(1 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := srv.Trash().CleanExpired(time.Now())
			if err != nil {
				logger.Warnf("回收站过期清理失败: %v", err)
			} else if n > 0 {
				logger.Infof("回收站自动清理了 %d 个过期条目", n)
			}
		}
	}
}

func sessionGC(ctx context.Context, srv *server.Server) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			srv.Sessions().GC()
		}
	}
}

// listenURL 把监听地址拼成可访问 URL。
// 监听地址来自 net.Listener，可能是 ":8080"、"[::]:8080"（双栈通配）或
// "127.0.0.1:18080"；通配地址对用户无意义，统一换成 localhost。
func listenURL(addr, base string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr + base
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port) + base
}
