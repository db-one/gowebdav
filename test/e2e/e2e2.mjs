// 第二轮：只读模式 / 匿名模式 / 缩略图 / 只读下的 WebDAV
// 用法: node /tmp/e2e2.mjs  （先由 runner 启动三个实例）
const RO = "http://127.0.0.1:18081";   // 只读实例
const ANON = "http://127.0.0.1:18082"; // 匿名 + 显式 -ui on
const MAIN = "http://127.0.0.1:18080"; // 主实例（缩略图）
const ROOT_MAIN = process.env.GWD_ROOT_MAIN || "/tmp/davroot";
const ROOT_RO = process.env.GWD_ROOT_RO || "/tmp/davroot-ro";
let pass = 0, fail = 0; const fails = [];
function ok(name, cond, extra = "") {
  if (cond) { pass++; console.log(`  ✓ ${name}`); }
  else { fail++; fails.push(name + (extra ? ` :: ${extra}` : "")); console.log(`  ✗ ${name} ${extra}`); }
}
const b64 = (s) => "Basic " + Buffer.from(s).toString("base64");

async function j(base, path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {});
  if (opts.cookie) headers.Cookie = opts.cookie;
  if (opts.body && typeof opts.body === "object" && !(opts.body instanceof FormData)) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(opts.body);
  }
  const res = await fetch(base + path, { method: opts.method, body: opts.body, headers, redirect: "manual" });
  const text = await res.text();
  let data = null; try { data = text ? JSON.parse(text) : null; } catch { data = { raw: text.slice(0, 200) }; }
  return { status: res.status, data, text, headers: res.headers };
}

console.log("\n=== H. 只读实例 (18081) ===");
{
  // API 侧
  let cookie = "";
  let r = await j(RO, "/api/login", { method: "POST", body: { password: "ropass" } });
  cookie = (r.headers.get("set-cookie") || "").split(";")[0];
  r = await j(RO, "/api/session", { cookie });
  ok("只读 session.readonly=true", r.status === 200 && r.data.readonly === true, JSON.stringify(r.data));

  r = await j(RO, "/api/mkdir", { method: "POST", cookie, body: { path: "/x" } });
  ok("只读 mkdir → 403 readonly", r.status === 403 && r.data.error.code === "readonly", `st=${r.status}`);
  r = await j(RO, "/api/delete", { method: "POST", cookie, body: { paths: ["/hello.txt"] } });
  ok("只读 delete → 403 readonly", r.status === 403 && r.data.error.code === "readonly", `st=${r.status}`);
  r = await j(RO, "/api/text", { method: "PUT", cookie, body: { path: "/hello.txt", content: "x" } });
  ok("只读 text PUT → 403 readonly", r.status === 403 && r.data.error.code === "readonly", `st=${r.status}`);
  r = await j(RO, "/api/upload?path=/", { method: "POST", cookie, body: new FormData() });
  ok("只读 upload → 403 readonly", r.status === 403 && r.data.error.code === "readonly", `st=${r.status}`);
  r = await j(RO, "/api/list?path=/", { cookie });
  ok("只读 list 正常", r.status === 200 && Array.isArray(r.data.entries), `st=${r.status}`);
  r = await j(RO, "/api/download?path=/hello.txt", { cookie });
  ok("只读 download 正常", r.status === 200, `st=${r.status}`);

  // WebDAV 侧（与原版一致的 403 文案）
  const dav = (m, p, opts = {}) => fetch(RO + p, {
    method: m, headers: { Authorization: b64("admin:ropass"), "User-Agent": "ro-test", ...opts.headers },
    body: opts.body,
  });
  r = await dav("PUT", "/ro.txt", { body: "x" });
  ok("只读 DAV PUT → 403 Read Only!!!", r.status === 403 && (await r.text()).includes("Read Only"), `st=${r.status}`);
  r = await dav("DELETE", "/hello.txt");
  ok("只读 DAV DELETE → 403", r.status === 403, `st=${r.status}`);
  r = await dav("MKCOL", "/rodir");
  ok("只读 DAV MKCOL → 403", r.status === 403, `st=${r.status}`);
  r = await dav("PROPPATCH", "/hello.txt", { headers: { "Content-Type": "application/xml" }, body: '<?xml version="1.0"?><D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><x>y</x></D:prop></D:set></D:propertyupdate>' });
  ok("只读 DAV PROPPATCH → 403", r.status === 403, `st=${r.status}`);
  r = await dav("COPY", "/hello.txt", { headers: { Destination: `http://127.0.0.1:18081/copy.txt` } });
  ok("只读 DAV COPY → 403", r.status === 403, `st=${r.status}`);
  r = await dav("PROPFIND", "/", { headers: { Depth: "1" } });
  ok("只读 DAV PROPFIND 正常 → 207", r.status === 207, `st=${r.status}`);
  r = await dav("GET", "/hello.txt");
  ok("只读 DAV GET 正常 → 200", r.status === 200, `st=${r.status}`);

  // 只读实例上的文件未被破坏
  const fs = await import("node:fs");
  ok("磁盘文件未被只读实例改动", fs.readFileSync(ROOT_RO + "/hello.txt", "utf8").includes("read-only"), "");
}

