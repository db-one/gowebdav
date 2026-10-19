# UI 内部 JS API 契约

前端拆成三个文件，由不同人编写，必须严格对齐：

| 文件 | 内容 | 负责人 |
|---|---|---|
| `static/index.html` | 结构 + 内联 SVG symbol | A |
| `static/app.css` | 全部样式 | A |
| `static/app-core.js` | `window.UI` 核心：请求/路由/会话/Toast/Modal/上传 | B |
| `static/app-views.js` | `window.Views`：五个视图渲染 | C |

加载顺序（index.html 中固定）：`app-core.js` 然后 `app-views.js`。
两个文件都不得有全局副作用，除 `window.UI` / `window.Views` 与 `DOMContentLoaded` 上的 `window.UI.boot()`。

## B 必须导出 `window.UI`

```js
// ---- 请求 ----
UI.api(path, opts)            // fetch 封装。opts: {method, body(对象自动 JSON), raw, headers, formData}
                              // 返回解析后的 JSON（204/空体返回 null）。非 2xx 抛出 Error，err.code/err.status
                              // 401 时自动调用 UI.onUnauthorized()。
UI.apiUrl(path, params)       // 拼 /api/... ?query，params 为对象，忽略 undefined/null/''
UI.uploadFiles(targetDir, files, onProgress, overwrite)
                              // files: [{file, subPath}]，用 XMLHttpRequest 逐个上传，支持相对子路径
                              // onProgress(idx, loaded, total, name)；返回 Promise<{ok,failed}>
// ---- 会话 ----
UI.session                    // 最近一次 /api/session 的对象，boot 前为 null
UI.boot()                     // 入口：拉 session → 决定显示登录或主壳 → 启动路由
UI.login(password)            // POST /api/login，成功后刷新 session 并进入主界面
UI.logout()
UI.readonly                   // getter: session.readonly === true
UI.trashEnabled               // getter
UI.refreshSession()

// ---- 路由 ----
UI.route(hash)                // 注册路由：UI.route('#/files/', (m)=>{...})；m 为剩余路径段数组
UI.navigate(hash)
UI.currentPath                // 当前 #/files/xxx 解码后的路径，默认 '/'
UI.onRoute(fn)                // 路由变化回调（更新高亮/标题）

// ---- 壳层 ----
UI.setViewTitle(str)
UI.setTopbarActions(html)     // 注入 #topbar-actions 内容，内部绑定事件由调用方自行 addEventListener
UI.setStatus(str)             // 底部状态栏
UI.el(id)                     // document.getElementById 简写
UI.q(sel, root) UI.qa(sel, root)
UI.h(html)                    // 字符串转 DOM（返回第一个子元素）；必须安全处理（用 template + textContent 写用户数据）
UI.esc(str)                   // HTML 转义
UI.fmtSize(bytes)             // 1.2 KB / 3.4 MB
UI.fmtDate(iso, opts)         // 本地化中文时间
UI.fmtDateShort(iso)
UI.timeAgo(iso)               // “3 分钟前”
UI.icon(name, cls)            // '<svg class="ic …"><use href="#i-name"/></svg>'
UI.fileIcon(entry)            // 依据 entry 选择 symbol 名（返回字符串）

// ---- Toast / Modal ----
UI.toast(msg, type)           // type: 'info'|'success'|'error'|'warn'，默认 'info'
UI.confirm({title, message, okText, danger})   // Promise<boolean>
UI.prompt({title, label, value, placeholder, okText}) // Promise<string|null>
UI.modal({title, body(HTMLElement|string), foot(HTMLElement|null), wide, onClose, class})
   // 返回 { close(), el }；遮罩点击/Esc 关闭；内部挂载到 #modal-root
UI.alert({title, message})

// ---- 其它 ----
UI.bus                        // 简单事件总线 {on(name,fn), off, emit}
UI.debounce(fn, ms)
UI.selected                   // 当前视图选中的路径数组（跨视图共享，切换目录时清空）
UI.clearSelection()
UI.onUnauthorized             // 被调用时回到登录界面
UI.pickerFiles()              // 触发 #picker-file 选择，返回 Promise<File[]>
UI.pickerDir()                // 触发 #picker-dir，返回 Promise<Array<{file, subPath}>>
UI.dropZone(rootEl, onFiles)  // 在元素上绑定拖拽（含 webkitGetAsEntry 递归目录），显示 #drop-overlay
UI.walkEntry(entry, prefix)   // 递归 FileSystemEntry → [{file, subPath}]
```

## C 必须提供 `window.Views`

```js
Views.files(params)   // 渲染到 #view-root，处理 #/files/<path>
Views.search()
Views.trash()
Views.logs()
Views.about()
Views.login()         // 渲染登录界面逻辑（B 负责显示 #login-view，C 负责表单绑定）
Views.register(UI)    // boot 时由 B 调用：注册所有路由 + 事件
```

C 只能使用 `window.UI.*`，不得直接写 `fetch('/api/...')`（除下载用的直接链接），不得访问其它全局。
C 生成的 DOM 必须使用 `docs/UI_CONTRACT.md` 中定义的类名。

## 安全与健壮性

- 一切文件名/路径必须经 `UI.esc` 或用 `textContent` 写入，防止 XSS。
- 任何视图渲染前若 `!UI.session || !UI.session.authed` 必须直接返回。
- 所有异步渲染需要 `.skeleton` 占位；请求失败 toast 且不留半个界面。
- 单文件不超过 1400 行；函数保持短小。
