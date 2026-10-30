#!/usr/bin/env bash
# goWebDav 端到端测试：构建 → 造数据 → 起四个实例（主/只读/匿名/base-path）→ 跑两套断言 → 清理。
# 用法: ./e2e/run.sh   （需 node >= 20、go >= 1.24；占用 18080-18084 端口）
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
E2E="$ROOT/e2e"
WORK="${E2E_WORK:-/tmp/gowebdav-e2e}"
BIN="$WORK/gowebdav"

echo "==> 构建二进制"
mkdir -p "$WORK"
(cd "$ROOT" && go build -o "$BIN" .) || exit 1

echo "==> 准备测试数据"
export GWD_ROOT_MAIN="$WORK/root-main"
export GWD_ROOT_RO="$WORK/root-ro"
export GWD_ROOT_ANON="$WORK/root-anon"
rm -rf "$GWD_ROOT_MAIN" "$GWD_ROOT_RO" "$GWD_ROOT_ANON"
mkdir -p "$GWD_ROOT_MAIN/subdir" "$GWD_ROOT_RO" "$GWD_ROOT_ANON"
echo "hello webdav 你好" > "$GWD_ROOT_MAIN/hello.txt"
printf 'x%.0s' $(seq 1 5000) > "$GWD_ROOT_MAIN/big.bin"
(cd "$WORK" && go run "$E2E/mkpng.go" "$GWD_ROOT_MAIN/photo.png")
echo "read-only fixture 数据" > "$GWD_ROOT_RO/hello.txt"
echo "匿名实例文件" > "$GWD_ROOT_ANON/anon.txt"

echo "==> 启动实例 (18080 主 / 18081 只读 / 18082 匿名 / 18084 base-path)"
PIDS=()
cleanup() { for p in "${PIDS[@]:-}"; do kill "$p" 2>/dev/null; done; wait 2>/dev/null; }
trap cleanup EXIT

"$BIN" -dir "$GWD_ROOT_MAIN" -http 127.0.0.1:18080 -user admin -password secret \
  -thumb-cache-dir "$WORK/thumbs" > "$WORK/main.log" 2>&1 & PIDS+=($!)
"$BIN" -dir "$GWD_ROOT_RO"   -http 127.0.0.1:18081 -user admin -password ropass \
  -read-only > "$WORK/ro.log" 2>&1 & PIDS+=($!)
"$BIN" -dir "$GWD_ROOT_ANON" -http 127.0.0.1:18082 -ui on \
  > "$WORK/anon.log" 2>&1 & PIDS+=($!)
"$BIN" -dir "$GWD_ROOT_MAIN" -http 127.0.0.1:18084 -user admin -password secret \
  -base-path /dav > "$WORK/bp.log" 2>&1 & PIDS+=($!)

for i in $(seq 1 50); do
  curl -sf http://127.0.0.1:18080/api/session >/dev/null 2>&1 && break
  sleep 0.1
done

echo "==> 第一套: 核心 + WebDAV 协议"
node "$E2E/e2e.mjs"; RC1=$?

echo "==> 第二套: 只读/匿名/缩略图"
node "$E2E/e2e2.mjs"; RC2=$?

echo "==> 实例日志（尾部）:"
tail -3 "$WORK/main.log" "$WORK/ro.log" "$WORK/anon.log" "$WORK/bp.log" 2>/dev/null

if [ "$RC1" -eq 0 ] && [ "$RC2" -eq 0 ]; then
  echo "==> E2E 全部通过"
  exit 0
fi
echo "==> E2E 失败 (rc1=$RC1 rc2=$RC2)，日志见 $WORK/"
exit 1