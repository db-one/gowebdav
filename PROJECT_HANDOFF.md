# GoWebDav 2.0 项目交接文档

本文档用于向后续接手该项目的 AI 交代全部上下文，避免重复说明。如需继续开发、修复问题或功能更新，直接阅读本文即可。

---

## 1. 项目概述

| 项目项 | 内容 |
|--------|------|
| 名称 | GoWebDav 2.0 —— 带 Web 管理界面的 WebDAV 服务器 |
| 语言 | Go 1.27.x（单一静态二进制） |
| 模块名 | `github.com/db-one/gowebdav` |
| 镜像 | `ghcr.io/db-one/gowebdav`（scratch 镜像，约 8MB） |
| 许可 | GPL-3.0 |
| 界面 | 原生 JS SPA，无框架、无构建工具 |
| 界面语言 | 仅中文（锁定，不要改多语言） |
| 认证 | 单一密码（WebDAV Basic + 管理界面共用），不做多用户/细粒度权限 |
| 监听 | 管理界面与 WebDAV 同一端口 `/`，靠 User-Agent / 请求方法自动区分 |
| HTTPS | 不提供 TLS，必须在反向代理层终结 HTTPS |
| 符号链接 | `FollowSymlinks` 永远为 false，不可配置，防路径穿越 |

---

## 2. 核心目录结构

```
/root/gowebdav/
├── main.go                          # 入口：参数解析、server.New、监听、优雅退出
├── go.mod / go.sum                  # Go 模块，模块名 github.com/db-one/gowebdav
├── Dockerfile                       # 多阶段构建，golang:1.27-alpine -> scratch
├── docker-compose.yml               # 示例，含全部环境变量注释
├── config.example.json              # JSON 配置文件示例
├── README.md                        # ⚠ 用户已审查定稿，禁止修改
├── LICENSE                          # GPL-3.0
├── .github/workflows/
│   ├── release.yml                  # CI：构建与发布（中文化，手动触发）
│   └── deps-update.yml              # 手动依赖升级（直接推主分支，中文诊断）
├── internal/
│   ├── config/config.go             # 配置：CLI > env > JSON > 默认值；GOWEBDAV_* 环境变量
│   ├── auth/auth.go                 # 单密码 + 内存会话 + Share Token（免登录下载）
│   ├── storage/store.go             # 文件系统核心：路径安全、Clean/Resolve、增删改移
│   ├── storage/trash.go             # 回收站逻辑
│   ├── storage/search.go            # 搜索逻辑
│   ├── storage/stats.go             # 统计快照
│   ├── storage/thumb.go             # 缩略图
│   ├── server/server.go             # HTTP 层：路由、WebDAV/UI 自动区分、安全响应头
│   ├── server/dav.go                # WebDAV 文件系统实现（davFS、死属性 propStore）
│   ├── server/files_handlers.go     # /api/* 文件操作接口（list/stat/mkdir/touch/rename/move/copy/delete/text）
│   ├── server/transfer_handlers.go  # 上传/下载/缩略图/直链文件
│   ├── server/api.go                # API 路由分发与鉴权（authorizeAPI/authorizeDAV/authorizeWeb）
│   ├── server/auth_handlers.go      # 登录/注销/会话 Cookie
│   ├── server/logs_handlers.go      # 日志接口
│   ├── server/stats_handlers.go     # 统计接口
│   ├── server/trash_handlers.go     # 回收站接口
│   ├── filekind/                    # MIME/预览/编辑能力判定
│   ├── logging/                     # 日志（内存环形+JSON Lines 审计）
│   ├── tzdata/                      # 内嵌 IANA 时区库
│   └── webui/                       # 原生 JS SPA（见第 4 节）
├── e2e/                             # 端到端测试（run.sh + e2e.mjs + e2e2.mjs + mkpng.go）
└── docs/                            # UI_CONTRACT.md / API.md
```

---

## 3. 关键约束（红线，不要擅自改变）

1. **不改 `README.md`**（用户已审查定稿）
2. **不改模块名** `github.com/db-one/gowebdav`
3. **单一密码**：WebDAV Basic 与管理界面共用同一密码，不做多用户
4. **界面与 WebDAV 同一端口 `/`**
5. **界面仅中文**
6. **无 HTTPS/TLS**：请在反向代理层终结 HTTPS
7. **镜像基于 scratch**：无 shell，无 tzdata 包，时区已内嵌
8. **符号链接硬编码禁止**：`FollowSymlinks` 永远为 false
9. **默认写超时 3600 秒**（60 分钟），可设 0 表示不限
10. **测试目录已改名为 `e2e/`**，CI 和本地测试均使用 `./e2e/run.sh`

---

## 4. 前端资源说明（重要）

前端为**纯手写原生 JS SPA**，无框架、无 npm、无构建工具，由 Go `go:embed` 编译进二进制。

**关键文件（用户会手动复制这 3 个文件上传，刷新浏览器即可生效，无需重建 Go 二进制）：**

