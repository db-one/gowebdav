# goWebDav 2.0

带 **Web 管理界面**的 WebDAV 服务器 —— 由 [hetykai/goWebDav](https://github.com/hetykai/goWebDav)（2018 年后停止维护、无管理界面）重新构建而来。

- **一个静态二进制**：WebDAV 服务、管理界面、回收站、日志、搜索全部内嵌，零运行时依赖
- **同一端口**：管理界面与 WebDAV 共用一个端口，按请求特征自动区分，无需反向代理拆分
- **中文界面**：文件管理（上传/下载/新建/重命名/移动/复制/删除）、图片/文本/PDF 预览、在线编辑、图片缩略图、回收站、搜索与批量操作、实时日志
- **协议兼容**：基于 `golang.org/x/net/webdav`（Google 官方参考实现），兼容 Windows/macOS 映射盘、Cyberduck、rclone 等常见客户端
- **单一凭据**：按需求约定，不做多用户、不做权限、不内置 HTTPS

## 快速开始

### 直接用官方镜像（推荐）

每次打标签，CI 都会把镜像发到 GitHub Container Registry：

```bash
docker run -d --name goWebDav \
  -p 80:80 \
  -v ${PWD}:/data \
  -e GOWEBDAV_PASSWORD=你的密码 \
  --restart=always \
  ghcr.io/<你的用户名>/gowebdav:latest
```

### 本地构建镜像

```bash
# 构建镜像
docker build -t gowebdav:2.0 .

# 运行（参数与原版 hety/gowebdav 命令兼容）
docker run -d --name goWebDav \
  -p 80:80 \
  -v ${PWD}:/data \
  -e GOWEBDAV_PASSWORD=你的密码 \
  --restart=always \
  gowebdav:2.0
```

浏览器打开 `http://服务器IP/` 即是管理界面；WebDAV 客户端地址也是同一个。

### docker compose

```bash
docker compose up -d --build
```

见 [docker-compose.yml](docker-compose.yml)，注意把 `GOWEBDAV_PASSWORD` 改掉。

### 直接运行二进制

```bash
go build -o goWebDav .
./goWebDav -dir /data -http :80 -user admin -password 你的密码
```

> 未配置密码时，管理界面默认不会开放（`-ui auto`）。仅本机/内网临时使用可加 `-ui on`。

## 镜像体积

运行镜像基于 **`scratch`（空镜像）**，即最终镜像里只有一个静态二进制，没有 shell、
没有包管理器、没有基础系统。约 **8.1MB**（gzip 后约 3.3MB，接近实际拉取量）；
如果改用 `alpine` 加装 `tzdata`，大约是 **13MB**。

之所以能不用任何基础镜像：

| 通常需要的东西 | 本项目的做法 |
| --- | --- |
| libc（musl/glibc） | `CGO_ENABLED=0` 静态链接 |
| `tzdata` 包（时区） | 用 `internal/tzdata` 把 IANA 时区库编进二进制（约 +400KB，省掉约 3.5MB 的包） |
| `ca-certificates` | 服务端不对外发起 TLS 请求，用不到 |
| `/etc/mime.types` | MIME 类型在 `internal/filekind` 中内置 |
| `wget`/`curl` 排查 | 不需要；日志走 stdout，`docker logs` 即可 |

因此 `TZ=Asia/Shanghai` 在 scratch 镜像里依然生效——时区数据来自二进制内部，
而不是系统文件（已实测：隐藏系统时区后，日志时间戳仍正确显示为 UTC+8）。

> **注意**：scratch 镜像里**没有 `/bin/sh`**。若你需要 `docker exec` 进去排查，
> 把 `Dockerfile` 里的 `FROM scratch` 换成 `FROM alpine:3.21` 并加一行
> `RUN apk add --no-cache tzdata`（Dockerfile 末尾有现成注释，代价是镜像约增大 5MB）。
> 另外，以 `--read-only` 启动时，缩略图缓存需要可写的 `/tmp`：
> `--read-only --tmpfs /tmp:rw,size=32m`。

## 管理界面功能

| 模块 | 说明 |
|---|---|
| 文件管理 | 目录浏览（列表/网格视图、排序、面包屑）、上传（拖拽/多选/文件夹递归，带进度条）、下载、新建文件/文件夹、重命名、移动、复制、删除 |
| 预览与编辑 | 图片（含缩略图）、PDF、文本在线预览；文本在线编辑保存（带并发冲突检测 etag → 409） |
| 回收站 | 删除先入回收站（**WebDAV 客户端的 DELETE 同样生效**），可还原（原位被占时自动改名）/彻底删除/清空/过期自动清理（默认保留 30 天） |
| 搜索 | 文件名搜索（支持 `*` `?` 通配与子串）、类型/大小/修改时间过滤、结果内批量操作 |
| 日志 | 实时日志（SSE 推送 + 断线重连）、级别与关键字过滤、CSV/文本导出；同时可落盘审计日志（JSON Lines） |
| 关于 | 磁盘用量、文件/目录统计、运行时长、WebDAV 客户端接入说明 |

所有破坏性操作均有二次确认；只读模式（`-read-only`）下界面自动隐藏全部写操作入口。

## WebDAV 客户端连接

服务端地址填服务器根路径即可（默认 `/`），认证用配置的用户名/密码：

| 客户端 | 操作 |
|---|---|
| Windows | 「此电脑」→ 右键 → 添加一个网络位置 → `http://服务器/`；或 `net use Z: http://服务器/ /user:admin 密码` |
| macOS | Finder → 前往 → 连接服务器（⌘K）→ `http://服务器/` |
| Linux | `davfs2` 挂载：`mount -t davfs http://服务器/ /mnt/dav`；或 `rclone mount dav: /mnt/dav --dav-addr http://服务器/ --dav-user admin --dav-pass 密码` |
| Cyberduck / WinSCP(DAV) | 新建 WebDAV 会话，填地址与凭据即可 |
| curl | `curl -u admin:密码 http://服务器/` （WebDAV 方法：`curl -u admin:密码 -X PROPFIND -H "Depth: 1" http://服务器/`） |

### 界面与 WebDAV 如何共用一个端口？

服务端按以下顺序自动区分（默认 `/` 根路径，二者互不干扰）：

1. `/api/*` 与静态资源 → 管理接口/界面
2. `PROPFIND` `MKCOL` `COPY` `MOVE` `LOCK` 等 WebDAV 专有方法 → WebDAV
3. 带 `Depth`/`Destination`/`Overwrite`/`Lock-Token`/`If` 头，或 User-Agent 命中常见 DAV 客户端特征（rclone、Cyberduck、Windows MiniRedir、Finder/WebDAVFS、davfs2、Nextcloud…）→ WebDAV
4. 其余浏览器请求 → 管理界面；`GET` 目录会 302 到界面内对应位置，`GET` 文件按内联方式打开（需登录）

个别非标准客户端被误判时，可强制指定：

- 强制走 WebDAV：URL 加 `?dav=1`
- 强制走界面：URL 加 `?ui=1`

## 命令行参数

```text
必填:
  -dir string           WebDAV 根目录（绝对路径）

监听:
  -http string          监听地址，默认 ":80"
  -base-path string     URL 前缀，默认 "/"
  -trusted-proxy        信任 X-Forwarded-For 取真实客户端 IP
  -write-timeout-seconds n  写超时，默认 0（不限）

认证（单一凭据）:
  -user string          WebDAV Basic 用户名（与 -password 同时配置才校验用户名）
  -password string      密码（同时用于管理界面登录）
  -password-bcrypt s    密码的 bcrypt 哈希（优先于明文 -password）
  -allow-anonymous-ui   未设密码时也允许打开管理界面（不安全）

管理界面:
  -ui auto|on|off       默认 auto：配置了密码（或 -allow-anonymous-ui）才启用
  -max-upload-mb n      单文件上传上限(MB)，0 = 不限制
  -thumbnails on|off    图片缩略图，默认 on
  -thumb-cache-dir s    缩略图缓存目录（默认系统临时目录）
  -session-hours n      登录有效期，默认 168

回收站:
  -trash on|off         默认 on（关闭后删除为永久删除）
  -trash-dir string     回收站目录名，默认 .gowebdav_trash（根目录下自动隐藏）
  -trash-keep-hours n   保留时长，默认 720（30 天）

日志:
  -log-level string     debug|info|warn|error，默认 info
  -log-format string    text|json，默认 text
  -log-file string      审计日志(JSON Lines)路径，默认不落盘
  -log-ring n           内存日志条数（界面可查），默认 5000

搜索/统计:
  -search-limit n       搜索结果上限，默认 2000
  -walk-max-files n     统计快照遍历上限，默认 500000
  -follow-symlinks      允许跟随符号链接，默认禁止（防越出根目录）

其它:
  -read-only            只读模式（拒绝一切写操作）
  -config string        JSON 配置文件
  -version              打印版本

已废弃（接受但忽略，为兼容旧 docker run）:
  -https-mode -https-cert-file -https-key-file
```

帮助：`./goWebDav -h`

## 环境变量

| 变量 | 对应参数 | 说明 |
|---|---|---|
| `GOWEBDAV_DIR` | `-dir` | 根目录 |
| `GOWEBDAV_HTTP` | `-http` | 监听地址（`PORT` 也支持） |
| `GOWEBDAV_USER` / `GOWEBDAV_PASSWORD` / `GOWEBDAV_PASSWORD_BCRYPT` | `-user` `-password` `-password-bcrypt` | 凭据 |
| `GOWEBDAV_READONLY` | `-read-only` | `true/false` |
| `GOWEBDAV_UI` | `-ui` | `auto/on/off` |
| `GOWEBDAV_TRASH` | `-trash` | `on/off` |
| `GOWEBDAV_TRASH_DIR` / `GOWEBDAV_TRASH_KEEP_HOURS` | `-trash-dir` `-trash-keep-hours` | 回收站 |
| `GOWEBDAV_LOG_LEVEL` / `GOWEBDAV_LOG_FORMAT` / `GOWEBDAV_LOG_FILE` | `-log-*` | 日志 |
| `GOWEBDAV_MAX_UPLOAD_MB` | `-max-upload-mb` | 上传上限 |
| `GOWEBDAV_SESSION_HOURS` | `-session-hours` | 会话时长 |
| `GOWEBDAV_BASE_PATH` | `-base-path` | URL 前缀 |
| `GOWEBDAV_SEARCH_LIMIT` / `GOWEBDAV_LOG_RING` | `-search-limit` `-log-ring` | 上限 |
| `GOWEBDAV_CONFIG` | `-config` | 配置文件路径 |
| `GOWEBDAV_TRUSTED_PROXY` | `-trusted-proxy` | 信任代理头 |

优先级：**命令行 > 环境变量 > 配置文件 > 默认值**。

## 配置文件

`-config /etc/gowebdav/config.json`（或 `GOWEBDAV_CONFIG`），字段与上表一一对应，完整示例见 [config.example.json](config.example.json)。保存明文密码时注意 `chmod 600`；也可以只在配置文件里放 `password_bcrypt`：

```bash
# 生成 bcrypt 哈希
htpasswd -bnBC 10 "" '你的密码' | tr -d ':\n'     # 取输出作为 password_bcrypt
```

## 从原版 hety/gowebdav 迁移

原版命令**无需修改**即可替换：

```bash
# 原版
docker run -v ${PWD}:/data -p 80:80 -d --name goWebDav hety/gowebdav ./goWebDav -dir /data -user u -password p
# 2.0（参数一致）
docker run -v ${PWD}:/data -p 80:80 -d --name goWebDav gowebdav:2.0 ./goWebDav -dir /data -user u -password p
```

行为差异（均为增强/修复）：

- `GET` 目录不再返回原始 `<pre>` 列表，而是管理界面（WebDAV 客户端请使用 PROPFIND，界面用浏览器访问）
- `DELETE` 默认进回收站（`-trash off` 恢复原行为）
- 旧 HTTPS 参数被忽略并打印告警（本项目不提供 TLS）
- 未配置密码时管理界面默认不开放（原版整站裸奔）
- 增加符号链接越界防护（`-follow-symlinks` 可放开）

## 安全说明

- **只提供单一密码**，无多用户、无细粒度权限（按需求约定）
- **不内置 TLS**。需要 HTTPS 时请在前置的 Nginx/Caddy/Traefik 上终结并反代；反代后加 `-trusted-proxy` 以拿到真实来源 IP 写日志
- 密码建议用 `-password-bcrypt` 存哈希；日志审计文件（`-log-file`）权限 0640
- 符号链接默认禁止跟随，防止 WebDAV 客户端经链接读写根目录之外的文件
- 回收站目录 `.gowebdav_trash` 对 WebDAV 与界面列表隐藏，只有回收站接口可访问

## 从源码构建与测试

```bash
# 需要 Go 1.27+
go build -o goWebDav .
go vet ./...
go test ./...                    # 单元测试（存储/配置/日志/认证/路由区分）
go test -race -count=1 ./...     # 竞态检测（需要 CGO 与 C 编译器，CI 上会跑）
```

端到端测试（需 node 20+）是**一条命令自包含**的：脚本自己编译二进制、造测试数据、启动
主/只读/匿名/base-path 四个实例（占用 18080-18084 端口）、跑完两套断言后自动清理。
除 node 与 go 外不依赖任何东西（不需要 npm install）：

```bash
./test/e2e/run.sh
```

## CI / 自动发布

`.github/workflows/release.yml` 会在推送到 `main`/`master` 或推送 `v*` 标签时自动执行：

| 触发 | 行为 |
| --- | --- |
| Pull Request | 只跑 `vet` + `test` + E2E，不推送任何产物 |
| 推送到 main/master | 上述测试 + 推送镜像 `:main` 与 `:sha-xxxxxxx` |
| 推送 `v1.2.3` 标签 | 上述测试 + 推送镜像（另加 `:1.2.3`、`:1.2`、`:latest`）+ 创建 Release 并附上 6 个平台的裸二进制 |

镜像地址：`ghcr.io/<你的用户名>/gowebdav`。**不需要手动配置任何 Secret**，
工作流使用仓库自带的 `GITHUB_TOKEN`（已声明 `packages: write` 与 `contents: write` 权限）。

发布自己的版本：

```bash
git tag v2.0.0
git push origin v2.0.0
```

## 项目结构

```
goWebDav/
├── main.go                    # 组装、优雅退出、后台任务
├── internal/
│   ├── config/                # 参数/环境变量/配置文件（兼容原版 flags）
│   ├── auth/                  # 单密码校验（明文/bcrypt）+ 会话管理
│   ├── storage/               # 路径安全、目录/搜索/移动复制、回收站、缩略图、统计
│   ├── filekind/              # MIME/预览/编辑能力判定、二进制嗅探
│   ├── logging/               # 环形缓冲 + 审计文件 + stdout + SSE 订阅
│   ├── tzdata/                # 仅 import time/tzdata：内嵌时区库，使 scratch 镜像下 TZ 仍生效
│   ├── server/                # HTTP 路由（界面↔WebDAV 自动区分）+ /api/* 全部接口
│   └── webui/                 # go:embed 静态界面（index.html/app.css/app-core.js/app-views.js）
├── docs/                      # API 契约与界面契约
├── .github/workflows/         # GitHub Actions：测试 + 推镜像到 ghcr.io + 发 Release
├── Dockerfile / docker-compose.yml / config.example.json
└── LICENSE                    # GPL-3.0（继承自原项目）
```

## License

[GPL-3.0](LICENSE)（与原项目一致）
