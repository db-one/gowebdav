// goWebDav 2.0 端到端测试：管理 API + WebDAV 协议 + 路由区分
// 用法: node /tmp/e2e.mjs
const BASE = "http://127.0.0.1:18080";
let cookie = "";
let pass = 0, fail = 0;
const fails = [];

function ok(name, cond, extra = "") {
  if (cond) { pass++; console.log(`  ✓ ${name}`); }
  else { fail++; fails.push(name + (extra ? ` :: ${extra}` : "")); console.log(`  ✗ ${name} ${extra}`); }
}

async function req(path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {});
  if (cookie) headers["Cookie"] = cookie;
  if (opts.body && typeof opts.body === "object" && !(opts.body instanceof FormData) && !(opts.body instanceof Uint8Array)) {
    headers["Content-Type"] = headers["Content-Type"] || "application/json";
    opts.body = JSON.stringify(opts.body);
  }
  const res = await fetch(BASE + path, { ...opts, headers, redirect: "manual" });
  const sc = res.headers.get("set-cookie");
  if (sc) cookie = sc.split(";")[0];
  return res;
}

async function j(path, opts = {}) {
  const res = await req(path, opts);
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { data = { raw: text.slice(0, 200) }; }
  return { status: res.status, data, headers: res.headers, text };
}

// WebDAV 请求（不带会话 Cookie，仅 Basic —— 模拟真实客户端）
function dav(method, path, { body, headers = {}, user = "admin:secret", ua = "e2e-test-client" } = {}) {
  const h = { "User-Agent": ua, ...headers };
  if (user !== null) {
    h["Authorization"] = "Basic " + Buffer.from(user).toString("base64");
  }
  return fetch(BASE + path, { method, headers: h, body, redirect: "manual" });
}

console.log("\n=== A. 会话与认证 ===");
{
  let r = await j("/api/session");
  ok("session 未登录返回 200 authed:false", r.status === 200 && r.data?.authed === false, `got ${r.status} ${JSON.stringify(r.data)}`);

  r = await j("/api/login", { method: "POST", body: { password: "wrong" } });
  ok("错误密码 → 401", r.status === 401, `got ${r.status}`);

  r = await j("/api/login", { method: "POST", body: { password: "secret" } });
  ok("正确密码 → 204 + Cookie", r.status === 204 && cookie.includes("gwd_sid"), `got ${r.status} cookie=${cookie.slice(0, 20)}`);

  r = await j("/api/session");
  ok("登录后 session authed:true + 关键字段", r.status === 200 && r.data.authed === true &&
     r.data.readonly === false && r.data.trashEnabled === true && r.data.lang === "zh" &&
     typeof r.data.version === "string" && r.data.webdavPath === "/",
     JSON.stringify(r.data));

  // 未登录直接访问受保护接口
  const saved = cookie; cookie = "";
  r = await j("/api/list?path=/");
  ok("无会话访问 /api/list → 401", r.status === 401, `got ${r.status}`);
  cookie = saved;
}