```
internal/webui/static/
├── app.css      # 所有样式，约 1500 行
├── app-views.js # 所有视图渲染逻辑（文件列表/关于/回收站/搜索/日志等），约 1300 行
├── app-core.js  # 核心逻辑（登录、主题、API 请求、状态管理），约 900 行
└── index.html   # SPA 入口 + SVG 图标 sprite（symbol）
```

其他文件除非用户明确要求，否则不要动。

---

## 5. 本地开发与构建流程

需要 Go 1.27+。本机未预装 Go 时建议装到 `/root/toolchain`。

```bash
export PATH=/root/toolchain/go/bin:$PATH
cd /root/gowebdav

# 构建
go build ./...

# 静态检查
go vet ./...

# 单元测试
go test -count=1 ./...

# 端到端测试（占用 18080-18084 端口，需 node 20+）
chmod +x ./e2e/run.sh
./e2e/run.sh   # 129 断言全部通过

# Docker 镜像构建
docker build -t gowebdav:2.0 .
```

Docker 部署示例（注意镜像名后面**不要加 `./goWebDav`**，直接跟参数）：

```bash
docker run -d --name WebDav-Go --restart=unless-stopped \
  -v /disk/www/webdav:/data -p 8020:80 \
  ghcr.io/db-one/gowebdav:latest \
  -dir /data -user admin -password admin123
```

---

## 6. 已完成的主要改进历史（供参考）

### 6.1 文件列表图标间距修复
- **问题**：`display: inline-flex` 错误加在 `<td>` 上，破坏表格列布局，导致中间大片空白。
- **修改**：`app.css` 中 `.table .name-cell` 加 `display: inline-flex`；`app-views.js` 中 `td` 内包裹 `<span class="name-cell">`，图标与文件名之间保留 8px 间距。

### 6.2 关于页统计卡片重做
- **问题**：之前“标签在左、数值在右”的合并卡片信息难以区分。
- **效果**：改回“数值在上、标签在下”的卡片（如图 3 目标效果）。
- **修改**：`app.css` 中 `.stat-grid`/`stat-item`/`stat-block`/`stat-value`/`stat-label`；`app-views.js` 中 `statBlock()` 替代 `statItem()`，磁盘用量带进度条，目录数/文件数/总大小/回收站/版本/根目录/只读模式/运行时长分卡片展示。

### 6.3 移动端表格横向滚动修复
- **问题**：`@media (max-width: 859px)` 中 `word-break: break-all` 导致文件名/路径逐字竖排。
- **修改**：`app.css` 移动端表格规则改为 `overflow-x: auto` + `white-space: pre-wrap` + `overflow-wrap: break-word`，去掉 `word-break: break-all`。影响搜索结果、回收站、日志三张表。

### 6.4 图标颜色统一修复
- **问题**：CSS 中 `.table tr:first-child td .ic` 导致只有表格第一行图标带颜色，其余行黑白。
- **修改**：删除 `tr:first-child` 规则，改为 `.table td .ic { color: var(--accent-2); }`，所有表格图标统一染色。

### 6.5 安全加固
- `server.go` 新增 `securityHeaders()`：`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: same-origin`、`Permissions-Policy`、`Content-Security-Policy`（`frame-ancestors 'none'` 等）。
- `auth_handlers.go` `setSessionCookie()`：`TrustedProxy=true` 时自动加 `Secure` 标志；默认不加，本地 HTTP 不受影响。

### 6.6 依赖升级自动化
- 新增 `.github/workflows/deps-update.yml`：**纯手动触发**，无定时，无 PR，验证通过后直接 `git push` 主分支；验证失败时不推送，并输出中文诊断与解决步骤。

---

## 7. 关键文件与代码位置索引

| 功能点 | 文件 | 行号/函数 |
|--------|------|-----------|
| 路径清理（防越界） | `internal/storage/storage.go` | `Clean()` |
| 物理路径解析（符号链接逃逸检查） | `internal/storage/storage.go` | `Resolve()`、`verifyNoSymlinkEscape()` |
| 表格列宽（名称/大小/时间/操作） | `internal/webui/static/app.css` | `.table th:nth-child()` |
| 文件列表渲染（图标+名称） | `internal/webui/static/app-views.js` | `fvRowHtml()` |
| 关于页统计 | `internal/webui/static/app-views.js` | `about()` → `viewHtml()` → `statBlock()` |
| 关于页样式 | `internal/webui/static/app.css` | `.stat-grid` / `.stat-item` / `.stat-value` |
| 移动端表格滚动 | `internal/webui/static/app.css` | `@media (max-width: 859px)` |
| 会话/登录/登出 | `internal/server/auth_handlers.go` | `handleLogin` / `handleLogout` / `setSessionCookie` |
| API 鉴权 | `internal/server/api.go` | `authorizeAPI()` / `authorizeDAV()` / `authorizeWeb()` |
| WebDAV 文件系统 | `internal/server/dav.go` | `davFS` 结构体 |
| 分享令牌 | `internal/server/api.go` | `handleShare()`；`internal/auth/auth.go` `IssueShareToken()` |
| 安全响应头 | `internal/server/server.go` | `securityHeaders()` |
| 主入口 | `main.go` | `main()` |