console.log("\n=== I. 匿名实例 (18082, 无密码 -ui on) ===");
{
  let r = await j(ANON, "/api/session");
  ok("匿名 session authed:true", r.status === 200 && r.data.authed === true, JSON.stringify(r.data));
  r = await j(ANON, "/api/list?path=/");
  ok("匿名 list 无需登录", r.status === 200, `st=${r.status}`);
  r = await j(ANON, "/api/mkdir", { method: "POST", body: { path: "/anon-dir" } });
  ok("匿名 mkdir 可用", r.status === 201, `st=${r.status}`);
  r = await j(ANON, "/api/login", { method: "POST", body: { password: "" } });
  ok("匿名 login 空密码成功", r.status === 204, `st=${r.status}`);

  const davAnon = await fetch(ANON + "/", { method: "PROPFIND", headers: { "Depth": "1", "User-Agent": "anon-test" } });
  ok("匿名 DAV PROPFIND → 207（无认证也开放）", davAnon.status === 207, `st=${davAnon.status}`);

  const idx = await fetch(ANON + "/", { headers: { "User-Agent": "Mozilla/5.0 Chrome", "Accept": "text/html" } });
  ok("匿名界面可打开", idx.status === 200, `st=${idx.status}`);
}

console.log("\n=== J. 缩略图与图片 (主实例) ===");
{
  const fs = await import("node:fs");
  ok("fixture: photo.png 存在", fs.existsSync(ROOT_MAIN + "/photo.png"));
  const lr0 = await j(MAIN, "/api/login", { method: "POST", body: { password: "secret" } });
  const mainCookie = (lr0.headers.get("set-cookie") || "").split(";")[0];
  ok("主实例登录", lr0.status === 204, `st=${lr0.status}`);
  let r = await j(MAIN, "/api/list?path=/", { cookie: mainCookie });
  const photo = r.data.entries.find(e => e.name === "photo.png");
  ok("list 中 photo.png isImage=true", photo && photo.isImage === true, JSON.stringify(photo));
  ok("list 中附 thumbUrl", photo && typeof photo.thumbUrl === "string" && photo.thumbUrl.includes("/api/thumb"), photo?.thumbUrl || "");

  // 未登录直接取缩略图 → 401（与其它 API 一致）
  const noAuth = await fetch(MAIN + "/api/thumb?path=%2Fphoto.png&size=256");
  ok("未登录取缩略图 → 401", noAuth.status === 401, `st=${noAuth.status}`);

  // 登录后
  const lr = await j(MAIN, "/api/login", { method: "POST", body: { password: "secret" } });
  const cookie = (lr.headers.get("set-cookie") || "").split(";")[0];
  const th = await fetch(MAIN + "/api/thumb?path=%2Fphoto.png&size=256", { headers: { Cookie: cookie } });
  const thBuf = Buffer.from(await th.arrayBuffer());
  ok("缩略图 → 200 image/jpeg", th.status === 200 && (th.headers.get("content-type") || "") === "image/jpeg" &&
     thBuf.slice(0, 2).toString("hex") === "ffd8", `st=${th.status} ct=${th.headers.get("content-type")} magic=${thBuf.slice(0, 2).toString("hex")}`);
  ok("缩略图缓存头 max-age", (th.headers.get("cache-control") || "").includes("max-age=86400"));
  ok("缩略图比原图小（已缩放）", thBuf.length > 100 && thBuf.length < fs.statSync(ROOT_MAIN + "/photo.png").size + 200,
     `thumb=${thBuf.length}B orig=${fs.statSync(ROOT_MAIN + "/photo.png").size}B`);

  // 二次请求（缓存命中，仍 200）
  const th2 = await fetch(MAIN + "/api/thumb?path=%2Fphoto.png&size=128", { headers: { Cookie: cookie } });
  ok("size=128 也成功", th2.status === 200, `st=${th2.status}`);

  // 非图片取缩略图 → 404
  const nt = await fetch(MAIN + "/api/thumb?path=%2Fhello.txt&size=256", { headers: { Cookie: cookie } });
  ok("文本取缩略图 → 404", nt.status === 404, `st=${nt.status}`);

  // raw inline 预览
  const raw = await fetch(MAIN + "/api/raw?path=%2Fphoto.png&inline=1", { headers: { Cookie: cookie } });
  ok("raw?inline=1 → Content-Disposition inline", raw.status === 200 && (raw.headers.get("content-disposition") || "inline").includes("inline"),
     `st=${raw.status} cd=${raw.headers.get("content-disposition")}`);
}