console.log("\n=== B. 浏览器路由区分 ===");
{
  const res = await fetch(BASE + "/", { headers: { "User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/120 Safari/537.36", "Accept": "text/html" } });
  const html = await res.text();
  ok("GET / 浏览器 → 200 HTML 界面", res.status === 200 && html.includes("app-core.js") && html.includes("app-views.js"), `st=${res.status}`);
  const badRefs = ['src="http', "src='http", 'href="http', "href='http"].filter(t => html.includes(t));
  ok("HTML 无外部资源引用（离线可用）", badRefs.length === 0, badRefs.join(","));

  for (const asset of ["/app.css", "/app-core.js", "/app-views.js"]) {
    const a = await fetch(BASE + asset);
    const t = await a.text();
    ok(`静态资源 ${asset} → 200 (${t.length}B)`, a.status === 200 && t.length > 1000, `st=${a.status} len=${t.length}`);
  }

  const dirRes = await fetch(BASE + "/subdir", { headers: { "User-Agent": "Mozilla/5.0 Chrome/120", "Accept": "text/html,application/xhtml+xml" }, redirect: "manual" });
  ok("GET /subdir 浏览器 → 302 哈希路由", dirRes.status === 302 &&
     (dirRes.headers.get("location") || "").includes("#/files/subdir"),
     `st=${dirRes.status} loc=${dirRes.headers.get("location")}`);

  // DAV 方法 → WebDAV（未带 Basic 时应 401 而非界面）
  const pf = await dav("PROPFIND", "/", { user: null, ua: "Mozilla/5.0 Chrome" });
  ok("PROPFIND（浏览器 UA、无认证）→ 401 Basic challenge", pf.status === 401 &&
     (pf.headers.get("www-authenticate") || "").includes("Basic"), `st=${pf.status}`);

  // DAV UA 的 GET → WebDAV 目录列表语义（PROPFIND 才拿数据；GET 目录在 x/net/webdav 是 405）
  const davGet = await dav("OPTIONS", "/", {});
  ok("DAV UA OPTIONS → 200 + DAV 头", davGet.status === 200 && (davGet.headers.get("dav") || "").includes("1, 2"),
     `st=${davGet.status} dav=${davGet.headers.get("dav")}`);

  const forced = await dav("PROPFIND", "/?dav=1", { user: null, ua: "Mozilla/5.0 Chrome", headers: { Depth: "0" } });
  ok("?dav=1 强制走 DAV（401 challenge 而非 302/HTML）", forced.status === 401, `st=${forced.status}`);
}

