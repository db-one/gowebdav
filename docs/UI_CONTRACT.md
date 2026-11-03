# UI DOM 契约（index.html / app.css / app.js 共同遵守）

两个文件由不同人编写，必须严格按此契约对齐。**不得引入外部资源**（无 CDN、无网络字体）。
所有文案中文。所有 ID/类名区分大小写。

## 顶层结构（index.html 必须包含的固定 ID）

```
<body>
  <div id="app-shell" class="hidden">                 <!-- 主壳层，登录后显示 -->
    <aside id="sidebar">
      <div class="brand"><svg …/> <span>goWebDav</span><span class="ver" id="brand-version"></span></div>
      <nav id="nav">
        <a class="nav-item" href="#/files/" data-view="files">…文件管理</a>
        <a class="nav-item" href="#/search"    data-view="search">…搜索</a>
        <a class="nav-item" href="#/trash"     data-view="trash">…回收站</a>
        <a class="nav-item" href="#/logs"      data-view="logs">…日志</a>
        <a class="nav-item" href="#/about"     data-view="about">…关于</a>
      </nav>
      <div class="sidebar-foot">
        <button id="btn-theme" class="icon-btn" title="切换主题"></button>
        <button id="btn-logout" class="icon-btn" title="退出登录"></button>
      </div>
    </aside>
    <main id="main">
      <header id="topbar">
        <button id="btn-menu" class="icon-btn"></button>     <!-- 移动端展开侧栏 -->
        <div id="topbar-title"></div>
        <div id="topbar-actions"></div>                      <!-- 各视图注入按钮 -->
      </header>
      <div id="view-root"></div>                             <!-- 路由渲染目标 -->
      <footer id="statusbar"><span id="status-text"></span></footer>
    </main>
  </div>

  <div id="login-view" class="hidden">                       <!-- 未登录时显示 -->
    <form id="login-form">
      <input id="login-password" type="password" autocomplete="current-password">
      <button type="submit" id="login-submit">登录</button>
      <div id="login-error" class="form-error hidden"></div>
    </form>
  </div>

  <div id="toast-root"></div>                                 <!-- Toast 容器 -->
  <div id="modal-root" class="hidden"></div>                  <!-- 弹窗挂载点 -->
  <div id="drop-overlay" class="hidden">释放以上传到 …</div>   <!-- 拖拽遮罩 -->
  <input id="picker-file"  type="file" multiple class="hidden">
  <input id="picker-dir"   type="file" webkitdirectory multiple class="hidden">
</body>
```

`#view-root` 内的内容由 app.js 用模板字符串生成，index.html 里**不要**预置各视图内容。

## 约定 CSS 类（app.js 会生成这些类，app.css 必须定义）

| 类名 | 用途 |
|---|---|
| `.hidden` | `display:none !important` |
| `.card` | 白色/深色卡片容器，圆角+边框 |
| `.btn` `.btn-primary` `.btn-danger` `.btn-ghost` `.btn-sm` | 按钮，disabled 态要有样式 |
| `.icon-btn` | 仅图标的方形按钮 |
| `.input` `.select` `.textarea` | 表单控件统一样式 |
| `.checkbox` | 复选框 |
| `.table` `.table th` `.table td` `.table tr.selected` `.table tr:hover` | 列表视图表格 |
| `.grid` `.grid .tile` `.grid .tile.selected` `.grid .tile-thumb` `.grid .tile-name` | 网格视图 |
| `.breadcrumb` `.breadcrumb a` `.breadcrumb .sep` | 面包屑 |
| `.toolbar` `.toolbar .spacer` | 视图内工具条 |
| `.badge` `.badge-warn` `.badge-ok` `.badge-err` | 小徽标（日志级别等） |
| `.progress` `.progress .bar` `.progress-label` | 上传进度条 |
| `.modal` `.modal .modal-head` `.modal .modal-body` `.modal .modal-foot` `.modal-mask` | 弹窗 |
| `.empty-state` `.empty-state svg` | 空列表占位 |
| `.toast` `.toast-info` `.toast-error` `.toast-success` `.toast .toast-close` | Toast |
| `.skeleton` | 加载占位 |
| `.sort-active` `.sort-asc` `.sort-desc` | 表头排序指示 |
| `.stat-grid` `.stat-item` `.stat-block` `.stat-value` `.stat-label` `.stat-note` `.usage-bar` `.usage-bar .fill` | 关于页统计（数值在上、标签在下的卡片） |
| `.pager` | 分页控件 |
| `.row-actions` `.row-actions .act` | 每行操作按钮组 |
| `.context-menu` `.context-menu button` | 右键菜单 |
| `.code-editor` | 文本编辑器（textarea 等宽字体） |
| `.mobile-open` 加在 `#app-shell` 上时侧栏在移动端展开 |

## CSS 变量（app.css 定义，两套主题）

```
:root { --bg --bg-soft --panel --border --text --text-dim --accent --accent-2
        --danger --success --warn --radius --shadow --sidebar-w }
@media (prefers-color-scheme: dark) { ... }
html[data-theme="light"] { ... }   /* 手动覆盖 */
html[data-theme="dark"]  { ... }
```
`#btn-theme` 在 `html` 上设置 `data-theme="light|dark"`，无值则跟随系统。app.js 用 `localStorage['gwd-theme']` 记忆。

## 图标

只用内联 SVG（16/20px，`stroke="currentColor"`，`fill="none"`）。index.html 中把常用图标写成
`<svg>` 直接用；app.js 中动态生成的行内图标可复用 `<symbol>`：index.html 必须提供
`<svg style="display:none"><symbol id="i-folder">…</symbol><symbol id="i-file">…</symbol>
<symbol id="i-image">…</symbol><symbol id="i-upload">…</symbol><symbol id="i-download">…</symbol>
<symbol id="i-trash">…</symbol><symbol id="i-search">…</symbol><symbol id="i-logs">…</symbol>
<symbol id="i-about">…</symbol><symbol id="i-edit">…</symbol><symbol id="i-move">…</symbol>
<symbol id="i-copy">…</symbol><symbol id="i-rename">…</symbol><symbol id="i-new">…</symbol>
<symbol id="i-grid">…</symbol><symbol id="i-list">…</symbol><symbol id="i-close">…</symbol>
<symbol id="i-menu">…</symbol><symbol id="i-restore">…</symbol><symbol id="i-logout">…</symbol>
<symbol id="i-theme">…</symbol><symbol id="i-check">…</symbol><symbol id="i-home">…</symbol>
<symbol id="i-refresh">…</symbol><symbol id="i-export">…</symbol><symbol id="i-info">…</symbol></svg>`
app.js 通过 `<svg class="ic"><use href="#i-folder"/></svg>` 引用。`.ic` 类需在 CSS 中定义尺寸。

## 行为约定

- 路由：`#/files/<urlencoded path>`、`#/search`、`#/trash`、`#/logs`、`#/about`。
- 所有 API 调用统一走 app.js 里的 `api()` 包装；401 时清空状态并显示 `#login-view`。
- 破坏性操作必须走 `confirmDialog()`（渲染在 `#modal-root`）。
- 错误必须走 `toast(msg, 'error')`（追加到 `#toast-root`，4 秒自动消失，可手动关闭）。
- 上传进度渲染为 `.progress > .bar`（`style.width` 百分比）。
- 拖拽上传：文件拖入 `#view-root` 时显示 `#drop-overlay`，松手后隐藏并上传。
- 移动端：`<html>` 上由 CSS 媒体查询把侧栏收成抽屉，`#btn-menu` 切换 `.mobile-open`。
