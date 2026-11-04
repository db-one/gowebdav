# goWebDav 2.0 — 项目 AGENTS.md

本文件用于固化项目关键信息，供后续会话快速上手，避免重复说明。

## 1. 项目概述

- 名称：GoWebDav 2.0 —— 带 Web 管理界面的 WebDAV 服务器
- 语言：Go（Go 1.27.x）
- 模块：`github.com/db-one/gowebdav`
- 仓库：`github.com/db-one/gowebdav`
- 镜像：`ghcr.io/db-one/gowebdav`
- 许可：GPL-3.0
- 架构：单一静态二进制，WebDAV + Web 管理界面同一端口，`scratch` 空镜像（约 8MB）

## 2. 目录结构（关键）

```
gwd/
├── main.go                      入口：参数解析、server.New、监听、优雅退出
├── go.mod / go.sum
├── Dockerfile                   多阶段构建，golang:1.27-alpine -> scratch
├── docker-compose.yml           示例，含全部环境变量注释
├── config.example.json          JSON 配置文件示例
├── README.md                    ⚠ 用户已审查定稿，禁止修改
├── LICENSE                      GPL-3.0
├── .github/workflows/release.yml  CI：手动触发，构建+推送+Release
├── .github/workflows/deps-update.yml  手动依赖升级（直接推主分支，含中文诊断）
├── internal/
│   ├── config/config.go         配置：CLI > env > JSON > 默认值；GOWEBDAV_* 环境变量
│   ├── auth/auth.go             单密码 + 内存会话 + Share Token（免登录下载）
│   ├── storage/                 文件系统：List/Stat/Mkdir/Move/Copy/Delete/Write/Open，回收站，缩略图，统计
│   ├── server/                  HTTP 路由、WebDAV 协议、API、管理界面直链
│   ├── filekind/                MIME/预览/编辑能力判定
│   ├── logging/                 日志（内存环形+JSON Lines 审计）
│   ├── webui/                   原生 JS SPA（app-core.js / app-views.js / app.css / index.html），无框架无构建
│   └── tzdata/                  内嵌 IANA 时区库
├── e2e/                         端到端测试（run.sh + e2e.mjs + e2e2.mjs + mkpng.go）
│   （原 test/ 目录已改名为 e2e/）
├── docs/                        UI_CONTRACT.md / API.md
├── PROJECT_HANDOFF.md           项目交接文档（供后续 AI 接手参考）
```

## 3. 构建与测试（本地）

需要 Go 1.27+（本机未预装 Go 时，建议装到 `/root/toolchain`）：

```bash
export PATH=/root/toolchain/go/bin:$PATH
cd /root/gowebdav

go build ./...        # 必须成功
go vet ./...          # 必须无输出
go test -count=1 ./... # 6 包全 ok
chmod +x ./e2e/run.sh
./e2e/run.sh          # 129 断言全过，exit 0
```

注意：E2E 测试会占用 18080-18084 端口，需 node 20+。

Docker 镜像构建：

```bash
docker build -t gowebdav:2.0 .
```

## 4. CI / GitHub Actions

- 触发方式：**仅手动触发**（`workflow_dispatch`），不再监听 push/tag
- release.yml：Code Quality Check → Compute version → Build & push（amd64+arm64，分两步：先 date+sha，后 latest）→ binaries（6 平台）→ GitHub Release
- deps-update.yml：手动触发，`go get -u ./...` → `go mod tidy` → `go build/vet/test` → 验证通过直接 `git push` 主分支；验证失败不推送，输出中文诊断
- 镜像标签：`v2026-10-30`（日期，永久保留）、`latest`（最后推送，作为页面主标签）、`sha-xxx`（短 SHA）
- GHCR 包已手动设为 Public，可直接 `docker pull ghcr.io/db-one/gowebdav:latest`

## 5. 运行参数与环境变量

优先级：命令行 > 环境变量 > JSON 配置文件 > 默认值。

核心环境变量（全部见 `docker-compose.yml` / `config.example.json`）：