console.log("\n=== C. WebDAV 协议（Basic 认证，模拟真实客户端）===");
{
  let r = await dav("PROPFIND", "/", { headers: { Depth: "1" } });
  let t = await r.text();
  ok("PROPFIND / → 207 Multi-Status", r.status === 207 && t.includes("multistatus"), `st=${r.status}`);
  ok("PROPFIND 列出 hello.txt 与 subdir", t.includes("hello.txt") && t.includes("subdir"));
  ok("PROPFIND 隐藏回收站目录", !t.includes("gowebdav_trash"));

  r = await dav("GET", "/hello.txt");
  ok("GET 文件 → 200 内容正确", r.status === 200 && (await r.text()).includes("hello webdav"), `st=${r.status}`);

  r = await dav("PUT", "/dav-put.txt", { body: "dav 内容测试" });
  ok("PUT 新文件 → 201", r.status === 201, `st=${r.status}`);
  r = await dav("GET", "/dav-put.txt");
  ok("GET 新 PUT 的文件", (await r.text()) === "dav 内容测试");

  r = await dav("MKCOL", "/davdir");
  ok("MKCOL 建目录 → 201", r.status === 201, `st=${r.status}`);
  r = await dav("PROPFIND", "/?Depth", { headers: { Depth: "1" } });
  t = await r.text();
  ok("MKCOL 后目录可见", t.includes("davdir"));

  r = await dav("MOVE", "/dav-put.txt", { headers: { Destination: "http://127.0.0.1:18080/subdir/dav-moved.txt" } });
  ok("MOVE → 201", r.status === 201, `st=${r.status}`);
  r = await dav("GET", "/subdir/dav-moved.txt");
  ok("MOVE 后目标可读", (await r.text()) === "dav 内容测试");

  r = await dav("COPY", "/subdir/dav-moved.txt", { headers: { Destination: "http://127.0.0.1:18080/dav-copy.txt" } });
  ok("COPY → 201", r.status === 201, `st=${r.status}`);
  r = await dav("GET", "/dav-copy.txt");
  ok("COPY 后副本可读", (await r.text()) === "dav 内容测试");

  r = await dav("DELETE", "/dav-copy.txt");
  ok("DELETE → 204", r.status === 204, `st=${r.status}`);
  r = await dav("GET", "/dav-copy.txt");
  ok("DELETE 后 404", r.status === 404, `st=${r.status}`);

  r = await dav("PROPFIND", "/", { headers: { Depth: "1" }, user: "admin:WRONG" });
  ok("错误 Basic 凭据 → 401", r.status === 401, `st=${r.status}`);

  r = await dav("PROPFIND", "/", { headers: { Depth: "1" }, user: "wronguser:secret" });
  ok("配置了用户名时非匹配用户名 → 401", r.status === 401, `st=${r.status}`);

  // ---- 死属性（PROPPATCH 自定义属性，上游原生文件系统不支持）----
  const SET_PROP = '<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:" xmlns:Z="urn:test:">' +
    '<D:set><D:prop><Z:Comment>标签值A</Z:Comment></D:prop></D:set></D:propertyupdate>';
  const GET_PROP = '<?xml version="1.0"?><D:propfind xmlns:D="DAV:" xmlns:Z="urn:test:">' +
    '<D:prop><Z:Comment/></D:prop></D:propfind>';
  const pp = (path) => dav("PROPPATCH", path, { headers: { "Content-Type": "application/xml" }, body: SET_PROP });
  const pf = (path) => dav("PROPFIND", path, { headers: { Depth: "0", "Content-Type": "application/xml" }, body: GET_PROP });

  r = await dav("PUT", "/prop-target.txt", { body: "props 目标" });
  ok("PUT 属性测试文件 → 201", r.status === 201, `st=${r.status}`);

  r = await pp("/prop-target.txt");
  let ppXml = await r.text();
  ok("PROPPATCH 设置死属性 → 207 且无 403", r.status === 207 && !ppXml.includes("403"),
     `st=${r.status} body=${ppXml.slice(0, 160)}`);

  r = await pf("/prop-target.txt");
  ok("PROPFIND 读回死属性", (await r.text()).includes("标签值A"));

  r = await dav("MOVE", "/prop-target.txt", { headers: { Destination: "http://127.0.0.1:18080/subdir/prop-moved.txt" } });
  ok("MOVE 属性文件 → 201", r.status === 201, `st=${r.status}`);
  r = await pf("/subdir/prop-moved.txt");
  ok("MOVE 后属性跟随目标", (await r.text()).includes("标签值A"));

  r = await pp("/davdir");
  ppXml = await r.text();
  ok("目录 PROPPATCH → 207 且无 403", r.status === 207 && !ppXml.includes("403"),
     `st=${r.status} body=${ppXml.slice(0, 160)}`);
  r = await pf("/davdir");
  ok("目录属性可读回", (await r.text()).includes("标签值A"));

  // 界面重命名同样保留属性（走 /api/rename）
  r = await j("/api/rename", { method: "POST", body: { path: "/subdir/prop-moved.txt", newName: "prop-renamed.txt" } });
  ok("API 重命名属性文件 → 200", r.status === 200, `st=${r.status} ${JSON.stringify(r.data)}`);
  r = await pf("/subdir/prop-renamed.txt");
  ok("重命名后属性保留", (await r.text()).includes("标签值A"));

  // 删除后属性必须清除（避免同名重建继承陈旧属性）
  r = await dav("DELETE", "/subdir/prop-renamed.txt");
  ok("删除属性文件 → 204", r.status === 204, `st=${r.status}`);
  r = await dav("PUT", "/subdir/prop-renamed.txt", { body: "fresh" });
  ok("同名重建 → 201", r.status === 201, `st=${r.status}`);
  r = await pf("/subdir/prop-renamed.txt");
  ok("重建后不残留旧属性", !(await r.text()).includes("标签值A"));
}

