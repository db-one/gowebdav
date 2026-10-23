# goWebDav 2.0 — 多阶段构建：编译一个静态二进制，塞进空镜像。
#
# 构建: docker build -t gowebdav:2.0 .
# 运行: docker run -d -p 80:80 -v ${PWD}:/data -e GOWEBDAV_PASSWORD=secret --name goWebDav gowebdav:2.0
#
# 关于镜像体积：下面两个 FROM 是「多阶段构建」，不是两个镜像。
# 第一个 FROM 是编译用的临时阶段（含约 283MB 的 Go 工具链），
# 用 COPY --from=builder 取走产物后该阶段即被丢弃，不会进入最终镜像。
# 最终镜像 = 运行阶段的内容，即一个静态二进制 + 少量元数据。

# ---------- 构建阶段（不进入最终镜像）----------
FROM golang:1.27-alpine AS builder
WORKDIR /src
ENV CGO_ENABLED=0 GOOS=linux

# 先只拷依赖清单 → 利用 Docker 层缓存（依赖不变则不重跑 download）
COPY go.mod go.sum ./
RUN go mod download

# 再拷源码编译（internal/webui/static 通过 go:embed 进二进制）
COPY . .
ARG VERSION=dev
# 模块名不写死，直接从 go.mod 第一行读取，因此改 module 名后无需改本文件。
# -trimpath 去掉本机绝对路径；-s -w 去符号表与调试信息（约省 30%）；
# -X 把版本号写进 config.Version，使镜像内版本与 git tag 一致。
RUN MODULE="$(go list -m)" && \
    go build -trimpath \
      -ldflags="-s -w -X ${MODULE}/internal/config.Version=${VERSION}" \
      -o /out/goWebDav .

# ---------- 运行阶段：空镜像，只有一个静态二进制 ----------
# 用 scratch 而不是 alpine：无需基础镜像，也不需要 apk 装任何包。
# 之所以可行：
#   * CGO_ENABLED=0 → 静态链接，不依赖 musl/glibc；
#   * 时区库已由 internal/tzdata 编进二进制 → 不需要 tzdata 包，TZ 仍然生效；
#   * MIME 类型在代码内置 → 不需要 /etc/mime.types；
#   * 不对外发起 TLS 请求 → 不需要 ca-certificates。
FROM scratch

# TZ 之所以有效，是因为时区数据已内嵌进二进制（见 internal/tzdata 包注释）
ENV TZ=Asia/Shanghai \
    GOWEBDAV_DIR=/data

# WORKDIR 会创建 /data；VOLUME 必须放在其后，才能保留该目录的属主与权限。
# 运行时挂载卷后，卷会继承这里的目录设置。
WORKDIR /data
VOLUME /data

COPY --from=builder /out/goWebDav /usr/local/bin/goWebDav

EXPOSE 80

# 以 root 运行以便直接绑定 80 端口（与原版镜像一致，做到无缝替换）。
# 如需非 root：加一行 `USER 1000:1000`，并在运行时改用
#   -p 8080:8080 加 -http :8080
# （注意 scratch 里没有 /etc/passwd，只能用数字 UID）

ENTRYPOINT ["goWebDav"]
# 默认参数与原版 README 的 docker run 完全兼容；密码等通过环境变量注入
CMD ["-dir", "/data", "-http", ":80"]

# ---------------------------------------------------------------------------
# 想保留一个 shell 便于排查（代价：镜像增大约 4MB，因为有 /bin/sh 与 apk）？
# 把上面 `FROM scratch` 换成下面两行即可，其余内容都通用。
# 注意 Alpine 下必须补装 tzdata（我们无法再依赖内嵌时区之外的东西，
# 内嵌时区其实也够用，装了只是让 `date` 命令等系统工具也正确）：
#
#   FROM alpine:3.21
#   RUN apk add --no-cache tzdata
#
# 另外，本镜像的缩略图缓存默认放在 /tmp（运行时自动创建）。
# 若以 `--read-only` 启动，需额外挂一个可写 tmpfs：
#   --read-only --tmpfs /tmp:rw,size=32m
# ---------------------------------------------------------------------------
