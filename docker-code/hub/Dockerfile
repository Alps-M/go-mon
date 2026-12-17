# hub 镜像构建（多阶段：前端 dist → Go 单二进制 → 最小运行镜像）。
# 构建命令：docker compose -f build.yml build
# 基础镜像（node:22-alpine / golang:1.26-alpine / alpine:3.20）与 go.mod 要求对齐；
# GOTOOLCHAIN=auto + GOPROXY 兜底工具链自动拉取（默认国内源）。
# 切换官方源：--build-arg GOPROXY=https://proxy.golang.org,direct --build-arg NPM_REGISTRY=https://registry.npmjs.org --build-arg APK_MIRROR=https://dl-cdn.alpinelinux.org
ARG NODE_IMAGE=node:22-alpine
ARG GO_IMAGE=golang:1.26-alpine
ARG RUN_IMAGE=alpine:3.20

FROM ${NODE_IMAGE} AS frontend
ARG NPM_REGISTRY=https://registry.npmmirror.com
# VITE_BUILD_VERSION 经 vite 静态替换注入登录页展示（与根 Dockerfile 一致）
ARG VITE_BUILD_VERSION=dev
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm config set registry ${NPM_REGISTRY} && npm ci
COPY web/ ./
RUN VITE_BUILD_VERSION="${VITE_BUILD_VERSION}" npm run build

FROM ${GO_IMAGE} AS build
ARG GOPROXY=https://goproxy.cn,direct
ENV GOTOOLCHAIN=auto \
    GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend /src/web/dist ./web/dist
# 先编 agent 并内嵌到 dist（hub 的 /download/agent 分发它），再编 hub。
# 版本统一注入 internal/version 单一源（F-7）：hub 与内嵌 agent 共用同一
# VERSION/BUILD_TIME（经 make docker-hub 或 build.yml args 传入，git describe
# 自动推导——见 Makefile docker-hub 目标；留空时退化为 dev，可经 /api/version 校验）。
ARG VERSION=
ARG BUILD_TIME=
RUN CGO_ENABLED=0 go build -ldflags "-s -w -X go-mon/internal/version.Version=${VERSION} -X go-mon/internal/version.BuildTime=${BUILD_TIME}" -o /out/go-mon-agent ./cmd/agent \
 && cp /out/go-mon-agent internal/dist/agent \
 && CGO_ENABLED=0 go build -ldflags "-s -w -X go-mon/internal/version.Version=${VERSION} -X go-mon/internal/version.BuildTime=${BUILD_TIME}" -o /out/go-mon-hub ./cmd/hub

FROM ${RUN_IMAGE}
# APK_MIRROR 替换的是仓库 host（保留路径 /alpine/vX.Y/...）
ARG APK_MIRROR=https://mirrors.aliyun.com
RUN sed -i "s#https://dl-cdn.alpinelinux.org#${APK_MIRROR}#g" /etc/apk/repositories \
 && apk add --no-cache ca-certificates
COPY --from=build /out/go-mon-hub /usr/local/bin/go-mon-hub
EXPOSE 8090 8091
ENTRYPOINT ["go-mon-hub"]
