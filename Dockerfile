# hub 镜像：多阶段构建 —— 前端 dist → Go 单二进制 → 最小运行镜像。
# 版本注入（整改 F-7 前置）：VERSION/BUILD_TIME 由 `make image` 自动传入
# （git describe + 构建时间），hub/agent/前端三方同一版本值。
FROM node:22-alpine AS frontend
WORKDIR /src/web
ARG VERSION=dev
ARG BUILD_TIME=unknown
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
# VITE_BUILD_VERSION 经 vite 静态替换注入登录页展示（import.meta.env.VITE_BUILD_VERSION）
RUN VITE_BUILD_VERSION="${VERSION}-${BUILD_TIME}" npm run build

FROM golang:1.26-alpine AS build
WORKDIR /src
ARG VERSION=dev
ARG BUILD_TIME=unknown
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -ldflags "-s -w -X go-mon/internal/version.Version=${VERSION} -X go-mon/internal/version.BuildTime=${BUILD_TIME}" -o /out/go-mon-agent ./cmd/agent \
 && cp /out/go-mon-agent internal/dist/agent \
 && CGO_ENABLED=0 go build -ldflags "-s -w -X go-mon/internal/version.Version=${VERSION} -X go-mon/internal/version.BuildTime=${BUILD_TIME}" -o /out/go-mon-hub ./cmd/hub

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /out/go-mon-hub /usr/local/bin/go-mon-hub
EXPOSE 8090 8091
ENTRYPOINT ["go-mon-hub"]
