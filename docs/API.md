# goWebDav 2.0 — Web 管理接口契约 (v1)

所有接口以 `/api/` 为前缀，返回 JSON（除特别说明），字符集 UTF-8。

## 通用约定

**成功**：HTTP 200/201/204，JSON 直接是数据对象。
**失败**：HTTP 4xx/5xx，统一为：

```json
{ "error": { "code": "not_found", "message": "文件不存在：/a.txt" } }
```

`code` 取值：`bad_request` `unauthorized` `forbidden` `not_found` `conflict` `too_large` `readonly` `internal`。

**路径**：一律使用以 `/` 开头的「根目录内绝对路径」，根为 `/`。URL 中需 encodeURIComponent。

**认证**：Cookie `gwd_sid`（HttpOnly, SameSite=Lax）。除 `POST /api/login`、`GET /api/session` 外，
所有接口未认证返回 401 `unauthorized`。前端遇到 401 必须自动跳回登录页。

**FileEntry 结构**（所有涉及文件的对象都用它）：

```json
{
  "name": "photo.jpg",
  "path": "/albums/photo.jpg",
  "isDir": false,
  "size": 204800,
  "mtime": "2026-10-02T20:28:03Z",
  "mode": "0644",
  "mime": "image/jpeg",
  "ext": ".jpg",
  "isImage": true,
  "isText": false,
  "isPdf": false,
  "isSymlink": false,
  "canPreview": true,
  "canEdit": false,
  "etag": "686f1e2b-32000",
  "thumbUrl": "/api/thumb?path=%2Falbums%2Fphoto.jpg&size=256"
}
```

`isText` / `canEdit` 为真时前端可用在线编辑器打开。`canPreview` 为真时前端可用预览弹窗。
`thumbUrl` 仅在 `isImage` 为真且生成成功时出现。

---

## 1. 会话

### `POST /api/login`
Body: `{"password":"..."}`。成功 204 并下发 Cookie；失败 401。

### `POST /api/logout`
成功 204，清除 Cookie。

### `GET /api/session`
无需认证也要返回 200。

```json
{ "authed": true, "version": "2.0.0", "name": "goWebDav", "readonly": false,
  "trashEnabled": true, "trashRetentionDays": 30, "lang": "zh", "webdavPath": "/",
  "maxUploadSize": 0 }
```

未认证时 `{"authed": false, "version": "...", "name": "goWebDav", "lang": "zh"}`。

---

## 2. 目录与文件信息

### `GET /api/list?path=/`
```json
{ "path": "/", "parent": null, "total": 12,
  "entries": [ FileEntry, ... ] }
```
目录在前、文件在后，各自按名称自然排序（不区分大小写，数字按数值）。
根目录 `parent` 为 `null`。路径不存在返回 404，路径是文件返回 400 `bad_request`。

### `GET /api/stat?path=/a.txt`
返回单个 `FileEntry`。

---

## 3. 传输

### `POST /api/upload?path=/dir&overwrite=1`
`multipart/form-data`，可含多个文件字段（字段名任意，取所有文件部分）。
`overwrite=0` 时同名返回 409 `conflict`。单文件超限返回 413 `too_large`。

```json
{ "ok": true, "uploaded": [ {"name":"a.txt","path":"/dir/a.txt","size":10} ],
  "failed": [ {"name":"b.txt","error":"..."} ] }
```

### `GET /api/download?path=/a.txt`
返回文件原始字节。响应头 `Content-Disposition: attachment; filename*=UTF-8''...`。
支持 `Range` 请求（用于断点续传）。

### `POST /api/download` — 多选打包
Body: `{"paths":["/a","/b"]}`，响应 `application/zip`，流式写入。

### `GET /api/raw?path=/a.jpg&inline=1`
`inline=1` 时 `Content-Disposition: inline`，用于图片/PDF 预览。支持 `Range`。

### `GET /api/thumb?path=/a.jpg&size=256`
返回 JPEG/PNG 缩略图；非图片或失败返回 404。带 `Cache-Control: public, max-age=86400`。

---

## 4. 在线编辑（文本）

### `GET /api/text?path=/a.txt`
```json
{ "path": "/a.txt", "content": "hello", "size": 5,
  "encoding": "utf-8", "truncated": false, "binary": false,
  "mtime": "2026-10-02T20:28:03Z", "etag": "..." }
```
超过 2MB 或检测为二进制时 `truncated`/`binary` 为真且 `content` 为空。

### `PUT /api/text`
Body: `{"path":"/a.txt","content":"new","etag":"旧etag可选"}`。
若传入 `etag` 且与当前不符，返回 409 `conflict`（并发保护）。

---

## 5. 写操作

