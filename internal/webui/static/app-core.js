/* app-core.js — GoWebDav 管理界面核心库（window.UI）
 * 契约见 docs/UI_JS_API.md 与 docs/UI_CONTRACT.md。
 * 纯 ES2020 浏览器脚本，无模块、无框架、无外部依赖。
 * 除 window.UI 与 DOMContentLoaded 上的 UI.boot() 外无全局副作用。
 */
(function () {
  'use strict';

  // ---------- 内部状态 ----------
  var booted = false;            // boot() 幂等标记
  var uiState = '';              // '' | 'login' | 'app'
  var viewsRegistered = false;   // Views.register 只调用一次
  var routes = [];               // [{prefix, handler}]，按前缀长度降序
  var routeCbs = [];             // UI.onRoute 回调
  var modalStack = [];           // 打开中的弹窗（栈顶响应 Esc）
  var knownDirs = { '/': true }; // 上传时已确认存在的目录缓存
  var boundMap = new WeakMap();  // boot 事件重复绑定防护

  // ---------- 基础工具 ----------
  function el(id) {
    return document.getElementById(String(id == null ? '' : id).replace(/^#/, ''));
  }
  function q(sel, root) { return (root || document).querySelector(sel); }
  function qa(sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); }

  // HTML 转义：一切用户数据（文件名等）写入字符串模板前必须经过它
  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }

  // 字符串 -> DOM（取第一个元素子节点）；调用方须自行保证内插数据已 esc()
  function h(html) {
    var t = document.createElement('template');
    t.innerHTML = String(html == null ? '' : html);
    return t.content.firstElementChild || null;
  }

  function bindOnce(node, ev, fn) {
    if (!node) return;
    var per = boundMap.get(node);
    if (!per) { per = {}; boundMap.set(node, per); }
    if (per[ev]) return;
    per[ev] = true;
    node.addEventListener(ev, fn);
  }

  function lsGet(k) { try { return localStorage.getItem(k); } catch (e) { return null; } }
  function lsSet(k, v) { try { localStorage.setItem(k, v); } catch (e) { /* 忽略隐私模式异常 */ } }

  function show(id, visible) {
    var node = el(id);
    if (node) node.classList.toggle('hidden', !visible);
    return node;
  }

  // ---------- 事件总线 ----------
  var busListeners = {};
  var bus = {
    on: function (name, fn) {
      (busListeners[name] || (busListeners[name] = [])).push(fn);
      return function () { bus.off(name, fn); };
    },
    off: function (name, fn) {
      var arr = busListeners[name];
      if (!arr) return;
      var i = arr.indexOf(fn);
      if (i >= 0) arr.splice(i, 1);
    },
    emit: function (name, payload) {
      var arr = (busListeners[name] || []).slice();
      for (var i = 0; i < arr.length; i++) {
        try { arr[i](payload); } catch (e) { console.error('bus[' + name + ']', e); }
      }
    }
  };

  function debounce(fn, ms) {
    var timer = null;
    return function () {
      var self = this, args = arguments;
      clearTimeout(timer);
      timer = setTimeout(function () { timer = null; fn.apply(self, args); }, ms || 0);
    };
  }

  // ---------- 格式化 ----------
  function fmtSize(bytes) {
    var n = Number(bytes);
    if (!isFinite(n) || n < 0) n = 0;
    var units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'], i = 0;
    while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
    if (i === 0) return String(Math.round(n)) + ' B';
    var s = n.toFixed(1);
    if (s.slice(-2) === '.0') s = s.slice(0, -2);
    return s + ' ' + units[i];
  }

  function toDate(v) {
    if (!v) return null;
    var d = (v instanceof Date) ? v : new Date(v);
    return isNaN(d.getTime()) ? null : d;
  }

  function fmtDate(iso, opts) {
    var d = toDate(iso);
    if (!d) return '';
    try {
      return new Intl.DateTimeFormat('zh-CN', opts || {
        year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false
      }).format(d);
    } catch (e) { return d.toLocaleString('zh-CN'); }
  }

  function fmtDateShort(iso) {
    return fmtDate(iso, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });
  }

  function timeAgo(iso) {
    var d = toDate(iso);
    if (!d) return '';
    var s = (Date.now() - d.getTime()) / 1000;
    if (s < 0 || s > 30 * 86400) return fmtDateShort(d);
    if (s < 45) return '刚刚';
    var m = s / 60;
    if (m < 60) return Math.max(1, Math.floor(m)) + ' 分钟前';
    var hh = m / 60;
    if (hh < 24) return Math.floor(hh) + ' 小时前';
    return Math.floor(hh / 24) + ' 天前';
  }

  // 内联 SVG symbol 引用（symbol 由 index.html 提供）
  function icon(name, cls) {
    var id = String(name || 'file');
    var sym = id.indexOf('i-') === 0 ? id : 'i-' + id;
    var c = cls || '';
    if (id === 'folder-empty') c = (c ? c + ' ' : '') + 'folder-empty';
    return '<svg class="ic' + (c ? ' ' + esc(c) : '') + '" aria-hidden="true" focusable="false"><use href="#' + esc(sym) + '"></use></svg>';
  }

  // 依据 FileEntry 选择 symbol 名；isPdf 无专用 symbol，回退为 file
  function fileIcon(entry) {
    if (!entry) return 'file';
    if (entry.isDir) return 'folder';
    if (entry.isImage) return 'image';
    if (entry.isPdf) return 'file';
    if (entry.isText) return 'edit';
    var ext = String(entry.ext || '').toLowerCase();
    if (ext === '.md' || ext === '.log' || ext === '.csv') return 'edit';
    return 'file';
  }

  // ---------- URL / API ----------
  function fullUrl(path) {
    var p = String(path || '/');
    if (p.charAt(0) !== '/') p = '/' + p;
    if (!/^\/api(\/|$)/.test(p)) p = '/api' + p;
    return p;
  }

  // 拼 /api/... ?query；忽略 undefined/null/'' 值
  function apiUrl(path, params) {
    var url = fullUrl(path), parts = [];
    if (params && typeof params === 'object') {
      Object.keys(params).forEach(function (k) {
        var v = params[k];
        if (v === undefined || v === null || v === '') return;
        parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(v));
      });
    }
    if (!parts.length) return url;
    return url + (url.indexOf('?') >= 0 ? '&' : '?') + parts.join('&');
  }

  // fetch 封装：对象 body 自动 JSON；credentials same-origin；
  // 204/空体 -> null；非 2xx 抛 Error(message/code/status)；401 先调 UI.onUnauthorized()
  async function api(path, opts) {
    opts = opts || {};
    var headers = Object.assign({}, opts.headers || {});
    var body;
    if (opts.formData !== undefined && opts.formData !== null) {
      body = opts.formData; // multipart 边界由浏览器设置，勿手写 Content-Type
    } else if (opts.body !== undefined && opts.body !== null) {
      if (typeof opts.body === 'object' && !(opts.body instanceof FormData) &&
          typeof opts.body !== 'string' && !ArrayBuffer.isView(opts.body)) {
        headers['Content-Type'] = headers['Content-Type'] || 'application/json';
        body = JSON.stringify(opts.body);
      } else {
        body = opts.body;
      }
    }
    var res = await fetch(fullUrl(path), {
      method: opts.method || 'GET',
      headers: headers,
      body: body,
      credentials: 'same-origin'
    });
    if (!res.ok) {
      var code = 'http_' + res.status;
      var message = res.statusText || ('HTTP ' + res.status);
      try {
        var j = await res.json();
        if (j && j.error) {
          if (j.error.code) code = j.error.code;
          if (j.error.message) message = j.error.message;
        }
      } catch (e) { /* 错误体非 JSON 时使用状态文本 */ }
      if (res.status === 401 && typeof UI.onUnauthorized === 'function') UI.onUnauthorized();
      var err = new Error(message);
      err.code = code;
      err.status = res.status;
      throw err;
    }
    if (opts.raw) return res; // 原始 Response（下载/流式场景）
    if (res.status === 204 || res.status === 205) return null;
    var text = await res.text();
    if (!text) return null;
    try { return JSON.parse(text); } catch (e) { return text; }
  }

  // ---------- Toast ----------
  function toast(msg, type) {
    var root = el('toast-root');
    var text = msg == null ? '' : String(msg);
    if (!root) {
      if (type === 'error') console.error(text);
      return null;
    }
    type = type || 'info';
    var node = h('<div class="toast toast-' + esc(type) + '" role="status"><span class="toast-text"></span>' +
      '<button type="button" class="toast-close icon-btn" aria-label="关闭">' + icon('close') + '</button></div>');
    if (!node) return null;
    var span = q('span', node);
    if (span) span.textContent = text; // 用户数据走 textContent，不走 innerHTML
    while (root.children.length >= 6) root.removeChild(root.firstChild);
    root.appendChild(node);
    var kill = function () {
      if (!node.parentNode) return;
      node.classList.add('toast-out');
      setTimeout(function () { if (node.parentNode) node.remove(); }, 250);
    };
    var timer = setTimeout(kill, type === 'error' ? 8000 : 4000);
    var btn = q('.toast-close', node);
    if (btn) btn.addEventListener('click', function () { clearTimeout(timer); kill(); });
    return node;
  }

  // ---------- Modal / Confirm / Prompt / Alert ----------
  function modal(opts) {
    opts = opts || {};
    var root = el('modal-root');
    var noop = { close: function () { }, el: null };
    if (!root) return noop;
    root.classList.remove('hidden');

    var mask = document.createElement('div');
    mask.className = 'modal-mask';
    var card = h('<div class="modal" role="dialog" aria-modal="true">' +
      '<div class="modal-head"><span class="modal-title"></span>' +
      '<button type="button" class="icon-btn modal-x" aria-label="关闭">' + icon('close') + '</button></div>' +
      '<div class="modal-body"></div></div>');
    if (!card) return noop;
    if (opts.wide) card.classList.add('modal-wide');
    if (opts.class) String(opts.class).split(/\s+/).filter(Boolean).forEach(function (c) { card.classList.add(c); });
    var titleSpan = q('.modal-title', card);
    if (titleSpan) titleSpan.textContent = opts.title || '';

    var bodyEl = q('.modal-body', card);
    if (opts.body instanceof HTMLElement) bodyEl.appendChild(opts.body);
    else if (opts.body != null) bodyEl.innerHTML = String(opts.body); // 字符串视为受控 HTML（含 esc 后的数据）

    if (opts.foot instanceof HTMLElement) {
      card.appendChild(opts.foot);
    }

    mask.appendChild(card);
    root.appendChild(mask);

    var closed = false;
    var api2 = { close: close, el: card };
    function close() {
      if (closed) return;
      closed = true;
      document.removeEventListener('keydown', onKey);
      if (mask.parentNode) mask.remove();
      var i = modalStack.indexOf(api2);
      if (i >= 0) modalStack.splice(i, 1);
      if (!q('.modal-mask', root)) root.classList.add('hidden');
      if (typeof opts.onClose === 'function') {
        try { opts.onClose(); } catch (e) { console.error('onClose', e); }
      }
    }
    function onKey(e) {
      if (e.key === 'Escape' && modalStack[modalStack.length - 1] === api2) close();
    }
    // 仅点击遮罩本身关闭，卡片内点击不冒成关闭
    mask.addEventListener('click', function (e) { if (e.target === mask) close(); });
    var x = q('.modal-x', card);
    if (x) x.addEventListener('click', close);
    document.addEventListener('keydown', onKey);
    modalStack.push(api2);
    return api2;
  }

  function confirmDialog(opts) {
    opts = opts || {};
    return new Promise(function (resolve) {
      var settled = false;
      var finish = function (v) { if (!settled) { settled = true; resolve(v); } };
      var foot = h('<div class="modal-foot">' +
        '<button type="button" class="btn btn-ghost" data-act="cancel">取消</button>' +
        '<button type="button" class="btn ' + (opts.danger ? 'btn-danger' : 'btn-primary') + '" data-act="ok">' +
        esc(opts.okText || '确定') + '</button></div>');
      var m = modal({
        title: opts.title || '确认操作',
        body: '<p>' + esc(opts.message || '') + '</p>',
        foot: foot,
        onClose: function () { finish(false); }
      });
      if (!m.el) { resolve(false); return; }
      var okBtn = foot && foot.querySelector('[data-act="ok"]');
      var noBtn = foot && foot.querySelector('[data-act="cancel"]');
      if (noBtn) noBtn.addEventListener('click', function () { finish(false); m.close(); });
      if (okBtn) {
        okBtn.addEventListener('click', function () { finish(true); m.close(); });
        okBtn.focus();
      }
    });
  }

  function promptDialog(opts) {
    opts = opts || {};
    return new Promise(function (resolve) {
      var settled = false;
      var finish = function (v) { if (!settled) { settled = true; resolve(v); } };
      // 用 DOM API + textContent 构建，标签文本可安全包含任意字符
      var form = document.createElement('form');
      if (opts.label) {
        var lab = document.createElement('label');
        lab.className = 'prompt-label';
        lab.textContent = opts.label;
        form.appendChild(lab);
      }
      var input = document.createElement('input');
      input.type = 'text';
      input.className = 'input';
      input.autocomplete = 'off';
      if (opts.value != null) input.value = String(opts.value);
      if (opts.placeholder) input.placeholder = String(opts.placeholder);
      form.appendChild(input);
      var foot = h('<div class="modal-foot">' +
        '<button type="button" class="btn btn-ghost" data-act="cancel">取消</button>' +
        '<button type="button" class="btn btn-primary" data-act="ok">' + esc(opts.okText || '确定') + '</button></div>');
      var m = modal({
        title: opts.title || '请输入',
        body: form,
        foot: foot,
        onClose: function () { finish(null); }
      });
      if (!m.el) { resolve(null); return; }
      // Enter 提交（form submit），取消返回 null
      form.addEventListener('submit', function (e) { e.preventDefault(); finish(input.value); m.close(); });
      var okBtn = foot && foot.querySelector('[data-act="ok"]');
      var noBtn = foot && foot.querySelector('[data-act="cancel"]');
      if (noBtn) noBtn.addEventListener('click', function () { finish(null); m.close(); });
      if (okBtn) okBtn.addEventListener('click', function () { finish(input.value); m.close(); });
      input.focus();
      input.select();
    });
  }

  function alertDialog(opts) {
    opts = opts || {};
    var foot = h('<div class="modal-foot"><button type="button" class="btn btn-primary" data-act="ok">知道了</button></div>');
    var m = modal({
      title: opts.title || '提示',
      body: '<p>' + esc(opts.message || '') + '</p>',
      foot: foot
    });
    var okBtn = foot && foot.querySelector('[data-act="ok"]');
    if (okBtn) okBtn.addEventListener('click', function () { m.close(); });
    return m;
  }

  // ---------- 选择状态（跨视图共享） ----------
  function clearSelection() {
    UI.selected.length = 0; // 原地清空，保持引用稳定
    bus.emit('selection', UI.selected);
  }

  // ---------- 文件选择器 ----------
  function pickNative(id, map) {
    return new Promise(function (resolve) {
      var input = el(id);
      if (!input) { resolve([]); return; }
      var cleanup = function () {
        input.removeEventListener('change', onChange);
        input.removeEventListener('cancel', onCancel);
      };
      function onChange() {
        var files = Array.prototype.slice.call(input.files || []);
        cleanup();
        var out = files.map(map || function (f) { return f; });
        input.value = ''; // 复位以便重复选中同一文件
        resolve(out);
      }
      function onCancel() { cleanup(); resolve([]); }
      input.addEventListener('change', onChange);
      input.addEventListener('cancel', onCancel);
      input.click();
    });
  }
  function dirOfRelPath(rp) {
    var s = String(rp || '').replace(/\\/g, '/');
    var i = s.lastIndexOf('/');
    return i < 0 ? '' : s.slice(0, i);
  }
  function pickerFiles() { return pickNative('picker-file', null); }
  function pickerDir() {
    return pickNative('picker-dir', function (f) {
      return { file: f, subPath: dirOfRelPath(f.webkitRelativePath) };
    });
  }

  // ---------- 拖拽上传（webkitGetAsEntry 递归目录） ----------
  function walkEntry(entry, prefix) {
    prefix = String(prefix || '');
    return new Promise(function (resolve) {
      var out = [];
      if (!entry) { resolve(out); return; }
      if (entry.isFile) {
        entry.file(function (f) {
          if (f) out.push({ file: f, subPath: prefix.replace(/\/+$/, '') });
          resolve(out);
        }, function () { resolve(out); });
        return;
      }
      if (!entry.isDirectory) { resolve(out); return; }
      var dirPrefix = prefix + entry.name + '/';
      var reader = entry.createReader();
      var collected = [];
      var readBatch = function () {
        reader.readEntries(async function (ents) {
          if (!ents.length) {
            var parts = await Promise.all(collected.map(function (en) { return walkEntry(en, dirPrefix); }));
            resolve(parts.reduce(function (a, b) { return a.concat(b); }, []));
          } else {
            collected = collected.concat(ents);
            readBatch(); // 目录需分批读取直至为空
          }
        }, function () { resolve([]); });
      };
      readBatch();
    });
  }

  function dataTransferHasFiles(e) {
    var dt = e.dataTransfer;
    if (!dt) return false;
    if (dt.items && dt.items.length) {
      for (var i = 0; i < dt.items.length; i++) {
        if (dt.items[i].kind === 'file') return true;
      }
      return false;
    }
    return !!(dt.files && dt.files.length);
  }

  function dropZone(rootEl, onFiles) {
    if (!rootEl || typeof onFiles !== 'function') return;
    var depth = 0;
    var setOverlay = function (v) { show('drop-overlay', v); };
    // #drop-overlay 是 body 直属兄弟节点，落点在其上不会冒泡到 rootEl，需单独绑定
    var overlay = el('drop-overlay');
    if (overlay) {
      bindOnce(overlay, 'dragover', function (e) {
        if (!dataTransferHasFiles(e)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = 'copy';
      });
      bindOnce(overlay, 'drop', function (e) {
        if (!dataTransferHasFiles(e)) return;
        e.preventDefault();
        depth = 0;
        setOverlay(false);
        collectDrop(e.dataTransfer, onFiles);
      });
    }
    rootEl.addEventListener('dragenter', function (e) {
      if (!dataTransferHasFiles(e)) return;
      e.preventDefault();
      depth++;
      setOverlay(true);
    });
    rootEl.addEventListener('dragover', function (e) {
      if (!dataTransferHasFiles(e)) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'copy';
    });
    rootEl.addEventListener('dragleave', function () {
      depth--;
      if (depth <= 0) { depth = 0; setOverlay(false); }
    });
    rootEl.addEventListener('drop', function (e) {
      if (!dataTransferHasFiles(e)) return;
      e.preventDefault();
      depth = 0;
      setOverlay(false);
      collectDrop(e.dataTransfer, onFiles);
    });
  }

  // 收集一次拖放：优先 webkitGetAsEntry 递归目录，缺失时回退 item.getAsFile()/files
  function collectDrop(dt, onFiles) {
    if (!dt) return;
    var entries = [];
    // webkitGetAsEntry 必须在 drop 事件内同步取
    if (dt.items && dt.items.length && typeof dt.items[0].webkitGetAsEntry === 'function') {
      for (var i = 0; i < dt.items.length; i++) {
        if (dt.items[i].kind !== 'file') continue;
        var en = dt.items[i].webkitGetAsEntry();
        if (en) entries.push(en);
      }
    }
    if (entries.length) {
      Promise.all(entries.map(function (en) { return walkEntry(en, ''); }))
        .then(function (parts) {
          var list = parts.reduce(function (a, b) { return a.concat(b); }, []);
          if (!list.length) list = fallbackFiles(dt);
          onFiles(list);
        })
        .catch(function (ex) { console.error('walkEntry', ex); toast('读取拖拽目录失败', 'error'); });
      return;
    }
    var list = [];
    if (dt.items && dt.items.length) {
      for (var j = 0; j < dt.items.length; j++) {
        if (dt.items[j].kind !== 'file') continue;
        var f = typeof dt.items[j].getAsFile === 'function' ? dt.items[j].getAsFile() : null;
        if (f) list.push({ file: f, subPath: '' });
      }
    }
    if (!list.length) list = fallbackFiles(dt);
    onFiles(list);
  }

  // 无 webkitGetAsEntry 时的回退：getAsFile / dataTransfer.files
  function fallbackFiles(dt) {
    var files = Array.prototype.slice.call(dt.files || []);
    return files.map(function (f) { return { file: f, subPath: '' }; });
  }

  // ---------- XHR 上传 ----------
  function xhrUploadOne(url, file, overwrite, onProgress, idx) {
    return new Promise(function (resolve, reject) {
      var xhr = new XMLHttpRequest();
      var fd = new FormData();
      fd.append('file', file, file.name); // 字段名固定为 file
      xhr.open('POST', url);
      xhr.withCredentials = true; // Cookie 会话，与 fetch same-origin 对齐
      xhr.upload.onprogress = function (e) {
        if (typeof onProgress === 'function' && e.lengthComputable) {
          onProgress(idx, e.loaded, e.total, file.name);
        }
      };
      xhr.onload = function () {
        var body = null;
        if (xhr.responseText) {
          try { body = JSON.parse(xhr.responseText); } catch (e) { body = null; }
        }
        if (xhr.status >= 200 && xhr.status < 300) {
          if (body && body.failed && body.failed.length) {
            var fErr = new Error(String(body.failed[0].error || '上传被拒绝'));
            fErr.name = file.name;
            reject(fErr);
            return;
          }
          if (typeof onProgress === 'function') onProgress(idx, file.size, file.size, file.name);
          resolve(body);
          return;
        }
        var code = 'http_' + xhr.status;
        var message = (body && body.error && body.error.message) || xhr.statusText || ('HTTP ' + xhr.status);
        if (body && body.error && body.error.code) code = body.error.code;
        if (xhr.status === 401 && typeof UI.onUnauthorized === 'function') UI.onUnauthorized();
        var err = new Error(message);
        err.code = code;
        err.status = xhr.status;
        reject(err);
      };
      xhr.onerror = function () { reject(new Error('网络错误')); };
      xhr.onabort = function () { reject(new Error('已取消')); };
      xhr.send(fd);
    });
  }

  function joinPath(p, name) {
    p = String(p || '/');
    if (p.length > 1 && p.charAt(p.length - 1) === '/') p = p.slice(0, -1);
    return p === '/' ? '/' + name : p + '/' + name;
  }

  // 逐级创建文件夹上传缺失的子目录；409/bad_request 视作已存在
  async function ensureDirs(dir, subPath) {
    var cur = dir;
    var segs = String(subPath || '').split('/').filter(Boolean);
    for (var i = 0; i < segs.length; i++) {
      cur = joinPath(cur, segs[i]);
      if (knownDirs[cur]) continue;
      try {
        await api('/mkdir', { method: 'POST', body: { path: cur } });
        knownDirs[cur] = true;
      } catch (ex) {
        if (ex && (ex.status === 409 || ex.code === 'conflict' || ex.code === 'bad_request')) {
          knownDirs[cur] = true;
        } else {
          throw ex;
        }
      }
    }
    return cur;
  }

  // files: [{file, subPath}]，逐个 XHR 上传，返回 {ok, failed}
  async function uploadFiles(targetDir, files, onProgress, overwrite) {
    var list = Array.prototype.slice.call(files || []);
    var result = { ok: 0, failed: [] };
    if (!list.length) return result;
    var dir = String(targetDir || '/');
    if (dir.charAt(0) !== '/') dir = '/' + dir;
    var ow = overwrite ? 1 : 0;
    for (var i = 0; i < list.length; i++) {
      var item = list[i] || {};
      var file = item.file || item; // 容忍直接传 File
      if (!file || typeof file.size !== 'number') {
        result.failed.push({ name: String((item && item.name) || '未知文件'), error: '无效文件' });
        continue;
      }
      var subPath = String(item.subPath || '').replace(/\\/g, '/').replace(/^\/+|\/+$/g, '');
      try {
        var dest = subPath ? await ensureDirs(dir, subPath) : dir;
        var url = apiUrl('/upload', { path: dest, overwrite: ow });
        await xhrUploadOne(url, file, ow, onProgress, i);
        result.ok++;
        bus.emit('upload:file', { name: file.name, dir: dest, index: i });
      } catch (ex) {
        result.failed.push({ name: file.name, error: (ex && ex.message) || String(ex) });
      }
    }
    bus.emit('upload:done', result);
    return result;
  }

  // ---------- 路由 ----------
  function normHash(hv) {
    var p = String(hv || '');
    if (p.charAt(0) === '#') p = p.slice(1);
    if (p.charAt(0) !== '/') p = '/' + p;
    return p;
  }
  function decodeSafe(s) {
    try { return decodeURIComponent(s); } catch (e) { return s; }
  }
  function route(prefix, handler) {
    routes.push({ prefix: normHash(prefix), handler: handler });
    routes.sort(function (a, b) { return b.prefix.length - a.prefix.length; }); // 最长前缀优先
  }
  function onRoute(fn) { if (typeof fn === 'function') routeCbs.push(fn); }

  function stripSlash(s) {
    return s.length > 1 ? s.replace(/\/+$/, '') : s;
  }
  function prefixMatches(routeP, cur) {
    if (routeP === cur) return true;
    if (stripSlash(routeP) === stripSlash(cur)) return true; // #/files 也命中 #/files/
    var p = routeP.charAt(routeP.length - 1) === '/' ? routeP : routeP + '/';
    return cur.indexOf(p) === 0;
  }
  function highlight(prefix) {
    var view = normHash(prefix).split('/')[1] || '';
    qa('.nav-item').forEach(function (a) {
      a.classList.toggle('active', a.getAttribute('data-view') === view);
    });
  }
  function dispatch() {
    var cur = normHash(location.hash || '#/');
    if (!isAuthed()) { showLogin(); return; }
    registerViews(); // Views 可能晚于 boot 才出现
    for (var i = 0; i < routes.length; i++) {
      var r = routes[i];
      if (!prefixMatches(r.prefix, cur)) continue;
      var rest = cur.slice(r.prefix.length).replace(/^\/+/, '');
      var segs = rest ? rest.split('/').map(decodeSafe) : [];
      highlight(r.prefix);
      var shell = el('app-shell');
      if (shell) shell.classList.remove('mobile-open'); // 移动端导航后收起抽屉
      routeCbs.forEach(function (fn) {
        try { fn(r.prefix, segs, cur); } catch (e) { console.error('onRoute', e); }
      });
      try {
        r.handler(segs);
      } catch (e) {
        console.error('路由渲染失败', e);
        toast('页面渲染出错：' + (e.message || e), 'error');
      }
      return;
    }
  }
  function navigate(hash) {
    var target = String(hash || '#/');
    if (target.charAt(0) !== '#') target = '#' + target;
    if (location.hash === target) dispatch();
    else location.hash = target;
  }

  // #/files/... -> 解码后的当前路径，默认 '/'；支持 #/files、#/files/ 两种形态
  function currentPathOf() {
    var cur = normHash(location.hash || '');
    if (cur.indexOf('/files/') !== 0 && cur !== '/files') return '/';
    var rest = stripSlash(cur).slice(7).replace(/^\/+/, '');
    if (!rest) return '/';
    var joined = rest.split('/').map(decodeSafe).join('/').replace(/\/{2,}/g, '/');
    return joined.charAt(0) === '/' ? joined : '/' + joined;
  }

  // ---------- 会话与壳层 ----------
  function isAuthed() { return !!(UI.session && UI.session.authed); }

  function registerViews() {
    if (viewsRegistered) return;
    var V = window.Views;
    if (V && typeof V.register === 'function') {
      viewsRegistered = true;
      try { V.register(UI); } catch (e) { console.error('Views.register', e); }
    }
  }

  function showLogin() {
    if (uiState === 'login') return;
    uiState = 'login';
    show('app-shell', false);
    show('login-view', true);
    var V = window.Views;
    if (V && typeof V.login === 'function') {
      try { V.login(); } catch (e) { console.error('Views.login', e); }
    }
    setTimeout(function () {
      var inp = document.getElementById('login-password');
      if (inp) inp.focus();
    }, 50);
  }

  function enterApp() {
    uiState = 'app';
    show('login-view', false);
    show('app-shell', true);
    registerViews();
    var cur = normHash(location.hash || '');
    if (cur === '/' || cur === '') navigate('#/files/');
    else dispatch();
  }

  function onUnauthorized() {
    UI.session = { authed: false };
    clearSelection();
    uiState = ''; // 允许重新进入登录视图并再次调 Views.login
    showLogin();
  }

  async function refreshSession() {
    var s = null;
    try { s = await api('/session'); } catch (e) { s = null; }
    UI.session = (s && typeof s === 'object') ? s : { authed: false };
    var bv = el('brand-version'); // 契约中的版本号占位
    if (bv) bv.textContent = UI.session.version ? ('v' + UI.session.version) : '';
    bus.emit('session', UI.session);
    return UI.session;
  }

  async function login(password) {
    await api('/login', { method: 'POST', body: { password: String(password == null ? '' : password) } });
    await refreshSession();
    if (!isAuthed()) throw new Error('登录失败');
    enterApp();
    return true;
  }

  async function logout() {
    try { await api('/logout', { method: 'POST' }); } catch (e) { /* 即使后端失败也要回到登录 */ }
    UI.session = { authed: false };
    clearSelection();
    uiState = '';
    showLogin();
  }

  // ---------- 主题 / 壳层接线 ----------
  function currentTheme() {
    var saved = lsGet('gwd-theme');
    // 'auto' | 'light' | 'dark'，默认 auto 跟随系统
    if (saved === 'light' || saved === 'dark' || saved === 'auto') return saved;
    return 'auto';
  }
  function applyTheme() {
    var saved = currentTheme();
    if (saved === 'auto') {
      document.documentElement.removeAttribute('data-theme'); // 跟随系统
    } else {
      document.documentElement.setAttribute('data-theme', saved);
    }
    // 同步更新主题按钮的 data-theme 属性（用于图标区分）和标题
    var t = el('btn-theme');
    if (t) {
      t.setAttribute('data-theme', saved);
      t.title = saved === 'auto' ? '自动（跟随系统）' : (saved === 'dark' ? '深色模式' : '浅色模式');
    }
  }
  function toggleTheme() {
    var cur = currentTheme();
    if (cur === 'light') lsSet('gwd-theme', 'dark');
    else if (cur === 'dark') lsSet('gwd-theme', 'auto');
    else lsSet('gwd-theme', 'light');
    applyTheme();
  }

  function setViewTitle(str) {
    var t = el('topbar-title');
    if (t) t.textContent = str == null ? '' : String(str);
  }
  function setStatus(str) {
    var s = el('status-text');
    if (s) s.textContent = str == null ? '' : String(str);
  }
  // 注入 #topbar-actions；html 为已 esc 的字符串或元素，事件由调用方自行绑定
  function setTopbarActions(html) {
    var box = el('topbar-actions');
    if (!box) return;
    box.textContent = '';
    if (html == null) return;
    if (html instanceof HTMLElement) box.appendChild(html);
    else box.innerHTML = String(html);
  }

  async function wireShell() {
    applyTheme();
    bindOnce(el('btn-theme'), 'click', toggleTheme);
    bindOnce(el('btn-menu'), 'click', function () {
      var shell = el('app-shell');
      if (shell) shell.classList.toggle('mobile-open');
    });
    bindOnce(el('btn-logout'), 'click', function () { logout(); });
    // 移动端：点击遮罩/主内容区时自动收起侧边栏
    bindOnce(document, 'click', function (e) {
      var shell = el('app-shell');
      if (!shell || !shell.classList.contains('mobile-open')) return;
      var sidebar = el('sidebar');
      var menuBtn = el('btn-menu');
      if (sidebar && !sidebar.contains(e.target) && menuBtn && !menuBtn.contains(e.target)) {
        shell.classList.remove('mobile-open');
      }
    });
    // 登录表单 submit 绑定。Views.login() 仅在 showLogin() 内被调用，
    // 而启动路径可能直接展示登录视图，故此处为权威绑定；Views 侧用
    // dataset.gwdBound 幂等标记，两处不会重复触发。
    var form = el('login-form');
    if (form) {
      bindOnce(form, 'submit', async function (e) {
        e.preventDefault();
        var inp = el('login-password');
        var errBox = el('login-error');
        var btn = el('login-submit');
        if (errBox) errBox.classList.add('hidden');
        if (btn) btn.disabled = true;
        try {
          await login(inp ? inp.value : '');
          if (inp) inp.value = '';
        } catch (ex) {
          var msg = (ex && ex.message) || '登录失败';
          if (errBox) { errBox.textContent = msg; errBox.classList.remove('hidden'); }
          toast(msg, 'error');
        } finally {
          if (btn) btn.disabled = false;
        }
      });
    }
    // 防止拖拽文件落在页面其它位置时被浏览器直接打开
    document.addEventListener('dragover', function (e) { if (dataTransferHasFiles(e)) e.preventDefault(); });
    document.addEventListener('drop', function (e) { if (dataTransferHasFiles(e)) e.preventDefault(); });
    window.addEventListener('hashchange', dispatch);
  }

  async function boot() {
    if (booted) return;
    booted = true;
    await wireShell();
    try { await refreshSession(); } catch (e) { UI.session = { authed: false }; }
    if (isAuthed()) enterApp();
    else showLogin();
  }

  // ---------- 导出 ----------
  var UI = {};
  Object.assign(UI, {
    // 请求
    api: api,
    apiUrl: apiUrl,
    uploadFiles: uploadFiles,
    // 会话
    session: null,
    boot: boot,
    login: login,
    logout: logout,
    refreshSession: refreshSession,
    // 路由
    route: route,
    navigate: navigate,
    onRoute: onRoute,
    // 壳层
    setViewTitle: setViewTitle,
    setTopbarActions: setTopbarActions,
    setStatus: setStatus,
    el: el, q: q, qa: qa, h: h, esc: esc,
    fmtSize: fmtSize,
    fmtDate: fmtDate,
    fmtDateShort: fmtDateShort,
    timeAgo: timeAgo,
    icon: icon,
    fileIcon: fileIcon,
    // Toast / Modal
    toast: toast,
    confirm: confirmDialog,
    prompt: promptDialog,
    modal: modal,
    alert: alertDialog,
    // 其它
    bus: bus,
    debounce: debounce,
    selected: [],
    clearSelection: clearSelection,
    onUnauthorized: onUnauthorized,
    pickerFiles: pickerFiles,
    pickerDir: pickerDir,
    dropZone: dropZone,
    walkEntry: walkEntry
  });
  Object.defineProperty(UI, 'readonly', {
    get: function () { return !!(UI.session && UI.session.readonly === true); }
  });
  Object.defineProperty(UI, 'trashEnabled', {
    get: function () { return !!(UI.session && UI.session.trashEnabled === true); }
  });
  Object.defineProperty(UI, 'currentPath', {
    get: function () { return currentPathOf(); }
  });
  window.UI = UI;

  // 入口：契约允许的唯一副作用（DOMContentLoaded 上调用 boot）
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', function () { UI.boot(); });
  } else {
    UI.boot();
  }
})();
