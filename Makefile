.PHONY: all build frontend backend test smoke clean image docker-hub docker-agent docker-images release fpk

all: build

## ---- 版本基建（整改 F-7 前置：统一版本源）----
# VERSION 取 git tag 描述（如 v0.4.0 或 v0.4.0-3-g1a2b3c4），无 tag 回退 dev-<短sha>；
# BUILD_TIME 为 UTC 构建时间——每次打包自动更新，无需手工维护。
# hub 与 agent 通过同一 ldflags 注入同一值（internal/version 单一来源）。
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X go-mon/internal/version.Version=$(VERSION) -X go-mon/internal/version.BuildTime=$(BUILD_TIME)

## frontend: 构建前端产物到 web/dist（VITE_BUILD_VERSION 注入登录页展示的构建版本）
frontend:
	cd web && npm install
	cd web && VITE_BUILD_VERSION="$(VERSION)-$(BUILD_TIME)" npm run build

## backend: 编译 hub 与 agent（agent 二进制内嵌进 hub 供下载分发；版本注入见上方 LDFLAGS）
backend: frontend
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/go-mon-agent ./cmd/agent
	cp bin/go-mon-agent internal/dist/agent
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/go-mon-hub ./cmd/hub

build: backend

## image: 构建 docker 镜像（版本自动注入；镜像 tag 与 VERSION 同名）
image:
	docker build --build-arg VERSION=$(VERSION) --build-arg BUILD_TIME=$(BUILD_TIME) -t go-mon-hub:$(VERSION) -t go-mon-hub:latest .

## ---- docker-code compose 构建（版本注入 + 镜像 tag 随版本自增，整改 F-7 延伸）----
# 经 docker-code/*/build.yml 构建：宿主 git describe 推导版本，作为 build-arg 注入
# internal/version 单一源，同时把镜像 tag 设为该版本（deploy.yml 用同一 HUB_IMAGE_TAG，
# 部署即拉到对应版本）。每次提交/打 tag 后重新构建，tag 自动前进——无需手工维护。
#   make docker-hub    → go-mon-hub:v0.4.0-N-gxxxx（含内嵌 agent，版本一致）
#   make docker-agent  → go-mon-agent:v0.4.0-N-gxxxx
#   make docker-images → 两者都构建
# 也可直接 docker compose -f docker-code/hub/build.yml build，并在同目录 .env 设
# HUB_VERSION（留空版本显示 dev）；推荐走 make，版本与 tag 全自动。

## docker-hub: compose 构建 hub 镜像（HUB_VERSION 与 HUB_IMAGE_TAG 均自动=VERSION）
# 构建后同步 latest tag：deploy 侧 .env 固定 HUB_IMAGE_TAG=latest 即始终部署最新构建，
# 无需每次改 .env（HUB_IMAGE 若在 .env 自定义过，latest 同步默认名可能跳过，忽略即可）。
docker-hub:
	HUB_VERSION=$(VERSION) BUILD_TIME=$(BUILD_TIME) HUB_IMAGE_TAG=$(VERSION) \
		docker compose -f docker-code/hub/build.yml build
	-docker tag go-mon-hub:$(VERSION) go-mon-hub:latest

## docker-agent: compose 构建 agent 镜像（AGENT_VERSION 与 AGENT_IMAGE_TAG 均自动=VERSION）
docker-agent:
	AGENT_VERSION=$(VERSION) BUILD_TIME=$(BUILD_TIME) AGENT_IMAGE_TAG=$(VERSION) \
		docker compose -f docker-code/agent/build.yml build
	-docker tag go-mon-agent:$(VERSION) go-mon-agent:latest

## docker-images: hub + agent 一起构建
docker-images: docker-hub docker-agent

## test: 运行全部 Go 单元测试
test:
	go test ./...

## smoke: 本地冒烟（需本机 5433 端口 PostgreSQL）
smoke:
	bash scripts/smoke.sh

## release: 重建发布仓库（git archive 导出 + RELEASE_README.md 覆盖为 README.md + 二进制产物 + 全新初始提交）
# 用途：推送 GitHub 的快照仓库，自动排除 notes//enterprise//pg-data/ 与 .gitattributes export-ignore 项
# 附带：dist/go-mon-hub、dist/go-mon-agent 预编译二进制（依赖 backend 确保与发布源码一致）
# 推送：GitHub → cd release && git push -f origin main && git push -f origin --tags
#       内网   → cd release && git push -f internal main:release（内网 git 的 release 分支）
release: backend
	rm -rf release && mkdir release
	git archive HEAD | tar -x -C release
	cp RELEASE_README.md release/README.md
	mkdir -p release/dist
	cp bin/go-mon-hub bin/go-mon-agent release/dist/
	cd release && git init -b main --object-format=sha1 -q \
		&& git config user.name "$${GIT_USER:-Alps-M}" \
		&& git config user.email "$${GIT_EMAIL:-Alps-M@users.noreply.github.com}" \
		&& git remote add origin $${GITHUB_REPO:-git@github.com:Alps-M/go-mon.git} \
		&& git remote add internal $${INTERNAL_REPO:-ssh://git@192.168.200.100:222/miaozq/GO-mon.git} \
		&& git add -A \
		&& git commit -q -m "go-mon：轻量 SNMP 采集监控系统（AGPL-3.0）" \
		&& git tag -f v$$(git describe --tags --always 2>/dev/null | sed 's/^v//;s/-.*//' || echo 0.4.0) 2>/dev/null || true
	@echo "release/ 已重建（origin=GitHub, internal=内网）。推送：cd release && git push -f origin main && git push -f origin --tags && git push -f internal main:release"

## fpk: 打包飞牛 fnOS 应用（fpk/ 目录，内置 hub 镜像，需先有 go-mon-hub:latest）
fpk:
	bash fpk/build.sh

## clean: 清理构建产物（恢复 dist 占位）
clean:
	rm -rf bin web/dist
	printf '# placeholder: run `make backend` to produce the distributable agent binary\n' > internal/dist/agent
