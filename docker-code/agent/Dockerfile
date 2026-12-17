# agent 镜像构建（多阶段：Go 静态编译 → 最小运行镜像）。
# 构建命令：docker compose -f build.yml build
# 基础镜像（golang:1.26-alpine / alpine:3.20）与 go.mod 要求对齐；
# GOTOOLCHAIN=auto + GOPROXY 兜底工具链自动拉取（默认国内源）。
# 切换官方源：--build-arg GOPROXY=https://proxy.golang.org,direct --build-arg APK_MIRROR=https://dl-cdn.alpinelinux.org
ARG GO_IMAGE=golang:1.26-alpine
ARG RUN_IMAGE=alpine:3.20

FROM ${GO_IMAGE} AS build
ARG GOPROXY=https://goproxy.cn,direct
ENV GOTOOLCHAIN=auto \
    GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# 版本统一注入 internal/version 单一源（F-7），与 hub 镜像内嵌 agent 一致：
# 经 make docker-agent 或 build.yml args 传入（git describe 自动推导，见 Makefile）。
ARG VERSION=
ARG BUILD_TIME=
RUN CGO_ENABLED=0 go build -ldflags "-s -w -X go-mon/internal/version.Version=${VERSION} -X go-mon/internal/version.BuildTime=${BUILD_TIME}" -o /out/go-mon-agent ./cmd/agent

FROM ${RUN_IMAGE}
# APK_MIRROR 替换的是仓库 host（保留路径 /alpine/vX.Y/...）
ARG APK_MIRROR=https://mirrors.aliyun.com
RUN sed -i "s#https://dl-cdn.alpinelinux.org#${APK_MIRROR}#g" /etc/apk/repositories \
 && apk add --no-cache ca-certificates
COPY --from=build /out/go-mon-agent /usr/local/bin/go-mon-agent
# 断链缓冲 SQLite 落盘目录（deploy 挂 volume 持久化）
ENV GOMON_AGENT_SPOOL_DB=/data/spool.db
VOLUME /data
ENTRYPOINT ["go-mon-agent"]