console.log("\n=== D. 回收站（WebDAV DELETE 应进回收站）===");
{
  // C 里 DAV DELETE 了 /dav-copy.txt —— 检查它进了回收站
  let r = await j("/api/trash");
  ok("DELETE /dav-copy.txt 进入回收站", r.status === 200 && r.data.items.some(i => i.name === "dav-copy.txt"),
     JSON.stringify(r.data.items?.map(i => i.name)));
  const item = r.data.items.find(i => i.name === "dav-copy.txt");

  r = await j("/api/trash/restore", { method: "POST", body: { ids: [item.id] } });
  ok("还原成功", r.status === 200 && r.data.done.length === 1, JSON.stringify(r.data));

  r = await j("/api/download?path=/dav-copy.txt");
  ok("还原后可下载", r.status === 200 && r.text === "dav 内容测试");

  // UI 删除（带 permanent）
  r = await j("/api/delete", { method: "POST", body: { paths: ["/dav-copy.txt"], permanent: false } });
  ok("UI 删除（非永久）→ 进回收站", r.status === 200 && r.data.done.length === 1, JSON.stringify(r.data));
  r = await j("/api/trash");
  ok("删除后回收站有该条目", r.data.items.some(i => i.name === "dav-copy.txt"));

  r = await j("/api/delete", { method: "POST", body: { paths: ["/hello.txt"], permanent: true } });
  ok("永久删除", r.status === 200 && r.data.done.length === 1, JSON.stringify(r.data));
  r = await j("/api/stat?path=/hello.txt");
  ok("永久删除后 404", r.status === 404, `st=${r.status}`);

  r = await j("/api/trash/empty", { method: "POST" });
  ok("清空回收站", r.status === 200 && r.data.ok === true, JSON.stringify(r.data));

  // 还原 hello.txt? 已永久删除，改从磁盘恢复测试文件
}

