// Package tzdata 把 IANA 时区数据库随二进制一起发布。
//
// 背景：Go 查找本地时区的顺序是
//
//	$ZONEINFO → 系统时区目录(/usr/share/zoneinfo) → $GOROOT/lib/time/zoneinfo.zip
//	→ 内嵌数据（仅当有代码 import 了 time/tzdata）
//
// 容器里前三者都不存在，所以镜像必须额外安装 tzdata 包，否则
// TZ=Asia/Shanghai 会被静默忽略、日志时间退化成 UTC。
// 导入本包后，时区数据直接来自内存，运行镜像不必再装 tzdata（省约 3.5MB）。
//
// 代价：二进制约增大 450KB（gzip 后约 350KB），代价远小于收益。
package tzdata

import _ "time/tzdata"