| 环境变量 | 说明 | 默认值 |
|----------|------|--------|
| `GOWEBDAV_DIR` | WebDAV 根目录（必填） | — |
| `GOWEBDAV_USER` / `GOWEBDAV_PASSWORD` | 单一凭据（WebDAV + 界面共用） | — |
| `GOWEBDAV_PASSWORD_BCRYPT` | bcrypt 哈希，优先于明文 | — |
| `GOWEBDAV_HTTP` | 监听地址 | `:80` |
| `GOWEBDAV_BASE_PATH` | URL 前缀 | `/` |
| `GOWEBDAV_UI` | auto\|on\|off | auto |
| `GOWEBDAV_WRITE_TIMEOUT_SECONDS` | 写超时秒，0=不限 | 3600 |
| `GOWEBDAV_TRUSTED_PROXY` | 信任 X-Forwarded-For | false |
| `GOWEBDAV_READONLY` | 只读模式 | false |
| `GOWEBDAV_TRASH` / `GOWEBDAV_TRASH_DIR` / `GOWEBDAV_TRASH_KEEP_HOURS` | 回收站 | on / .gowebdav_trash / 720 |
| `GOWEBDAV_THUMBNAILS` / `GOWEBDAV_THUMB_CACHE_DIR` | 缩略图 | on / 系统临时目录 |
| `GOWEBDAV_MAX_UPLOAD_MB` | 单文件上限 MB，0=不限 | 0 |
| `GOWEBDAV_SESSION_HOURS` | 登录有效期 | 168 |
| `GOWEBDAV_LOG_LEVEL` / `GOWEBDAV_LOG_FORMAT` / `GOWEBDAV_LOG_FILE` / `GOWEBDAV_LOG_RING` | 日志 | info / text / 空 / 5000 |
| `GOWEBDAV_SHARE_HOURS` | 分享链接有效期 | 3600（1 小时） |

Docker 部署示例：

```bash
docker run -d --name WebDav-Go --restart=unless-stopped \
  -v /disk/www/webdav:/data -p 8020:80 \
  ghcr.io/db-one/gowebdav:latest \
  -dir /data -user admin -password admin123
```

⚠ 注意：镜像名后面**不要加 `./goWebDav`**，直接跟参数，否则 flag 解析会在第一个非 flag 参数处停止。

## 6. 分享链接（免登录下载）

- 接口：`POST /api/share {"path": "/dir/file.txt"}` → `{"token": "...", "ttl": 3600}`
- 下载地址：`http://<ip>:<port>/<文件路径>?share=<token>`
- 前端预览窗口「复制链接」按钮会自动签发并复制完整 URL
- 令牌过期后自动清理，有效期由 `GOWEBDAV_SHARE_HOURS` 控制

## 7. 已知约束与决策（不要擅自改变）

- **不改 `README.md`**（用户已审查定稿）
- **单一密码**：WebDAV Basic 与管理界面共用，不做多用户/细粒度权限
- **界面与 WebDAV 同一端口 `/`**，靠 User-Agent / 请求方法自动区分
- **界面仅中文**
- **无 HTTPS/TLS**：请在反向代理层终结 HTTPS
- **镜像基于 scratch**：无 shell，无 tzdata 包，时区已内嵌
- **符号链接硬编码禁止**：`FollowSymlinks` 永远为 false，不可配置，防路径穿越
- **默认写超时 3600 秒**（60 分钟），可设 0 表示不限
- **`e2e/`** 目录（原 `test/` 已改名），CI 和本地测试均使用 `./e2e/run.sh`

## 8. 常见问题

1. **镜像拉取 `unauthorized`**：GHCR 包默认私有，需手动设为 Public 或 `docker login ghcr.io` 用 PAT。
2. **页面显示 `sha-xxx` 而非 `latest`**：确保 workflow 最后推送 `latest` 标签（当前 workflow 已分两步推送）。
3. **Web 界面提示「管理界面已禁用」**：未配置密码且未设 `-ui on / --allow-anonymous-ui`，或去掉了 `./goWebDav` 误写导致参数未解析。
4. **移动文件到上级目录失败**：已修复 `isUnder` 参数反了的 bug，可正常移动到父目录和根目录。
5. **移动端表格/预览窗口内容截断**：表格已 `white-space: pre-wrap`，预览元数据表格标签列 90px，值列自适应换行。
6. **目录图标空/非空**：后端统计 `ChildCount`，空目录浅色图标，非空目录蓝色图标。
7. **图标颜色**：所有表格图统一染色为 `var(--accent-2)`，移除只对第一行生效的 `tr:first-child` 规则。

## 7. 提交规范

- 提交信息用中文，简洁直接
- 不要修改 `README.md`
- 提交前务必跑完 `go build`、`go vet`、`go test`、`./e2e/run.sh`
- 前端改动（app.css / app-views.js / index.html）无需重建 Go 二进制，用户复制 3 个静态文件后刷新浏览器即可生效