console.log("\n=== E. 文件管理 API ===");
{
  let r = await j("/api/list?path=/");
  ok("list / 返回 entries 数组 + parent null", r.status === 200 && Array.isArray(r.data.entries) && r.data.parent === null,
     `st=${r.status} parent=${r.data.parent}`);
  const names = r.data.entries.map(e => e.name);
  ok("list 排序（目录在前）", r.data.entries[0].isDir === true, JSON.stringify(r.data.entries.map(e => [e.name, e.isDir])));

  r = await j("/api/mkdir", { method: "POST", body: { path: "/新目录 测试" } });
  ok("mkdir 中文目录 → 201 + FileEntry", r.status === 201 && r.data.isDir === true && r.data.name === "新目录 测试",
     `st=${r.status} ${JSON.stringify(r.data)}`);
  ok("FileEntry 含 mtime/etag/mode 字段", !!r.data.mtime && !!r.data.etag && !!r.data.mode);

  r = await j("/api/mkdir", { method: "POST", body: { path: "/新目录 测试" } });
  ok("重复 mkdir → 409", r.status === 409, `st=${r.status}`);

  r = await j("/api/touch", { method: "POST", body: { path: "/新文件.txt" } });
  ok("touch → 201", r.status === 201, `st=${r.status}`);

  r = await j("/api/rename", { method: "POST", body: { path: "/新文件.txt", newName: "改名后的文件.md" } });
  ok("rename → 200", r.status === 200 && r.data.name === "改名后的文件.md", JSON.stringify(r.data));

  r = await j("/api/rename", { method: "POST", body: { path: "/改名后的文件.md", newName: "../evil" } });
  ok("rename 恶意名被拒 → 400", r.status === 400, `st=${r.status}`);

  // 上传（multipart）
  const fd = new FormData();
  fd.append("file", new Blob(["上传的内容 content"], { type: "text/plain" }), "上传测试.txt");
  fd.append("file2", new Blob(["second"], { type: "text/plain" }), "second.txt");
  r = await j("/api/upload?path=%2F%E6%96%B0%E7%9B%AE%E5%BD%95%20%E6%B5%8B%E8%AF%95&overwrite=1", { method: "POST", body: fd });
  ok("multipart 上传 2 个文件 → ok", r.status === 200 && r.data.uploaded?.length === 2 && r.data.failed?.length === 0,
     JSON.stringify(r.data));

  r = await j("/api/download?path=/%E6%96%B0%E7%9B%AE%E5%BD%95%20%E6%B5%8B%E8%AF%95/%E4%B8%8A%E4%BC%A0%E6%B5%8B%E8%AF%95.txt");
  ok("下载上传的文件", r.status === 200 && r.text === "上传的内容 content");
  ok("下载带 attachment 头", (r.headers.get("content-disposition") || "").includes("attachment"));

  // zip 打包
  r = await req("/api/download", { method: "POST", body: { paths: ["/subdir", "/big.bin"] } });
  const zipBuf = Buffer.from(await r.arrayBuffer());
  ok("多选 zip 打包 → 200 application/zip", r.status === 200 && (r.headers.get("content-type") || "").includes("zip") &&
     zipBuf.length > 100 && zipBuf.slice(0, 2).toString() === "PK", `st=${r.status} len=${zipBuf.length}`);

  // 在线编辑
  r = await j("/api/touch", { method: "POST", body: { path: "/edit-me.txt" } });
  ok("E 准备 edit-me.txt", r.status === 201, `st=${r.status}`);
  r = await j("/api/text?path=/edit-me.txt");
  ok("GET text → content/etag/binary 字段", r.status === 200 && r.data.content === "" && !!r.data.etag && r.data.binary === false,
     JSON.stringify(r.data));
  const etag = r.data.etag;
  r = await j("/api/text", { method: "PUT", body: { path: "/edit-me.txt", content: "编辑后的内容", etag } });
  ok("PUT text 保存 → 200", r.status === 200, `st=${r.status} ${JSON.stringify(r.data)}`);
  r = await j("/api/text?path=/edit-me.txt");
  ok("保存后内容已更新", r.data.content === "编辑后的内容");
  r = await j("/api/text", { method: "PUT", body: { path: "/edit-me.txt", content: "并发冲突", etag: "stale-etag" } });
  ok("etag 过期 → 409 conflict", r.status === 409 && r.data.error.code === "conflict", `st=${r.status}`);

  // 搜索
  r = await j("/api/search?q=dav&path=/");
  ok("搜索 dav* 命中", r.status === 200 && r.data.entries.length >= 1 &&
     r.data.entries.some(e => e.name.toLowerCase().includes("dav")), JSON.stringify(r.data.entries?.map(e => e.name)));
  r = await j("/api/search?q=*.txt&path=/");
  ok("通配 *.txt 搜索", r.status === 200, `st=${r.status}`);
  r = await j("/api/search?q=dav&path=/&type=file");
  ok("type=file 过滤", r.status === 200 && r.data.entries.every(e => !e.isDir), JSON.stringify(r.data.entries?.map(e => [e.name, e.isDir])));

  // 移动/复制
  r = await j("/api/touch", { method: "POST", body: { path: "/move-src.txt" } });
  ok("E 准备 move-src.txt", r.status === 201, `st=${r.status}`);
  r = await j("/api/move", { method: "POST", body: { paths: ["/move-src.txt"], dest: "/subdir", overwrite: false } });
  ok("move → done", r.status === 200 && r.data.done.length === 1, JSON.stringify(r.data));
  r = await j("/api/stat?path=/subdir/move-src.txt");
  ok("move 后新位置存在", r.status === 200);
  r = await j("/api/copy", { method: "POST", body: { paths: ["/subdir"], dest: "/", overwrite: false } });
  ok("copy 目录（同名冲突）→ failed", r.status === 200 && r.data.failed.length === 1, JSON.stringify(r.data));

  // 路径穿越
  r = await j("/api/list?path=/../../etc");
  ok("list /../../etc 归一化后不存在 → 404（不越界）", r.status === 404 && !(r.text||"").includes("root:"), `st=${r.status}`);
  r = await j("/api/raw?path=/../../etc/passwd");
  ok("raw 穿越不会读到系统文件", r.status === 404 || r.status === 400, `st=${r.status}`);
  r = await j("/api/download?path=/%2e%2e%2f%2e%2e%2fetc%2fpasswd");
  ok("download %2e%2f 穿越被拦截", r.status === 404 || r.status === 400, `st=${r.status}`);
}