---

## 8. 安全审计摘要

**已做好的防护：**
- 路径遍历防护：`Clean()` 归一化 + `Resolve()` 逐级 `EvalSymlinks` 验证 `within(realRoot)`，`followSymlinks=false` 硬编码
- 符号链接攻击防护：单测 `TestResolveSymlinkEscape` 覆盖
- 认证授权：Session Cookie (HttpOnly, SameSite=Lax) + HTTP Basic，`crypto/rand` 32 字节 token，bcrypt 优先，`subtle.ConstantTimeCompare`
- 只读模式：API/WebDAV/回收站/上传/编辑/重命名/移动/复制/删除/建目录/touch 全链路拦截
- 回收站隔离：逻辑路径 `/.gowebdav_trash` 对 WebDAV/列表/搜索/下载/缩略图/预览全隐藏
- 资源限制：JSON 请求体 10MB、上传单文件限制、编辑/预览文本 2MB、搜索 2000 条、统计遍历 500k 文件
- 审计日志：JSON Lines 结构化，**不落盘**，内存环形缓冲，Web 页面和 Docker stdout/stderr 查看

**已应用补丁：**
- 安全响应头（CSP/X-Frame-Options/Referrer-Policy/Permissions-Policy）
- 会话 Cookie `Secure` 标志（受 `TrustedProxy` 控制，本地 HTTP 默认不加）

---

## 9. CI/CD 流程说明

### `.github/workflows/release.yml`（构建与发布）
- **触发**：仅手动触发（`workflow_dispatch`），不监听 push/tag
- **Job 流程**：Code Quality Check → Compute version → Build & push（amd64+arm64）→ binaries（6 平台）→ GitHub Release
- 镜像标签：`v2026-10-30`（日期，永久保留）、`latest`（最后推送，页面主标签）、`sha-xxx`（短 SHA）
- GHCR 包已手动设为 Public

### `.github/workflows/deps-update.yml`（手动依赖升级，新增）
- **触发**：仅 Actions 页面手动 Run workflow
- **行为**：`go get -u ./...` → `go mod tidy` → `go build/vet/test` → 验证通过则直接 `git push` 主分支；验证失败不推送，输出中文诊断
- **参数**：`upgrade_go`（boolean，是否同时升级 Go 版本指令）

---

## 10. 常见问题与修复指南

| 现象 | 可能原因 | 解决方法 |
|------|----------|----------|
| 文件列表中间大片空白 | `display: inline-flex` 错误加在 `<td>` 上 | 改为只加在内层 `<span class="name-cell">` 上，`<td>` 保持 `table-cell` |
| 关于页卡片布局乱 | 使用了行布局（标签左数值右） | 改为列布局（数值上标签下），参考 `statBlock()` |
| 移动端文件名竖排一个字一行 | `word-break: break-all` | 改为 `white-space: pre-wrap` + `overflow-wrap: break-word`，保留 `overflow-x: auto` |
| 图标只有第一行有颜色 | `.table tr:first-child td .ic` 规则 | 改为 `.table td .ic` 统一染色 |
| 镜像拉取 `unauthorized` | GHCR 包默认私有 | 手动设为 Public 或 `docker login ghcr.io` |
| 页面提示「管理界面已禁用」 | 未配置密码且未设 `-ui on` / `--allow-anonymous-ui` | 配置密码或显式开启 UI |
| 移动端表格/预览窗口内容截断 | 表格未换行 | 表格已 `white-space: pre-wrap`，预览元数据标签列 90px，值列自适应换行 |
| 日志 | 需要落盘或挂载日志卷 | 不落盘，直接在 Web 页面查看内存环形日志，或查看 Docker stdout/stderr |

---

## 11. 给接手 AI 的操作建议

1. **先读代码，后改代码**：尤其是 `internal/server/dav.go`（WebDAV 接口实现）和 `internal/webui/static/app-views.js`（前端渲染），改之前务必理解当前逻辑。
2. **不要动 `README.md`**：用户已审查定稿，禁止修改。
3. **前端改动无需重建 Go 二进制**：只需替换 `internal/webui/static/` 下的 3 个文件，用户刷新浏览器即可看到效果。
4. **依赖升级要谨慎**：`golang.org/x/net/webdav` 接口变更会直接导致 `davFS` 编译失败，升级后必须跑 `go build ./... && go test ./...`。
5. **Go 大版本升级（如 1.27 → 1.28）有破坏风险**：建议先本地跑完整测试，再提交。
6. **state 目录是空目录，可删除**：代码里零引用，只有 `AGENTS.md` 提了一句，可忽略或删除。
7. **E2E 测试占用端口 18080-18084**：本地跑前注意端口冲突。

---

**以上即为本项目全部上下文。后续任何 AI 接手后，如需修复问题或功能更新，直接基于本文档和现有代码即可继续。**