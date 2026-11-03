/* app-views.js — 视图层：window.Views（仅依赖 window.UI，不直接 fetch） */
(function () {
  'use strict';

  var UI = null;                       // Views.register 注入
  var lastRenderAt = 0;                // 路由渲染时间戳（bus 清理钩子去重用）

  // 视图级共享状态
  var S = {
    mode: 'list',        // files 视图：list | grid（持久化 gwd-view-mode）
    sortKey: 'name',     // files 排序键：name | size | mtime
    sortDir: 1,          // 1 升序 / -1 降序
    dir: '/',            // 当前目录
    entries: [],         // 当前条目缓存（files / search 共用）
    lastIdx: -1,         // shift 选择锚点
    refresh: null,       // 当前视图的“刷新”函数
    cleanup: null        // 当前视图的清理函数（SSE 等）
  };

  /* ================= 通用小工具 ================= */

  function authOk() { return !!(UI && UI.session && UI.session.authed); }
  function esc(v) { return UI.esc(v === null || v === undefined ? '' : String(v)); }
  function rootEl() { return UI.el('view-root'); }
  function setRoot(html) { var r = rootEl(); if (r) r.innerHTML = html; return r; }
  function el(tag, cls) { var e = document.createElement(tag); if (cls) e.className = cls; return e; }

  function jpath(dir, name) {
    dir = dir || '/';
    return dir === '/' ? '/' + name : dir.replace(/\/+$/, '') + '/' + name;
  }
  function parentOf(p) {
    p = String(p || '/').replace(/\/+$/, '');
    var i = p.lastIndexOf('/');
    return i <= 0 ? '/' : p.slice(0, i);
  }
  function filesHash(p) { return '#/files/' + encodeURIComponent(p || '/'); }

  function skeleton(n) {
    var h = '<div class="skeleton-block">';
    for (var i = 0; i < (n || 6); i++) h += '<div class="skeleton" style="height:26px;margin:8px 0"></div>';
    return h + '</div>';
  }
  function emptyState(title, hint) {
    return '<div class="empty-state">' + UI.icon('info') +
      '<div class="empty-title">' + esc(title) + '</div>' +
      (hint ? '<div class="empty-hint">' + esc(hint) + '</div>' : '') + '</div>';
  }

  // 自然序、忽略大小写比较（数字段按数值）
  function natCmp(a, b) {
    a = String(a).toLowerCase(); b = String(b).toLowerCase();
    var i = 0, j = 0;
    while (i < a.length && j < b.length) {
      var da = a.charCodeAt(i) >= 48 && a.charCodeAt(i) <= 57;
      var db = b.charCodeAt(j) >= 48 && b.charCodeAt(j) <= 57;
      if (da && db) {
        var na = '', nb = '';
        while (i < a.length && a.charCodeAt(i) >= 48 && a.charCodeAt(i) <= 57) na += a.charAt(i++);
        while (j < b.length && b.charCodeAt(j) >= 48 && b.charCodeAt(j) <= 57) nb += b.charAt(j++);
        var d = Number(na) - Number(nb) || na.length - nb.length;
        if (d) return d > 0 ? 1 : -1;
      } else {
        if (a.charAt(i) !== b.charAt(j)) return a.charAt(i) < b.charAt(j) ? -1 : 1;
        i++; j++;
      }
    }
    return (a.length - i) - (b.length - j);
  }

  // 客户端排序：目录恒在前，同键以名称自然序兜底
  function sortEntries(list, key, dir) {
    var s = (list || []).slice();
    s.sort(function (a, b) {
      if (!!a.isDir !== !!b.isDir) return a.isDir ? -1 : 1;
      var d = 0;
      if (key === 'size') d = (a.size || 0) - (b.size || 0);
      else if (key === 'mtime') d = (Date.parse(a.mtime || 0) || 0) - (Date.parse(b.mtime || 0) || 0);
      if (!d) d = natCmp(a.name, b.name);
      return d * dir;
    });
    return s;
  }

  /* ================= 选择（UI.selected 存路径/id） ================= */

  function selArr() { return UI.selected || []; }
  function isSel(p) { return selArr().indexOf(p) >= 0; }
  function toggleSel(p) {
    var a = UI.selected, i = a.indexOf(p);
    if (i < 0) a.push(p); else a.splice(i, 1);
  }
  function setSel(list) {
    var a = UI.selected;
    a.length = 0;
    (list || []).forEach(function (x) { a.push(x); });
  }
  function clearSel() { if (UI.clearSelection) UI.clearSelection(); else setSel([]); }
  function refreshView() { if (S.refresh) S.refresh(); }

  function runCleanup() {
    if (S.cleanup) {
      var f = S.cleanup; S.cleanup = null;
      try { f(); } catch (e) { /* 忽略清理异常 */ }
    }
  }

  /* ================= 顶栏按钮 ================= */

  function topBtns(btns) {
    var html = (btns || []).map(function (b) {
      return '<button type="button" class="btn btn-sm" id="' + b.id + '">' +
        (b.icon ? UI.icon(b.icon) : '') + ' ' + esc(b.label) + '</button>';
    }).join('');
    UI.setTopbarActions(html);
    var c = UI.q('#topbar-actions') || document.body;
    (btns || []).forEach(function (b) {
      var e = UI.q('#' + b.id, c);
      if (e) e.addEventListener('click', b.fn);
    });
  }

  /* ================= 右键 / 更多 菜单（.context-menu） ================= */

  var ctxEl = null, ctxHideFn = null;
  function hideCtx() {
    if (ctxEl && ctxEl.parentNode) ctxEl.parentNode.removeChild(ctxEl);
    ctxEl = null;
    if (ctxHideFn) { document.removeEventListener('mousedown', ctxHideFn); ctxHideFn = null; }
  }
  function showCtx(x, y, items) {
    hideCtx();
    ctxEl = el('div', 'context-menu');
    items.forEach(function (it) {
      if (!it) return;
      var b = el('button'); b.type = 'button'; b.textContent = it.label;
      b.addEventListener('click', function () { hideCtx(); if (it.fn) it.fn(); });
      ctxEl.appendChild(b);
    });
    document.body.appendChild(ctxEl);
    var r = ctxEl.getBoundingClientRect();
    ctxEl.style.left = Math.max(4, Math.min(x, window.innerWidth - r.width - 8)) + 'px';
    ctxEl.style.top = Math.max(4, Math.min(y, window.innerHeight - r.height - 8)) + 'px';
    ctxHideFn = function (e) { if (ctxEl && !ctxEl.contains(e.target)) hideCtx(); };
    setTimeout(function () { if (ctxHideFn) document.addEventListener('mousedown', ctxHideFn); }, 0);
  }

  /* ================= 批量操作（files / search 共用） ================= */

  function reportDone(res, verb) {
    var done = (res && res.done) || [], failed = (res && res.failed) || [];
    if (failed.length) {
      UI.toast(verb + '：成功 ' + done.length + ' 项，失败 ' + failed.length +
        ' 项（' + (failed[0].error || failed[0].path || '') + '）', 'warn');
    } else {
      UI.toast(verb + '成功（' + done.length + ' 项）', 'success');
    }
  }

  // 下载：GET /api/download 直接链接（多选时逐个触发）
  function downloadPaths(paths) {
    paths = paths || [];
    if (!paths.length) return;
    if (paths.length > 30) UI.toast('一次最多直接下载 30 项，已取前 30 项', 'warn');
    paths.slice(0, 30).forEach(function (p, i) {
      setTimeout(function () {
        var a = el('a');
        a.href = UI.apiUrl('/api/download', { path: p });
        a.rel = 'noopener';
        document.body.appendChild(a); a.click();
        document.body.removeChild(a);
      }, i * 150);
    });
  }

  async function doDelete(paths) {
    if (!paths.length) return;
    var msg = '确定删除选中的 ' + paths.length + ' 项？' +
      (UI.trashEnabled ? '将移入回收站，可在回收站还原。' : '回收站未启用，将被永久删除，不可恢复。');
    if (!(await UI.confirm({ title: '删除', message: msg, okText: '删除', danger: true }))) return;
    try {
      var res = await UI.api('/api/delete', { method: 'POST', body: { paths: paths, permanent: false } });
      reportDone(res, '删除');
      clearSel(); refreshView();
    } catch (err) { UI.toast(err.message, 'error'); }
  }

  async function doRename(entry) {
    var name = await UI.prompt({ title: '重命名', label: '新名称', value: entry.name, placeholder: '仅名称，不含路径' });
    if (!name || name === entry.name) return;
    try {
      await UI.api('/api/rename', { method: 'POST', body: { path: entry.path, newName: name } });
      UI.toast('重命名成功', 'success'); refreshView();
    } catch (err) { UI.toast(err.message, 'error'); }
  }

  async function doMoveCopy(paths, mode) {
    if (!paths.length) return;
    var verb = mode === 'move' ? '移动' : '复制';
    var dest = await openDirPicker({
      title: verb + '到…（共 ' + paths.length + ' 项）',
      dest: S.dir || UI.currentPath || '/'
    });
    if (dest === null) return;
    async function run(overwrite) {
      var res = await UI.api(mode === 'move' ? '/api/move' : '/api/copy',
        { method: 'POST', body: { paths: paths, dest: dest, overwrite: overwrite } });
      reportDone(res, verb); clearSel(); refreshView();
    }
    try { await run(false); } catch (err) {
      if (err.status === 409 || err.code === 'conflict') {
        if (await UI.confirm({ title: '同名冲突', message: '目标目录已存在同名条目，是否覆盖？', okText: '覆盖', danger: true })) {
          try { await run(true); } catch (e2) { UI.toast(e2.message, 'error'); }
        }
      } else UI.toast(err.message, 'error');
    }
  }

  // 条目操作菜单（预览/编辑/下载/重命名/移动到/复制到/删除）
  function entryMenuItems(entry) {
    var items = [];
    items.push({ label: '预览', fn: function () { openPreview(entry); } });
    if (entry.canEdit && !UI.readonly) items.push({ label: '编辑', fn: function () { openEditor(entry); } });
    items.push({ label: '下载', fn: function () { downloadPaths([entry.path]); } });
    if (!UI.readonly) {
      items.push({ label: '重命名', fn: function () { doRename(entry); } });
      items.push({ label: '移动到…', fn: function () { doMoveCopy([entry.path], 'move'); } });
      items.push({ label: '复制到…', fn: function () { doMoveCopy([entry.path], 'copy'); } });
      items.push({ label: '删除', fn: function () { doDelete([entry.path]); } });
    }
    return items;
  }

  /* ================= 目录选择弹窗（移动/复制、懒加载） ================= */

  function openDirPicker(opts) {
    return new Promise(function (resolve) {
      var cur = opts.dest || '/';
      var dirs = [];
      var settled = false;
      function done(v) { if (!settled) { settled = true; resolve(v); } }

      var body = el('div');
      body.innerHTML =
        '<div class="toolbar dp-bar">' +
        '<button type="button" class="btn btn-sm" data-d="up">' + UI.icon('folder', 'folder-icon') + ' 上级</button>' +
        '<button type="button" class="btn btn-sm" data-d="mkdir">' + UI.icon('new') + ' 新建文件夹</button>' +
        '<div class="spacer"></div><code class="dp-cur"></code></div>' +
        '<div class="dp-list">' + skeleton(4) + '</div>';
      var foot = el('div');
      foot.innerHTML =
        '<button type="button" class="btn btn-primary" data-d="ok">移到此处</button>' +
        '<button type="button" class="btn" data-d="cancel">取消</button>';

      var m = UI.modal({ title: opts.title || '选择目录', body: body, foot: foot,
        onClose: function () { done(null); } });

      function load() {
        var listEl = UI.q('.dp-list', body);
        listEl.innerHTML = skeleton(4);
        UI.q('.dp-cur', body).textContent = '当前目录：' + cur;
        UI.api(UI.apiUrl('/api/list', { path: cur })).then(function (r) {
          cur = r.path || cur;
          dirs = sortEntries((r.entries || []).filter(function (e) { return e.isDir; }), 'name', 1);
          listEl.innerHTML = dirs.length
            ? dirs.map(function (d, i) {
                return '<button type="button" class="btn btn-ghost dp-row" data-i="' + i + '">' +
                  UI.icon('folder', 'folder-icon') + ' ' + esc(d.name) + '</button>';
              }).join('')
            : emptyState('没有子目录', '可直接移动到当前目录');
          UI.q('.dp-cur', body).textContent = '当前目录：' + cur;
        }).catch(function (err) {
          listEl.innerHTML = emptyState('加载失败', err.message);
          UI.toast(err.message, 'error');
        });
      }
      load();

      body.addEventListener('click', async function (e) {
        var row = e.target.closest('.dp-row');
        if (row) { cur = dirs[Number(row.dataset.i)].path; load(); return; }
        var b = e.target.closest('[data-d]');
        if (!b) return;
        if (b.dataset.d === 'up') { cur = parentOf(cur); load(); }
        if (b.dataset.d === 'mkdir') {
          var name = await UI.prompt({ title: '新建文件夹', label: '名称', placeholder: '新目录名' });
          if (!name) return;
          try {
            await UI.api('/api/mkdir', { method: 'POST', body: { path: jpath(cur, name) } });
            UI.toast('已创建', 'success'); load();
          } catch (err) { UI.toast(err.message, 'error'); }
        }
      });
      foot.addEventListener('click', function (e) {
        var b = e.target.closest('[data-d]');
        if (!b) return;
        if (b.dataset.d === 'cancel') { m.close(); }
        if (b.dataset.d === 'ok') { done(cur); m.close(); }
      });
    });
  }

  /* ================= 预览弹窗 ================= */

  function metaTable(e) {
    var rows = [
      ['名称', e.name], ['路径', e.path], ['大小', UI.fmtSize(e.size || 0)],
      ['修改时间', e.mtime ? UI.fmtDate(e.mtime) : '—'], ['MIME', e.mime || '—'],
      ['模式', e.mode || '—'], ['类型', e.isDir ? '目录' : '文件']
    ];
    return '<table class="table meta-table"><tbody>' + rows.map(function (r) {
      return '<tr><td class="k">' + esc(r[0]) + '</td><td>' + esc(r[1]) + '</td></tr>';
    }).join('') + '</tbody></table>';
  }

  function openPreview(entry) {
    var body = el('div', 'pv-body');
    var foot = el('div');
    foot.innerHTML =
      '<div class="pv-actions">' +
      '<button type="button" class="btn" data-f="dl" style="background:rgb(219,234,254);color:#1d4ed8;border:1px solid #93c5fd;border-radius:6px;">' + UI.icon('download') + ' 下载</button>' +
      '<button type="button" class="btn" data-f="copy" style="background:rgb(224,231,255);color:#4c1d95;border:1px solid #a78bfa;border-radius:6px;">' + UI.icon('copy') + ' 复制链接</button>' +
      '<button type="button" class="btn" data-f="close" style="background:#fee2e2;color:#b91c1c;border:1px solid #fca5a5;border-radius:6px;">关闭</button>' +
      '</div>';
    var m = UI.modal({ title: '预览：' + entry.name, body: body, foot: foot, wide: true });
    foot.addEventListener('click', function (e) {
      var b = e.target.closest('[data-f]');
      if (!b) return;
      if (b.dataset.f === 'dl') downloadPaths([entry.path]);
      if (b.dataset.f === 'copy') {
        // 调用 /api/share 签发令牌，复制完整免登录分享链接
        UI.api(UI.apiUrl('/api/share'), { method: 'POST', body: JSON.stringify({ path: entry.path }) }).then(function (d) {
          if (d && d.token) {
            // 完整 URL：协议 + 域名 + 文件路径 + ?share=TOKEN，可直接在浏览器打开下载
            var origin = location.protocol + '//' + location.host;
            var shareUrl = origin + entry.path + '?share=' + d.token;
            copyText(shareUrl);
          } else {
            UI.toast('签发分享链接失败', 'warn');
          }
        }).catch(function (err) { UI.toast(err.message, 'error'); });
      }
      if (b.dataset.f === 'close') m.close();
    });

    var shareUrl = location.origin + entry.path;
    if (entry.isImage) {
      body.innerHTML = '<div class="pv-img-wrap"><img class="pv-img" loading="lazy" alt="" src="' + esc(shareUrl) + '"></div>';
    } else if (entry.isText && entry.canPreview) {
      body.innerHTML = skeleton(3);
      UI.api(UI.apiUrl('/api/text', { path: entry.path })).then(function (d) {
        if (d.binary || d.truncated) {
          body.innerHTML = '<div class="card">' + esc(d.binary ? '二进制文件，无法预览文本内容。' : '文件过大，内容被截断。') + '</div>' + metaTable(entry);
          return;
        }
        var pre = el('pre', 'code-editor');
        pre.textContent = d.content || '';
        body.innerHTML = '';
        body.appendChild(pre);
      }).catch(function (err) { body.innerHTML = metaTable(entry); UI.toast(err.message, 'error'); });
    } else {
      // 不能预览的文件：只显示元数据表格，底部留白，按钮已放在 footer
      body.innerHTML = metaTable(entry);
    }
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        UI.toast('链接已复制', 'success');
      }).catch(function () {
        fallbackCopy(text);
      });
    } else {
      fallbackCopy(text);
    }
  }

  function fallbackCopy(text) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.style.position = 'absolute';
    ta.style.left = '-9999px';
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand('copy');
      UI.toast('链接已复制', 'success');
    } catch (err) {
      UI.toast('复制失败，请手动复制', 'warn');
    }
    document.body.removeChild(ta);
  }

  /* ================= 编辑弹窗（Ctrl+S / 409 冲突处理） ================= */

  function openEditor(entry) {
    var wrap = el('div', 'ed-wrap');
    var foot = el('div');
    foot.innerHTML =
      '<span class="ed-hint">已保存</span><div class="spacer"></div>' +
      '<button type="button" class="btn btn-primary" data-f="save">保存</button>' +
      '<button type="button" class="btn" data-f="close">关闭</button>';
    var state = { dirty: false, ro: false, ta: null, etag: null, force: false, dead: false };

    var m = UI.modal({
      title: '编辑：' + entry.name, body: wrap, foot: foot, wide: true,
      onClose: function () {
        state.dead = true;
        if (state.dirty) UI.toast('编辑窗口关闭，未保存的修改已放弃', 'warn');
      }
    });
    var hintEl = UI.q('.ed-hint', foot);
    var saveBtn = UI.q('[data-f="save"]', foot);

    function hint() {
      hintEl.textContent = state.ro ? '只读' : (state.dirty ? '● 未保存' : '已保存');
      hintEl.classList.toggle('ed-dirty', state.dirty && !state.ro);
      saveBtn.disabled = state.ro;
    }

    function load() {
      wrap.innerHTML = skeleton(4);
      UI.api(UI.apiUrl('/api/text', { path: entry.path })).then(function (d) {
        if (state.dead) return;
        var ro = !!(d.binary || d.truncated);
        wrap.innerHTML = ro ? '<div class="card ed-notice">' +
          esc(d.binary ? '该文件为二进制内容，无法在线编辑，保存已禁用。' : '文件超过 2MB 被截断，无法在线编辑，保存已禁用。') + '</div>' : '';
        var ta = el('textarea', 'code-editor textarea');
        ta.spellcheck = false;
        ta.value = d.content || '';
        if (ro) ta.readOnly = true;
        wrap.appendChild(ta);
        state.ta = ta; state.etag = d.etag || null; state.ro = ro; state.dirty = false;
        ta.addEventListener('input', function () { if (!state.ro) { state.dirty = true; hint(); } });
        ta.addEventListener('keydown', function (e) {
          if ((e.ctrlKey || e.metaKey) && (e.key === 's' || e.key === 'S')) { e.preventDefault(); save(); }
        });
        hint();
      }).catch(function (err) {
        wrap.innerHTML = emptyState('加载失败', err.message);
        UI.toast(err.message, 'error');
      });
    }

    function save() {
      if (state.ro || !state.ta) return;
      UI.api('/api/text', {
        method: 'PUT',
        body: { path: entry.path, content: state.ta.value, etag: state.force ? undefined : state.etag }
      }).then(function (res) {
        state.force = false; state.dirty = false;
        // 保存后服务端 etag 已变：有返回则更新基线，否则置空跳过冲突检查
        state.etag = (res && res.etag) || null;
        hint();
        UI.toast('已保存', 'success'); refreshView();
      }).catch(function (err) {
        if (err.status === 409 || err.code === 'conflict') {
          UI.confirm({
            title: '保存冲突',
            message: '文件在服务端已被修改。「确定」= 强制覆盖；「取消」将重新加载最新内容。',
            okText: '强制覆盖', danger: true
          }).then(function (ok) {
            if (ok) { state.force = true; save(); } else load();
          });
        } else UI.toast(err.message, 'error');
      });
    }

    foot.addEventListener('click', function (e) {
      var b = e.target.closest('[data-f]');
      if (!b) return;
      if (b.dataset.f === 'save') save();
      if (b.dataset.f === 'close') m.close();
    });
    load();
  }

  /* ================= 文件视图 #/files/<path> ================= */

  function files() {
    if (!authOk()) return;
    try { S.mode = localStorage.getItem('gwd-view-mode') === 'grid' ? 'grid' : 'list'; } catch (e) {}
    S.dir = UI.currentPath || '/';
    clearSel(); S.lastIdx = -1;

    UI.setViewTitle('文件管理');
    topBtns([{ id: 'tb-refresh', icon: 'refresh', label: '刷新', fn: function () { fvLoad(); } }]);
    UI.setStatus('');

    var r = setRoot(
      '<div id="fwrap" class="files-wrap">' +
      '<div class="breadcrumb" id="fcrumb"></div>' +
      '<div class="toolbar" id="ftool">' + fvToolbarHtml() + '</div>' +
      '<div id="fup" class="hidden"></div>' +
      '<div id="fbody"></div>' +
      '</div>');
    var wrap = UI.el('fwrap');
    S.refresh = fvLoad;

    // 拖拽上传（readonly 时不绑定）
    if (!UI.readonly && UI.dropZone) {
      UI.dropZone(wrap, function (filesArg) { handleUpload(toPairs(filesArg)); });
    }

    wrap.addEventListener('click', fvClick);
    wrap.addEventListener('contextmenu', fvContext);
    UI.el('tb-sort').addEventListener('change', function (e) { S.sortKey = e.target.value; fvRender(); });
    fvLoad();
  }

  function fvToolbarHtml() {
    var ro = UI.readonly;
    var h = '';
    if (!ro) {
      h += '<button type="button" class="btn btn-sm" data-act="newdir">' + UI.icon('new') + ' 新建文件夹</button>';
      h += '<button type="button" class="btn btn-sm" data-act="newfile">' + UI.icon('new') + ' 新建文件</button>';
      h += '<button type="button" class="btn btn-sm" data-act="upload">' + UI.icon('upload') + ' 上传 ▾</button>';
    }
    h += '<div class="spacer"></div>';
    h += '<button type="button" class="btn btn-sm btn-ghost" data-act="mode" title="切换视图">' +
      UI.icon(S.mode === 'list' ? 'grid' : 'list') + ' ' + (S.mode === 'list' ? '网格' : '列表') + '</button>';
    h += '<select class="select" id="tb-sort" title="排序">' +
      '<option value="name"' + (S.sortKey === 'name' ? ' selected' : '') + '>按名称</option>' +
      '<option value="size"' + (S.sortKey === 'size' ? ' selected' : '') + '>按大小</option>' +
      '<option value="mtime"' + (S.sortKey === 'mtime' ? ' selected' : '') + '>按时间</option></select>';
    h += '<button type="button" class="btn btn-sm btn-ghost" data-act="order" title="升降序">' + (S.sortDir > 0 ? '升序 ↑' : '降序 ↓') + '</button>';
    if (!ro) {
      h += '<label class="selall"><input type="checkbox" class="checkbox" data-act="selall"> 全选</label>';
      h += '<span class="sel-count" id="fv-count"></span>';
      h += '<button type="button" class="btn btn-sm" data-act="bdl">' + UI.icon('download') + ' 下载</button>';
      h += '<button type="button" class="btn btn-sm" data-act="bmv">移动到</button>';
      h += '<button type="button" class="btn btn-sm" data-act="bcp">复制到</button>';
      h += '<button type="button" class="btn btn-sm btn-danger" data-act="bdel">' + UI.icon('trash') + ' 删除</button>';
    }
    return h;
  }

  function fvSorted() { return sortEntries(S.entries, S.sortKey, S.sortDir); }

  function fvCrumbHtml() {
    var p = S.dir === '/' ? '' : S.dir;
    var segs = p.split('/').filter(Boolean);
    var acc = '';
    var h = '<a href="' + esc(filesHash('/')) + '" class="crumb-home">' + UI.icon('home') + ' 根目录</a>';
    segs.forEach(function (s) {
      acc += '/' + s;
      h += '<span class="sep">/</span><a href="' + esc(filesHash(acc)) + '">' + esc(s) + '</a>';
    });
    return h;
  }

  async function fvLoad() {
    var body = UI.el('fbody');
    if (!body) return;
    body.innerHTML = skeleton(8);
    UI.api(UI.apiUrl('/api/list', { path: S.dir })).then(function (r) {
      S.entries = r.entries || [];
      fvRender();
    }).catch(function (err) {
      S.entries = [];
      UI.el('fcrumb').innerHTML = fvCrumbHtml();
      body.innerHTML = emptyState('加载失败', err.message);
      UI.toast(err.message, 'error');
    });
  }

  function fvRender() {
    var crumb = UI.el('fcrumb'), body = UI.el('fbody');
    if (!body) return;
    crumb.innerHTML = fvCrumbHtml();
    var list = fvSorted();
    if (!list.length) {
      body.innerHTML = emptyState('这个文件夹是空的',
        UI.readonly ? '' : '把文件拖到这里，或点「上传」按钮');
    } else if (S.mode === 'grid') {
      body.innerHTML = '<div class="grid">' + list.map(fvTileHtml).join('') + '</div>';
    } else {
      body.innerHTML =
        '<table class="table"><thead><tr>' +
        '<th class="col-chk"></th>' +
        '<th class="th-sort" data-k="name">名称</th>' +
        '<th class="th-sort" data-k="size">大小</th>' +
        '<th class="th-sort" data-k="mtime">修改时间</th>' +
        '<th class="col-act">操作</th></tr></thead><tbody>' +
        list.map(fvRowHtml).join('') + '</tbody></table>';
      // 表头排序状态类
      UI.qa('.th-sort', body).forEach(function (th) {
        th.classList.toggle('sort-active', th.dataset.k === S.sortKey);
        th.classList.toggle('sort-asc', th.dataset.k === S.sortKey && S.sortDir > 0);
        th.classList.toggle('sort-desc', th.dataset.k === S.sortKey && S.sortDir < 0);
      });
    }
    fvPaint();
  }

  function fvRowHtml(e) {
    var i = S.entries.indexOf(e);
    var acts = '<div class="row-actions">' +
      (e.canPreview ? '<button type="button" class="btn btn-sm btn-ghost act" data-act="prev" data-i="' + i + '">预览</button>' : '') +
      (e.canEdit && !UI.readonly ? '<button type="button" class="btn btn-sm btn-ghost act" data-act="edit" data-i="' + i + '">编辑</button>' : '') +
      '<button type="button" class="btn btn-sm btn-ghost act" data-act="dl" data-i="' + i + '">下载</button>' +
      (!UI.readonly ? '<button type="button" class="btn btn-sm btn-ghost act" data-act="more" data-i="' + i + '">⋯</button>' : '') +
      '</div>';
    return '<tr data-i="' + i + '"' + (isSel(e.path) ? ' class="selected"' : '') + '>' +
      (UI.readonly ? '' : '<td class="col-chk"><input type="checkbox" class="checkbox" data-act="chk" data-i="' + i + '"' + (isSel(e.path) ? ' checked' : '') + '></td>') +
      '<td class="cell-name"><span class="name-cell">' + UI.icon(UI.fileIcon(e), e.isDir ? 'folder-icon' : '') + '<span class="nm">' + esc(e.name) + '</span></span></td>' +
      '<td class="cell-size">' + (e.isDir ? '—' : esc(UI.fmtSize(e.size || 0))) + '</td>' +
      '<td class="cell-mtime">' + esc(e.mtime ? UI.fmtDate(e.mtime) : '—') + '</td>' +
      '<td class="col-act">' + acts + '</td></tr>';
  }

  function fvTileHtml(e) {
    var i = S.entries.indexOf(e);
    var thumb = UI.icon(UI.fileIcon(e), e.isDir ? 'folder-icon' : '');
    if (e.thumbUrl) {
      thumb += '<img class="tile-thumb-img" loading="lazy" alt="" src="' + esc(e.thumbUrl) + '" onerror="this.remove()">';
    }
    return '<div class="tile" data-i="' + i + '"' + (isSel(e.path) ? ' selected' : '') + '">' +
      '<div class="tile-thumb">' + thumb + '</div>' +
      '<div class="tile-name">' +
      (UI.readonly ? '' : '<input type="checkbox" class="checkbox" data-act="chk" data-i="' + i + '"' + (isSel(e.path) ? ' checked' : '') + '>') +
      esc(e.name) + '</div></div>';
  }

  // 只更新选中态与批量按钮，避免整表重渲染
  function fvPaint() {
    var sel = selArr();
    UI.qa('tr[data-i],.tile[data-i]', rootEl()).forEach(function (n) {
      var e = S.entries[Number(n.dataset.i)];
      if (!e) return;
      var on = isSel(e.path);
      n.classList.toggle('selected', on);
      var cb = UI.q('input[data-act="chk"]', n);
      if (cb) cb.checked = on;
    });
    var cnt = UI.el('fv-count');
    if (cnt) cnt.textContent = sel.length ? '已选 ' + sel.length + ' 项' : '';
    UI.qa('[data-act^="b"]', UI.el('ftool')).forEach(function (b) { b.disabled = !sel.length; });
    var all = UI.q('[data-act="selall"]', UI.el('ftool'));
    if (all) all.checked = sel.length > 0 && sel.length === S.entries.length;
    UI.setStatus(S.dir + ' · 共 ' + S.entries.length + ' 项' + (sel.length ? ' · 已选 ' + sel.length : ''));
  }

  // 单击选择：checkbox / Ctrl / Shift / 单选
  function fvPick(i, e) {
    var ent = S.entries[i];
    if (!ent) return;
    var order = fvSorted().map(function (x) { return S.entries.indexOf(x); });
    if (e.shiftKey && S.lastIdx >= 0) {
      var a = order.indexOf(S.lastIdx), b = order.indexOf(i);
      if (a < 0) a = b;
      if (a > b) { var t = a; a = b; b = t; }
      order.slice(a, b + 1).forEach(function (k) {
        var p = S.entries[k] && S.entries[k].path;
        if (p && !isSel(p)) UI.selected.push(p);
      });
    } else if (e.ctrlKey || e.metaKey) {
      toggleSel(ent.path); S.lastIdx = i;
    } else {
      setSel([ent.path]); S.lastIdx = i;
    }
    fvPaint();
  }

  // 双击检测（基于点击间隔，对触摸设备更可靠）
  var lastClick = { time: 0, path: '' };
  function fvDblclick(e) {
    var row = e.target.closest('tr[data-i],.tile[data-i]');
    if (!row) return;
    var ent = S.entries[Number(row.dataset.i)];
    if (!ent) return;
    if (ent.isDir) UI.navigate(filesHash(ent.path));
    else openPreview(ent);
  }

  // 单击处理：兼顾选择与基于时间的双击检测（Edge 设备仿真模式下 dblclick 可能不触发）
  var dblclickDelay = 300;
  function fvClick(e) {
    var th = e.target.closest('.th-sort');
    if (th) { // 表头排序
      if (S.sortKey === th.dataset.k) S.sortDir = -S.sortDir;
      else { S.sortKey = th.dataset.k; S.sortDir = 1; }
      fvRender(); return;
    }
    var actEl = e.target.closest('[data-act]');
    if (!actEl) { // 行/块空白处单击 = 选择 或 双击进入/预览
      var row0 = e.target.closest('tr[data-i],.tile[data-i]');
      if (row0) {
        var idx = Number(row0.dataset.i);
        var ent = S.entries[idx];
        var now = Date.now();
        if (ent && now - lastClick.time < dblclickDelay && lastClick.path === ent.path) {
          // 短时间内同一条目第二次点击，视为双击
          lastClick = { time: 0, path: '' };
          if (ent.isDir) UI.navigate(filesHash(ent.path));
          else openPreview(ent);
          return;
        }
        lastClick = { time: now, path: ent ? ent.path : '' };
        fvPick(idx, e);
      }
      return;
    }
    var act = actEl.dataset.act, i = Number(actEl.dataset.i), ent = S.entries[i];
    switch (act) {
      case 'chk': if (ent) { toggleSel(ent.path); fvPaint(); } return;
      case 'selall':
        if (selArr().length === S.entries.length) clearSel();
        else setSel(S.entries.map(function (x) { return x.path; }));
        fvPaint(); return;
      case 'mode':
        S.mode = S.mode === 'list' ? 'grid' : 'list';
        try { localStorage.setItem('gwd-view-mode', S.mode); } catch (er) {}
        UI.el('ftool').innerHTML = fvToolbarHtml();
        UI.el('tb-sort').addEventListener('change', function (ev) { S.sortKey = ev.target.value; fvRender(); });
        fvRender(); return;
      case 'order':
        S.sortDir = -S.sortDir;
        UI.el('ftool').innerHTML = fvToolbarHtml();
        UI.el('tb-sort').addEventListener('change', function (ev) { S.sortKey = ev.target.value; fvRender(); });
        fvRender(); return;
      case 'newdir': return fvNew(true);
      case 'newfile': return fvNew(false);
      case 'upload': {
        var r = actEl.getBoundingClientRect();
        showCtx(r.left, r.bottom, [
          { label: '上传文件…', fn: function () { UI.pickerFiles().then(function (fs) { handleUpload(toPairs(fs)); }); } },
          { label: '上传文件夹…', fn: function () { UI.pickerDir().then(function (p) { handleUpload(p); }); } }
        ]);
        return;
      }
      case 'prev': if (ent) openPreview(ent); return;
      case 'edit': if (ent) openEditor(ent); return;
      case 'dl': if (ent) downloadPaths([ent.path]); return;
      case 'more': if (ent) { var rr = actEl.getBoundingClientRect(); showCtx(rr.left, rr.bottom, entryMenuItems(ent)); } return;
      case 'bdl': return downloadPaths(selArr().slice());
      case 'bmv': return doMoveCopy(selArr().slice(), 'move');
      case 'bcp': return doMoveCopy(selArr().slice(), 'copy');
      case 'bdel': return doDelete(selArr().slice());
    }
  }

  function fvContext(e) {
    var row = e.target.closest('tr[data-i],.tile[data-i]');
    if (!row) return;
    e.preventDefault();
    var ent = S.entries[Number(row.dataset.i)];
    if (ent) {
      if (!isSel(ent.path)) setSel([ent.path]);
      fvPaint();
      showCtx(e.clientX, e.clientY, entryMenuItems(ent));
    }
  }

  async function fvNew(isDir) {
    var name = await UI.prompt({
      title: isDir ? '新建文件夹' : '新建文件',
      label: (isDir ? '文件夹' : '文件') + '名称',
      placeholder: isDir ? '例如 docs' : '例如 readme.md'
    });
    if (!name) return;
    try {
      await UI.api(isDir ? '/api/mkdir' : '/api/touch', { method: 'POST', body: { path: jpath(S.dir, name) } });
      UI.toast('已创建', 'success'); fvLoad();
    } catch (err) { UI.toast(err.message, 'error'); }
  }

  /* ---------- 上传面板 ---------- */

  function toPairs(x) {
    // 归一化为 [{file, subPath}]；接受 File[] 或 {file,subPath}[]
    return (x || []).map(function (f) { return (f && f.file) ? f : { file: f, subPath: '' }; })
      .filter(function (f) { return !!f.file; });
  }

  function handleUpload(pairs) {
    if (UI.readonly) { UI.toast('只读模式，无法上传', 'warn'); return; }
    if (!pairs.length) return;
    var panel = UI.el('fup');
    panel.className = 'card up-panel';
    panel.innerHTML = '<div class="toolbar"><strong>上传中（' + pairs.length + ' 个文件 → ' +
      esc(S.dir) + '）</strong><div class="spacer"></div><span class="dim">同名文件将被覆盖</span></div>' +
      pairs.map(function (p, i) {
        return '<div class="up-row" data-u="' + i + '">' +
          '<span class="up-name">' + esc(p.subPath || p.file.name) + '</span>' +
          '<div class="progress"><div class="bar" style="width:0%"></div></div>' +
          '<span class="progress-label">0%</span><span class="up-speed"></span></div>';
      }).join('');
    var st = [];
    function onProg(idx, loaded, total) {
      var row = UI.q('[data-u="' + idx + '"]', panel);
      if (!row) return;
      var pct = total > 0 ? Math.floor(loaded * 100 / total) : 0;
      UI.q('.bar', row).style.width = pct + '%';
      UI.q('.progress-label', row).textContent = pct + '%';
      var now = Date.now(), prev = st[idx];
      if (prev && now > prev.t) {
        var bps = (loaded - prev.l) * 1000 / (now - prev.t);
        UI.q('.up-speed', row).textContent = UI.fmtSize(Math.max(0, bps)) + '/s';
      }
      st[idx] = { l: loaded, t: now };
    }
    UI.uploadFiles(S.dir, pairs, onProg, true).then(function (res) {
      var failed = (res && res.failed) || [];
      if (failed.length) UI.toast('上传完成：失败 ' + failed.length + ' 个（' + (failed[0].error || failed[0].name || '') + '）', 'warn');
      else UI.toast('上传完成（' + pairs.length + ' 个）', 'success');
      setTimeout(function () { var p = UI.el('fup'); if (p) { p.className = 'hidden'; p.innerHTML = ''; } }, 2500);
      fvLoad();
    }).catch(function (err) { UI.toast(err.message, 'error'); fvLoad(); });
  }

  /* ================= 搜索视图 #/search ================= */

  function search() {
    if (!authOk()) return;
    clearSel(); S.lastIdx = -1;
    UI.setViewTitle('搜索');
    topBtns([]);

    var st = { total: 0, offset: 0, limit: 200, searched: false };
    setRoot(
      '<div class="card search-form"><div class="sf-vstack">' +
      '<label>关键字<input class="input" id="s-q" placeholder="支持 * ? 通配，留空匹配全部"></label>' +
      '<label>起始目录<input class="input" id="s-path" value="' + esc(UI.currentPath || '/') + '"></label>' +
      '<label>类型<select class="select" id="s-type"><option value="all">全部</option><option value="file">仅文件</option><option value="dir">仅目录</option></select></label>' +
      '<label>最小大小(MB)<input class="input" id="s-min" type="number" min="0" step="0.1" placeholder="0"></label>' +
      '<label>最大大小(MB)<input class="input" id="s-max" type="number" min="0" step="0.1" placeholder="不限"></label>' +
      '<label>修改时间起<input class="input" id="s-from" type="date"></label>' +
      '<label>修改时间止<input class="input" id="s-to" type="date"></label>' +
      '<label>排序<select class="select" id="s-sort"><option value="name">名称</option><option value="size">大小</option><option value="mtime">修改时间</option></select>' +
      '<select class="select" id="s-order"><option value="asc">升序</option><option value="desc">降序</option></select></label>' +
      '<div class="sf-btns"><button type="button" class="btn btn-primary" id="s-run">' + UI.icon('search') + ' 搜索</button></div>' +
      '</div></div>' +
      '<div id="s-body"></div>');

    function val(id) { var e = UI.el(id); return e ? e.value.trim() : ''; }

    function run(offset) {
      var params = {
        q: val('s-q') || undefined,
        path: val('s-path') || '/',
        type: val('s-type') || 'all',
        sort: val('s-sort') || 'name',
        order: val('s-order') || 'asc',
        limit: st.limit,
        offset: offset || 0
      };
      var mn = parseFloat(val('s-min')), mx = parseFloat(val('s-max'));
      if (!isNaN(mn) && mn > 0) params.minSize = Math.round(mn * 1048576);
      if (!isNaN(mx) && mx > 0) params.maxSize = Math.round(mx * 1048576);
      var from = val('s-from'), to = val('s-to');
      if (from) { var d1 = new Date(from + 'T00:00:00'); if (!isNaN(d1)) params.mtimeAfter = d1.toISOString(); }
      if (to) { var d2 = new Date(to + 'T23:59:59'); if (!isNaN(d2)) params.mtimeBefore = d2.toISOString(); }

      var body = UI.el('s-body');
      body.innerHTML = '<div class="card">' + skeleton(6) + '</div>';
      UI.api(UI.apiUrl('/api/search', params)).then(function (r) {
        st.total = r.total || 0; st.offset = params.offset; st.searched = true;
        S.entries = r.entries || [];
        renderResults(r);
      }).catch(function (err) {
        body.innerHTML = '<div class="card">' + emptyState('搜索失败', err.message) + '</div>';
        UI.toast(err.message, 'error');
      });
    }

    function renderResults(r) {
      var list = r.entries || [];
      var head =
        '<div class="toolbar s-res-bar">' +
        '<strong>共 ' + r.total + ' 条 · 耗时 ' + r.elapsedMs + ' ms</strong>' +
        (r.truncated ? '<span class="badge badge-warn">结果已截断，请缩小范围或翻页</span>' : '') +
        '<div class="spacer"></div>' +
        (UI.readonly ? '' : '<label class="selall"><input type="checkbox" class="checkbox" data-act="selall"> 全选</label>' +
          '<button type="button" class="btn btn-sm" data-act="bdl">下载</button>' +
          '<button type="button" class="btn btn-sm" data-act="bmv">移动到</button>' +
          '<button type="button" class="btn btn-sm btn-danger" data-act="bdel">删除</button>') +
        '</div>';
      var rows = list.map(function (e) {
        var i = S.entries.indexOf(e);
        return '<tr data-i="' + i + '"' + (isSel(e.path) ? ' class="selected"' : '') + '">' +
          (UI.readonly ? '' : '<td class="col-chk"><input type="checkbox" class="checkbox" data-act="chk" data-i="' + i + '"' + (isSel(e.path) ? ' checked' : '') + '></td>') +
          '<td>' + UI.icon(UI.fileIcon(e)) + ' ' + esc(e.name) + '</td>' +
          '<td class="dim cell-path">' + esc(parentOf(e.path)) + '</td>' +
          '<td>' + (e.isDir ? '—' : esc(UI.fmtSize(e.size || 0))) + '</td>' +
          '<td>' + esc(e.mtime ? UI.fmtDate(e.mtime) : '—') + '</td>' +
          '<td><div class="row-actions">' +
          (e.canPreview ? '<button type="button" class="btn btn-sm btn-ghost act" data-act="prev" data-i="' + i + '">预览</button>' : '') +
          '<button type="button" class="btn btn-sm btn-ghost act" data-act="dl" data-i="' + i + '">下载</button>' +
          '</div></td></tr>';
      }).join('');
      var table = list.length
        ? '<div class="card"><table class="table"><thead><tr>' +
          '<th class="col-chk"></th><th>名称</th><th>所在目录</th><th>大小</th><th>修改时间</th><th>操作</th>' +
          '</tr></thead><tbody>' + rows + '</tbody></table>' + pagerHtml(r) + '</div>'
        : '<div class="card">' + emptyState('没有匹配的结果', '调整关键字或起始目录再试') + '</div>';
      UI.el('s-body').innerHTML = '<div class="card search-res">' + head + table + '</div>';
      UI.setStatus('搜索：' + r.total + ' 条');
    }

    function pagerHtml(r) {
      var from = r.total === 0 ? 0 : st.offset + 1;
      var to = Math.min(st.offset + st.limit, r.total);
      return '<div class="pager">' +
        '<button type="button" class="btn btn-sm" data-act="pprev"' + (st.offset <= 0 ? ' disabled' : '') + '>上一页</button>' +
        '<span class="dim">第 ' + from + '–' + to + ' 条，共 ' + r.total + ' 条</span>' +
        '<button type="button" class="btn btn-sm" data-act="pnext"' + (to >= r.total ? ' disabled' : '') + '>下一页</button>' +
        '</div>';
    }

    UI.el('s-run').addEventListener('click', function () { clearSel(); run(0); });
    UI.el('s-q').addEventListener('keydown', function (e) { if (e.key === 'Enter') run(0); });

    UI.el('s-body').addEventListener('click', function (e) {
      var b = e.target.closest('[data-act]');
      var row = e.target.closest('tr[data-i]');
      var i = row ? Number(row.dataset.i) : -1;
      if (b) {
        var act = b.dataset.act;
        if (act === 'chk' && i >= 0) { toggleSel(S.entries[i].path); renderAgain(); return; }
        if (act === 'selall') {
          if (selArr().length === S.entries.length) clearSel();
          else setSel(S.entries.map(function (x) { return x.path; }));
          renderAgain(); return;
        }
        if (act === 'prev') { openPreview(S.entries[i]); return; }
        if (act === 'dl') { downloadPaths([S.entries[i].path]); return; }
        if (act === 'bdl') { downloadPaths(selArr().slice()); return; }
        if (act === 'bmv') { doMoveCopy(selArr().slice(), 'move'); return; }
        if (act === 'bdel') { doDelete(selArr().slice()); return; }
        if (act === 'pprev') { run(Math.max(0, st.offset - st.limit)); return; }
        if (act === 'pnext') { run(st.offset + st.limit); return; }
      }
      // 点击行跳转到其所在目录
      if (row && i >= 0 && !e.target.closest('button')) {
        UI.navigate(filesHash(parentOf(S.entries[i].path)));
      }
    });

    function renderAgain() {
      // 仅刷新选中态（避免重发请求）
      UI.qa('tr[data-i]', UI.el('s-body')).forEach(function (n) {
        var e = S.entries[Number(n.dataset.i)];
        if (!e) return;
        n.classList.toggle('selected', isSel(e.path));
        var cb = UI.q('input[data-act="chk"]', n);
        if (cb) cb.checked = isSel(e.path);
      });
    }

    S.refresh = function () { if (st.searched) run(st.offset); };
  }

  /* ================= 回收站视图 #/trash ================= */

  function trash() {
    if (!authOk()) return;
    clearSel();
    UI.setViewTitle('回收站');
    var items = [];

    setRoot('<div id="tr-root"><div class="card">' + skeleton(6) + '</div></div>');
    var rootBox = UI.el('tr-root');

    if (!UI.trashEnabled) {
      rootBox.innerHTML = '<div class="card"><div class="notice">' +
        '回收站功能已被服务器配置禁用（trashEnabled=false），删除的文件将被直接永久移除，无法还原。' +
        '</div></div>';
      UI.setStatus('回收站已禁用');
      topBtns([]);
      S.refresh = null;
      return;
    }

    topBtns([{ id: 'tr-refresh', icon: 'refresh', label: '刷新', fn: load }]);

    function remain(expiresAt) {
      var ms = (Date.parse(expiresAt) || 0) - Date.now();
      if (ms <= 0) return { text: '已过期，待清理', danger: true };
      var m = Math.floor(ms / 60000), h = Math.floor(m / 60), d = Math.floor(h / 24);
      var text = d > 0 ? d + ' 天 ' + (h % 24) + ' 小时' : (h > 0 ? h + ' 小时 ' + (m % 60) + ' 分' : m + ' 分钟');
      return { text: '剩余 ' + text, danger: d < 2 };
    }

    function load() {
      rootBox.innerHTML = '<div class="card">' + skeleton(6) + '</div>';
      UI.api('/api/trash').then(function (r) {
        items = r.items || [];
        render(r);
      }).catch(function (err) {
        rootBox.innerHTML = '<div class="card">' + emptyState('加载失败', err.message) + '</div>';
        UI.toast(err.message, 'error');
      });
    }
    S.refresh = load;

    function render(r) {
      var ro = UI.readonly;
      var head = '<div class="toolbar tr-bar">' +
        '<strong>共 ' + r.total + ' 项 · ' + esc(UI.fmtSize(r.size || 0)) + '</strong>' +
        ((UI.session && UI.session.trashRetentionDays) ? '<span class="badge">保留 ' + UI.session.trashRetentionDays + ' 天</span>' : '') +
        '<div class="spacer"></div>' +
        (ro ? '' : '<label class="selall"><input type="checkbox" class="checkbox" data-act="selall"> 全选</label>' +
          '<button type="button" class="btn btn-sm btn-primary" data-act="bst">' + UI.icon('restore') + ' 还原选中</button>' +
          '<button type="button" class="btn btn-sm btn-danger" data-act="bpurge">彻底删除</button>' +
          '<button type="button" class="btn btn-sm" data-act="clean">' + UI.icon('refresh') + ' 清理过期</button>' +
          '<button type="button" class="btn btn-sm btn-danger" data-act="empty">' + UI.icon('trash') + ' 清空回收站</button>') +
        '</div>';
      var rows = items.map(function (it, i) {
        var rem = remain(it.expiresAt);
        return '<tr data-i="' + i + '"' + (isSel(it.id) ? ' class="selected"' : '') + '">' +
          (ro ? '' : '<td class="col-chk"><input type="checkbox" class="checkbox" data-act="chk" data-i="' + i + '"' + (isSel(it.id) ? ' checked' : '') + '></td>') +
          '<td>' + UI.icon(it.isDir ? 'folder' : UI.fileIcon(it), it.isDir ? 'folder-icon' : '') + ' ' + esc(it.name) + '</td>' +
          '<td class="dim">' + esc(it.origPath) + '</td>' +
          '<td>' + (it.isDir ? '—' : esc(UI.fmtSize(it.size || 0))) + '</td>' +
          '<td>' + esc(it.deletedAt ? UI.fmtDate(it.deletedAt) : '—') + '</td>' +
          '<td><span class="badge ' + (rem.danger ? 'badge-warn' : '') + '">' + esc(rem.text) + '</span></td>' +
          '<td><div class="row-actions">' +
          (ro ? '' : '<button type="button" class="btn btn-sm btn-primary" data-act="rst" data-i="' + i + '">还原</button>' +
            '<button type="button" class="btn btn-sm btn-danger" data-act="purge" data-i="' + i + '">彻底删除</button>') +
          '</div></td></tr>';
      }).join('');
      var table = items.length
        ? '<div class="card"><table class="table trash-table"><thead><tr>' +
          '<th class="col-chk"></th><th>名称</th><th>原路径</th><th>大小</th><th>删除时间</th><th>剩余保留期</th><th>操作</th>' +
          '</tr></thead><tbody>' + rows + '</tbody></table></div>'
        : '<div class="card">' + emptyState('回收站是空的', '删除的文件会出现在这里，保留 ' + ((UI.session && UI.session.trashRetentionDays) || 30) + ' 天') + '</div>';
      rootBox.innerHTML = head + table;
      UI.setStatus('回收站：' + r.total + ' 项 · ' + UI.fmtSize(r.size || 0));
    }

    function post(url, body, verb) {
      if (UI.readonly) { UI.toast('只读模式，禁止此操作', 'warn'); return Promise.resolve(); }
      return UI.api(url, { method: 'POST', body: body }).then(function (res) {
        reportDone(res, verb); clearSel(); load();
      }).catch(function (err) { UI.toast(err.message, 'error'); });
    }

    rootBox.addEventListener('click', function (e) {
      var b = e.target.closest('[data-act]');
      if (!b) return;
      var act = b.dataset.act, i = Number(b.dataset.i), it = items[i];
      if (act === 'chk' && it) { toggleSel(it.id); render({ total: (items || []).length, size: sumSize() }); return; }
      if (act === 'selall') {
        if (selArr().length === items.length) clearSel();
        else setSel(items.map(function (x) { return x.id; }));
        render({ total: items.length, size: sumSize() }); return;
      }
      if (act === 'rst' && it) { post('/api/trash/restore', { ids: [it.id] }, '还原'); return; }
      if (act === 'bst') {
        var ids = selArr().slice();
        if (!ids.length) { UI.toast('请先勾选要还原的条目', 'warn'); return; }
        post('/api/trash/restore', { ids: ids }, '还原'); return;
      }
      if (act === 'purge' && it) {
        UI.confirm({ title: '彻底删除', message: '「' + it.name + '」将被永久删除，不可恢复。确定吗？', okText: '彻底删除', danger: true })
          .then(function (ok) { if (ok) post('/api/trash/delete', { ids: [it.id] }, '删除'); });
        return;
      }
      if (act === 'bpurge') {
        var ids2 = selArr().slice();
        if (!ids2.length) { UI.toast('请先勾选条目', 'warn'); return; }
        UI.confirm({ title: '彻底删除', message: '选中的 ' + ids2.length + ' 项将被永久删除，不可恢复。确定吗？', okText: '彻底删除', danger: true })
          .then(function (ok) { if (ok) post('/api/trash/delete', { ids: ids2 }, '删除'); });
        return;
      }
      if (act === 'empty') {
        UI.confirm({ title: '清空回收站', message: '回收站内全部条目将被永久删除，不可恢复。确定吗？', okText: '清空', danger: true })
          .then(function (ok) { if (ok) post('/api/trash/empty', {}, '清空'); });
        return;
      }
      if (act === 'clean') { post('/api/trash/clean', {}, '清理'); return; }
    });

    function sumSize() { return items.reduce(function (a, x) { return a + (x.size || 0); }, 0); }

    load();
  }

  /* ================= 日志视图 #/logs ================= */

  function logs() {
    if (!authOk()) return;
    UI.setViewTitle('日志');
    topBtns([]);
    clearSel();

    var L = {
      before: null, hasMore: false, auto: false, es: null,
      timer: null, delay: 1000, closed: false, count: 0
    };
    var MAX_ROWS = 2000;

    setRoot(
      '<div class="card logs-filter"><div class="toolbar">' +
      '<div class="logs-filter-row"><div class="logs-filter-label">级别</div><select class="select" id="lg-level">' +
      ['<option value="">全部</option>', '<option value="debug">debug</option>', '<option value="info">info</option>',
        '<option value="warn">warn</option>', '<option value="error">error</option>'].join('') + '</select></div>' +
      '<div class="logs-filter-row"><div class="logs-filter-label">关键字</div><input class="input" id="lg-q" placeholder="路径 / 消息 / IP"></div>' +
      '<button type="button" class="btn btn-sm" id="lg-refresh">' + UI.icon('refresh') + ' 刷新</button>' +
      '<label class="selall"><input type="checkbox" class="checkbox" id="lg-auto"> 自动刷新</label>' +
      '<div class="spacer"></div>' +
      '<a class="btn btn-sm btn-ghost" id="lg-csv" href="#" rel="noopener">' + UI.icon('export') + ' 导出 CSV</a>' +
      '<a class="btn btn-sm btn-ghost" id="lg-txt" href="#" rel="noopener">' + UI.icon('export') + ' 导出 TEXT</a>' +
      '</div></div>' +
      '<div class="card logs-body"><table class="table logs-table"><thead><tr>' +
      '<th>级别</th><th>时间</th><th>类型</th><th>方法</th><th>路径</th><th>状态</th>' +
      '<th>字节</th><th>耗时</th><th>客户端</th><th>消息</th>' +
      '</tr></thead><tbody id="lg-rows"></tbody></table>' +
      '<div class="pager"><button type="button" class="btn btn-sm" id="lg-more">加载更多</button>' +
      '<span class="dim" id="lg-info"></span></div></div>');

    var rowsEl = UI.el('lg-rows');

    function levelBadge(lv) {
      var cls = 'badge';
      if (lv === 'warn') cls += ' badge-warn';
      else if (lv === 'error') cls += ' badge-err';
      else if (lv === 'info') cls += ' badge-ok';
      return '<span class="' + cls + '">' + esc(lv || '') + '</span>';
    }
    function rowHtml(e) {
      return '<tr>' +
        '<td>' + levelBadge(e.level) + '</td>' +
        '<td class="dim">' + esc(e.time ? UI.fmtDate(e.time) : '—') + '</td>' +
        '<td>' + esc(e.kind || '') + '</td>' +
        '<td>' + esc(e.method || '') + '</td>' +
        '<td class="cell-path">' + esc(e.path || '') + '</td>' +
        '<td>' + esc(e.status == null ? '' : e.status) + '</td>' +
        '<td>' + esc(e.bytes == null ? '' : UI.fmtSize(e.bytes)) + '</td>' +
        '<td>' + esc(e.ms == null ? '' : e.ms + ' ms') + '</td>' +
        '<td class="dim">' + esc(e.remote || '') + '</td>' +
        '<td>' + esc(e.msg || '') + '</td></tr>';
    }
    function filters() {
      return { level: UI.el('lg-level').value || undefined, q: UI.el('lg-q').value.trim() || undefined };
    }
    function passFilter(e) { // SSE 前置数据本地过滤
      var f = filters();
      if (f.level && e.level !== f.level) return false;
      if (f.q) {
        var hay = (e.path || '') + ' ' + (e.msg || '') + ' ' + (e.remote || '') + ' ' + (e.method || '');
        if (hay.toLowerCase().indexOf(f.q.toLowerCase()) < 0) return false;
      }
      return true;
    }
    function updateExportLinks() {
      var f = filters();
      UI.el('lg-csv').href = UI.apiUrl('/api/logs', { format: 'csv', level: f.level, q: f.q, limit: 1000 });
      UI.el('lg-txt').href = UI.apiUrl('/api/logs', { format: 'text', level: f.level, q: f.q, limit: 1000 });
    }
    function load(reset) {
      if (reset) { L.before = null; L.count = 0; rowsEl.innerHTML = skeleton(8); }
      var params = filters();
      params.limit = 200;
      if (!reset && L.before != null) params.before = L.before;
      UI.api(UI.apiUrl('/api/logs', params)).then(function (r) {
        if (reset) rowsEl.innerHTML = '';
        var ents = r.entries || [];
        if (!ents.length && reset) rowsEl.innerHTML = '<tr class="lg-empty-row"><td colspan="10">' +
          emptyState('暂无日志', '') + '</td></tr>';
        rowsEl.insertAdjacentHTML('beforeend', ents.map(rowHtml).join(''));
        L.count += ents.length;
        L.hasMore = !!r.hasMore;
        if (r.nextBefore != null) L.before = r.nextBefore;
        UI.el('lg-more').style.display = L.hasMore ? '' : 'none';
        UI.el('lg-info').textContent = '已加载 ' + L.count + ' 条';
        updateExportLinks();
      }).catch(function (err) {
        rowsEl.innerHTML = '<tr class="lg-empty-row"><td colspan="10">' +
          emptyState('加载失败', err.message) + '</td></tr>';
        UI.toast(err.message, 'error');
      });
    }

    function connect() {
      if (L.closed || !L.auto) return;
      try {
        L.es = new EventSource(UI.apiUrl('/api/logs/stream'));
      } catch (e) { UI.toast('无法建立日志流', 'error'); return; }
      L.es.onopen = function () { L.delay = 1000; };
      L.es.onmessage = function (ev) {
        var e;
        try { e = JSON.parse(ev.data); } catch (er) { return; }
        if (!e || !passFilter(e)) return;
        if (rowsEl.querySelector('.lg-empty-row')) rowsEl.innerHTML = ''; // 清掉空态/错误占位行
        rowsEl.insertAdjacentHTML('afterbegin', rowHtml(e));
        while (rowsEl.children.length > MAX_ROWS) rowsEl.removeChild(rowsEl.lastChild);
      };
      L.es.onerror = function () { // 断开后指数退避重连
        if (L.es) { L.es.close(); L.es = null; }
        if (L.closed || !L.auto) return;
        clearTimeout(L.timer);
        L.timer = setTimeout(connect, L.delay);
        L.delay = Math.min(L.delay * 2, 30000);
      };
    }
    function disconnect() {
      if (L.timer) { clearTimeout(L.timer); L.timer = null; }
      if (L.es) { L.es.close(); L.es = null; }
    }
    // 路由离开时清理 SSE（同时由路由包装器和 bus 钩子触发，幂等）
    S.cleanup = function () { L.closed = true; disconnect(); };

    UI.el('lg-refresh').addEventListener('click', function () { load(true); });
    UI.el('lg-level').addEventListener('change', function () { load(true); });
    UI.el('lg-more').addEventListener('click', function () { load(false); });
    UI.el('lg-q').addEventListener('input', UI.debounce(function () { load(true); }, 350));
    UI.el('lg-auto').addEventListener('change', function (e) {
      L.auto = e.target.checked;
      if (L.auto) connect(); else disconnect();
      UI.toast(L.auto ? '自动刷新已开启' : '自动刷新已关闭', 'info');
    });

    load(true);
  }

  /* ================= 关于视图 #/about ================= */

  function about() {
    if (!authOk()) return;
    UI.setViewTitle('关于');
    topBtns([{ id: 'ab-refresh', icon: 'refresh', label: '刷新', fn: load }]);
    setRoot('<div id="ab-root"><div class="card">' + skeleton(5) + '</div></div>');

    function uptime(sec) {
      sec = sec || 0;
      var d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
      return (d ? d + ' 天 ' : '') + h + ' 小时 ' + m + ' 分';
    }
    function statBlock(label, value) {
      return '<div class="stat-block"><div class="stat-value">' + esc(value) + '</div>' +
        '<div class="stat-label">' + esc(label) + '</div></div>';
    }

    function load() {
      UI.api('/api/stats').then(function (r) {
        UI.el('ab-root').innerHTML = viewHtml(r);
        bind();
      }).catch(function (err) {
        UI.el('ab-root').innerHTML = '<div class="card">' + emptyState('加载失败', err.message) + '</div>';
        UI.toast(err.message, 'error');
      });
    }

    function viewHtml(r) {
      var disk = r.disk || {};
      var pct = disk.total ? Math.floor((disk.used || 0) * 100 / disk.total) : 0;
      var s = UI.session || {};
      var url = location.origin + (s.webdavPath || '/');
      var scan = r.scanning ? '<span class="badge badge-warn">正在首次扫描…</span>' : '';
      var h = '<div class="stat-grid">' +
        '<div class="stat-item">' +
          statBlock('磁盘用量', UI.fmtSize(disk.used || 0) + ' / ' + UI.fmtSize(disk.total || 0)) +
          '<div class="usage-bar"><div class="fill' + (pct >= 90 ? ' fill-err' : pct >= 75 ? ' fill-warn' : ' fill-ok') +
            '" style="width:' + pct + '%"></div></div>' +
          '<div class="stat-note">已用 ' + pct + '% · 剩余 ' + esc(UI.fmtSize(disk.free || 0)) + '</div>' +
        '</div>' +
        '<div class="stat-item">' +
          statBlock('目录数', r.dirCount == null ? '—' : String(r.dirCount)) +
          statBlock('文件数', r.fileCount == null ? '—' : String(r.fileCount)) +
          scan +
        '</div>' +
        '<div class="stat-item">' +
          statBlock('总大小', r.totalSize == null ? '—' : UI.fmtSize(r.totalSize)) +
          statBlock('回收站', r.trashCount == null ? '—' : r.trashCount + ' 项') +
          (r.trashSize ? '<div class="stat-note">' + esc(UI.fmtSize(r.trashSize)) + '</div>' : '') +
        '</div>' +
        '<div class="stat-item">' +
          statBlock('服务版本', r.version || s.version || '—') +
          statBlock('Go 版本', r.goVersion || '—') +
        '</div>' +
        '<div class="stat-item">' +
          statBlock('根目录', r.root || '—') +
          statBlock('只读模式', r.readonly ? '开启' : '关闭') +
        '</div>' +
        '<div class="stat-item">' +
          statBlock('运行时长', uptime(r.uptimeSec)) +
        '</div>' +
        '</div>';
      h += '<div class="card"><h3 class="about-h3">最近变更</h3>';
      if (r.recent && r.recent.length) {
        h += '<table class="table recent-table"><tbody>' +
          r.recent.slice(0, 10).map(function (e) {
            return '<tr><td>' + esc(e.name) + '</td><td class="dim">' + esc(e.path) + '</td>' +
              '<td><span class="badge">' + esc(e.op || '') + '</span></td>' +
              '<td class="dim">' + esc(UI.timeAgo(e.mtime)) + '</td></tr>';
          }).join('') + '</tbody></table>';
      } else {
        h += '<div class="empty-state" style="padding:24px;text-align:center"><p class="dim">暂无最近操作记录</p></div>';
      }
      h += '</div>';
      h += '<div class="card"><h3 class="about-h3">如何连接</h3>' +
        '<p>本服务与管理界面共用同一端口，WebDAV 地址：</p>' +
        '<div class="dav-url"><code id="ab-url">' + esc(url) + '</code>' +
        '<button type="button" class="btn btn-sm" id="ab-copy">' + UI.icon('copy') + ' 复制地址</button></div>' +
        '<table class="table howto"><tbody>' +
        '<tr><td>Windows</td><td>「此电脑」→ 映射网络驱动器 → 输入上面的地址（http 开头按提示添加受凭据的映射）</td></tr>' +
        '<tr><td>macOS</td><td>访达 → 前往 → 连接服务器 → 粘贴地址，使用登录密码连接</td></tr>' +
        '<tr><td>Linux (davfs2)</td><td><code>mount -t davfs ' + esc(url) + ' /mnt/dav</code>，凭据写入 /etc/davfs2/secrets</td></tr>' +
        '<tr><td>其它客户端</td><td>RaiDrive / Cyberduck / WinSCP 等：协议 WebDAV，端口与地址栏一致，用户名任意、密码同后台登录密码</td></tr>' +
        '</tbody></table>' +
        '<p class="dim about-tip">提示：服务与后台管理共用一个端口；只读模式下客户端无法写入。</p>' +
        '<div class="about-logout">' +
        '<button type="button" class="btn btn-danger" id="ab-logout">' + UI.icon('logout') + ' 退出登录</button>' +
        '</div>' +
        '</div>';
      return h;
    }

    function bind() {
      var c = UI.el('ab-copy');
      if (c) c.addEventListener('click', function () {
        var text = UI.el('ab-url').textContent;
        function fb() {
          var ta = el('textarea'); ta.value = text;
          document.body.appendChild(ta); ta.select();
          try { document.execCommand('copy'); UI.toast('地址已复制', 'success'); } catch (e) { UI.toast('复制失败，请手动选择复制', 'warn'); }
          document.body.removeChild(ta);
        }
        if (navigator.clipboard && navigator.clipboard.writeText) {
          navigator.clipboard.writeText(text).then(function () { UI.toast('地址已复制', 'success'); }, fb);
        } else fb();
      });
      var lo = UI.el('ab-logout');
      if (lo) lo.addEventListener('click', function () {
        UI.confirm({ title: '退出登录', message: '确定退出当前会话吗？', okText: '退出' })
          .then(function (ok) { if (ok) UI.logout(); });
      });
    }

    load();
  }

  /* ================= 登录视图（表单绑定，壳层显示由 UI.boot 负责） ================= */

  function login() {
    if (!UI) return;
    var f = UI.el('login-form');
    if (!f || f.dataset.gwdBound) return;
    f.dataset.gwdBound = '1';
    f.addEventListener('submit', function (e) {
      e.preventDefault();
      var pw = UI.el('login-password'), errBox = UI.el('login-error'), btn = UI.el('login-submit');
      function showErr(msg) {
        if (!errBox) return;
        errBox.textContent = msg;
        errBox.classList.remove('hidden');
      }
      if (!pw || !pw.value) { showErr('请输入密码'); return; }
      if (errBox) errBox.classList.add('hidden');
      if (btn) btn.disabled = true;
      UI.login(pw.value).then(function () {
        if (pw) pw.value = '';
      }).catch(function (err) {
        if (pw) pw.value = ''; // 失败清空密码
        showErr((err && err.status === 401) ? '密码错误' : (err.message || '登录失败'));
      }).then(function () {
        if (btn) btn.disabled = false;
      });
    });
  }

  /* ================= 路由注册 ================= */

  function go(hash, fn) {
    UI.route(hash, function (m) {
      runCleanup();          // 离开上一个视图：先做清理（关 SSE 等）
      lastRenderAt = Date.now();
      try { fn(m); } catch (err) {
        if (UI.toast) UI.toast(err.message, 'error');
      }
    });
  }

  function register(core) {
    UI = core;
    go('#/files/', files);
    go('#/search', search);
    go('#/trash', trash);
    go('#/logs', logs);
    go('#/about', about);
    login(); // 表单常驻，重复调用安全（已用 data 标记去重）
    // bus 路由变化事件兜底：若 B 端在渲染之后才派发，用时间戳跳过，避免误关当前视图清理器
    function busCleanup() {
      if (Date.now() - lastRenderAt < 100) return;
      runCleanup();
    }
    try {
      if (UI.bus && UI.bus.on) {
        UI.bus.on('route', busCleanup);
        UI.bus.on('route-change', busCleanup);
      }
    } catch (e) { /* bus 不可用时忽略 */ }
  }

  window.Views = {
    register: register,
    files: files,
    search: search,
    trash: trash,
    logs: logs,
    about: about,
    login: login
  };
})();