console.log("\n=== F. 日志与统计 ===");
{
  let r = await j("/api/logs?limit=20");
  ok("logs 返回 entries + seq", r.status === 200 && Array.isArray(r.data.entries) && r.data.entries.length > 0 &&
     typeof r.data.entries[0].seq === "number" && !!r.data.entries[0].time, JSON.stringify(r.data.entries?.[0]));
  ok("日志含 kind 字段(webdav/web/auth)", r.data.entries.some(e => ["webdav", "web", "auth", "file", "trash"].includes(e.kind)),
     JSON.stringify(r.data.entries.map(e => e.kind)));

  r = await j("/api/logs?limit=5&q=hello");
  ok("日志关键字过滤", r.status === 200, `st=${r.status}`);

  r = await j("/api/logs?format=csv");
  const csv = r.text;
  ok("CSV 导出", r.status === 200 && csv.split("\n")[0].includes("time,level"), csv.slice(0, 80));

  // SSE 冒烟：连接后收到事件
  {
    const ac = new AbortController();
    const res = await fetch(BASE + "/api/logs/stream", { headers: { Cookie: cookie, Accept: "text/event-stream" }, signal: ac.signal });
    if (res.status !== 200 || !(res.headers.get("content-type") || "").includes("text/event-stream")) {
      ok("SSE stream 头", false, `st=${res.status}`);
    } else {
      const reader = res.body.getReader();
      const rec = await Promise.race([
        (async () => { let buf = ""; while (buf.indexOf("\n\n") < 0) { const { value, done } = await reader.read(); if (done) break; buf += Buffer.from(value).toString(); } return buf; })(),
        new Promise(res2 => setTimeout(() => res2("timeout"), 3000)),
      ]);
      // 触发一条日志
      await j("/api/mkdir", { method: "POST", body: { path: "/sse-trigger" } });
      const rec2 = await Promise.race([
        (async () => { let buf = ""; while (buf.indexOf("data:") < 0) { const { value, done } = await reader.read(); if (done) break; buf += Buffer.from(value).toString(); if (buf.length > 100000) break; } return buf; })(),
        new Promise(res2 => setTimeout(() => res2("timeout"), 3000)),
      ]);
      ok("SSE 建立并收到实时日志", typeof rec2 === "string" && rec2.includes("data:"),
        `head=${String(rec).slice(0, 60).replace(/\n/g, "\\n")} tail=${String(rec2).slice(0, 80)}`);
      ac.abort();
    }
  }

  r = await j("/api/stats");
  ok("stats 关键字段", r.status === 200 && typeof r.data.disk.total === "number" && typeof r.data.fileCount === "number" &&
     typeof r.data.uptimeSec === "number" && !!r.data.version && !!r.data.goVersion && Array.isArray(r.data.recent),
     JSON.stringify({ disk: r.data.disk, fileCount: r.data.fileCount, ver: r.data.version, go: r.data.goVersion }));
  ok("stats.recent 记录了刚才的操作", r.data.recent.length > 0, JSON.stringify(r.data.recent.map(x => x.op)));
}

console.log("\n=== G. 只读模式（第二个实例）===");
{
  // 由 e2e-readonly.mjs 单独验证
}

console.log(`\n======== 结果: ${pass} 通过, ${fail} 失败 ========`);
if (fails.length) { console.log("失败项:"); fails.forEach(f => console.log("  - " + f)); process.exit(1); }