console.log("\n=== K. base-path 实例 (18084, -base-path /dav) ===");
{
  const BP = "http://127.0.0.1:18084";
  const BP_AUTH = { Authorization: b64("admin:secret"), "User-Agent": "bp-test" };
  // 界面
  let r = await fetch(BP + "/dav/", { headers: { "User-Agent": "Mozilla/5.0 Chrome", "Accept": "text/html" } });
  ok("GET /dav/ 界面 → 200", r.status === 200, `st=${r.status}`);
  r = await fetch(BP + "/");
  ok("GET / (前缀外) → 404", r.status === 404, `st=${r.status}`);
  r = await fetch(BP + "/dav/app-core.js");
  ok("静态资源带前缀 → 200", r.status === 200, `st=${r.status}`);
  // API
  const lr = await fetch(BP + "/dav/api/login", { method: "POST", headers: { "Content-Type": "application/json" }, body: '{"password":"secret"}' });
  const bpCookie = (lr.headers.get("set-cookie") || "").split(";")[0];
  ok("登录 /dav/api/login → 204", lr.status === 204 && bpCookie.includes("gwd_sid"), `st=${lr.status}`);
  r = await fetch(BP + "/dav/api/list?path=/", { headers: { Cookie: bpCookie } });
  const listData = await r.json().catch(() => null);
  ok("/dav/api/list 正常", r.status === 200 && Array.isArray(listData.entries), `st=${r.status}`);
  // WebDAV
  r = await fetch(BP + "/dav/", { method: "PROPFIND", headers: { ...BP_AUTH, Depth: "1" } });
  const xml = await r.text();
  ok("PROPFIND /dav/ → 207", r.status === 207, `st=${r.status}`);
  ok("PROPFIND 列出 photo.png", xml.includes("photo.png"), xml.slice(0, 200));
  ok("PROPFIND href 带 /dav 前缀", xml.includes("/dav/") || xml.includes("%2Fdav"), "");
  r = await fetch(BP + "/dav/put-bp.txt", { method: "PUT", headers: BP_AUTH, body: "base-path 上传" });
  ok("PUT /dav/put-bp.txt → 201", r.status === 201, `st=${r.status}`);
  r = await fetch(BP + "/dav/put-bp.txt", { method: "GET", headers: BP_AUTH });
  ok("GET 回读内容", r.status === 200 && (await r.text()) === "base-path 上传", `st=${r.status}`);
  r = await fetch(BP + "/dav/put-bp.txt", { method: "DELETE", headers: BP_AUTH });
  ok("DELETE /dav/put-bp.txt → 204", r.status === 204, `st=${r.status}`);
  // 目录 302 带前缀（需先造目录）
  r = await fetch(BP + "/dav/sub-bp", { method: "MKCOL", headers: BP_AUTH });
  ok("MKCOL /dav/sub-bp 等效建目录 → 201", r.status === 201, `st=${r.status}`);
  r = await fetch(BP + "/dav/sub-bp", { headers: { "User-Agent": "Mozilla/5.0 Chrome", "Accept": "text/html" }, redirect: "manual" });
  const loc = r.headers.get("location") || "";
  ok("目录 302 带 /dav 前缀", r.status === 302 && loc.includes("/dav/#/files/sub-bp"), `st=${r.status} loc=${loc}`);
}

console.log(`\n======== 第二轮结果: ${pass} 通过, ${fail} 失败 ========`);
if (fails.length) { console.log("失败项:"); fails.forEach(f => console.log("  - " + f)); process.exit(1); }