| 接口 | Body | 说明 |
|---|---|---|
| `POST /api/mkdir` | `{"path":"/newdir"}` | 建目录，返回 FileEntry |
| `POST /api/touch` | `{"path":"/new.txt"}` | 建空文件，返回 FileEntry |
| `POST /api/rename` | `{"path":"/a.txt","newName":"b.txt"}` | 仅改名，不跨目录 |
| `POST /api/move` | `{"paths":["/a"],"dest":"/sub","overwrite":false}` | 批量移动 |
| `POST /api/copy` | `{"paths":["/a"],"dest":"/sub","overwrite":false}` | 批量复制 |
| `POST /api/delete` | `{"paths":["/a"],"permanent":false}` | 默认进回收站 |

移动/复制/删除返回：
```json
{ "ok": true, "done": ["/a"], "failed": [ {"path":"/b","error":"..."} ] }
```

只读模式（`readonly=true`）下所有写接口返回 403 `readonly`。

---

## 6. 搜索

### `GET /api/search`
查询参数：`q`(必填，支持 `*`/`?` 通配，不填则匹配全部)、`path`(起始目录，默认 `/`)、
`type`(`all`|`file`|`dir`)、`minSize`/`maxSize`(字节)、`mtimeAfter`/`mtimeBefore`(RFC3339)、
`limit`(默认 200，上限 2000)、`offset`、`sort`(`name`|`size`|`mtime`)、`order`(`asc`|`desc`)。

```json
{ "entries": [FileEntry...], "total": 37, "truncated": false, "elapsedMs": 12 }
```
`truncated` 表示因 limit 提前截断。搜索需跳过回收站目录。指定 `minSize`/`maxSize` 时仅匹配文件（目录不参与尺寸过滤）。

---

## 7. 回收站

### `GET /api/trash`
```json
{ "items": [ { "id":"20261002-202803-1a2b", "name":"a.txt", "origPath":"/a.txt",
   "isDir":false, "size":10, "deletedAt":"...", "expiresAt":"..." } ],
  "total": 3, "size": 1024 }
```

### `POST /api/trash/restore` — Body `{"ids":["..."]}`
若原位置已被占用，自动改名 `a (1).txt`。

### `POST /api/trash/delete` — Body `{"ids":["..."]}` 彻底删除
### `POST /api/trash/empty` — 清空回收站
### `POST /api/trash/clean` — 立即执行过期清理

以上均返回 `{"ok":true,"done":[...],"failed":[...]}`。

---

## 8. 日志

### `GET /api/logs`
查询参数：`level`(`debug`|`info`|`warn`|`error`)、`q`(全文)、`limit`(默认 200，上限 1000)、
`before`(分页游标，上一页最后一条的 `seq`)、`format`(`json`|`text`|`csv`)。
`format=text|csv` 时返回文件下载。

```json
{ "entries": [ { "seq": 1024, "time":"2026-10-02T20:28:03.123Z", "level":"info",
   "remote":"1.2.3.4", "user":"admin", "method":"PUT", "path":"/a.txt",
   "status":201, "bytes":10, "ms":4, "kind":"webdav", "msg":"" } ],
  "nextBefore": 824, "hasMore": true }
```
`kind` 取值：`webdav` `web` `auth` `system` `trash`。

### `GET /api/logs/stream`
`text/event-stream`。事件格式：`data: {日志JSON}\n\n`，每 15 秒发送 `: ping` 心跳。

---

## 9. 统计

### `GET /api/stats`
```json
{ "disk": { "total": 107374182400, "free": 53687091200, "used": 53687091200 },
  "root": "/data", "fileCount": 120, "dirCount": 14, "totalSize": 1048576,
  "trashCount": 3, "trashSize": 20480, "uptimeSec": 3600,
  "goVersion": "go1.27.2", "version": "2.0.0", "readonly": false,
  "recent": [ {"name":"a.txt","path":"/a.txt","isDir":false,"size":10,"mtime":"...","op":"upload"} ] }
```
`fileCount`/`dirCount`/`totalSize` 基于缓存快照（后台每分钟刷新），字段 `scanning` 为真时表示正在首次扫描。

---

## 10. 前端行为要求

- 单页应用，Hash 路由：`#/files/<path>`、`#/search`、`#/trash`、`#/logs`、`#/about`。
- 只有 `index.html` + `app.css` + `app.js` 三个文件，**不引入任何外部 CDN 资源**（离线可用）。
- 中文界面。所有破坏性操作需二次确认对话框。
- 上传：支持拖拽到文件区、点击选择、文件夹拖入（用 `webkitGetAsEntry` 递归）；
  显示每个文件的进度条（用 `XMLHttpRequest.upload.onprogress`，`fetch` 无法获取上传进度）。
- 列表支持：多选（Ctrl/Shift/全选）、排序、网格/列表两种视图、面包屑导航。
- 图片/文本/PDF 预览弹窗；文本可编辑保存。
- 日志页支持级别筛选、关键字搜索、自动刷新（SSE，断线自动重连）。
- 所有请求失败必须给出可见的错误提示（Toast）。
- `canEdit` 为真才显示「编辑」，`readonly=true` 时隐藏所有写操作入口。
