# fpk — 飞牛 fnOS 应用包

将 go-mon 打包为飞牛应用中心可安装的 `.fpk`（Docker 应用模板）。

## 架构与镜像策略

| 组件 | 分发方式 | 说明 |
| --- | --- | --- |
| **go-mon-hub** | **内置包中**（`app/images/go-mon-hub.tar.gz`，安装时 `docker load`） | 不依赖 Docker Hub；tag 固定 `go-mon-hub:local`，`pull_policy: never` |
| **TimescaleDB** | 在线拉取 `timescale/timescaledb:latest-pg18` | 官方镜像（约 1.5GB），首次启动拉取耗时较久 |

- 配置与数据存 **命名卷**（`gomon-pgdata` / `gomon-config`），升级、卸载重装保留
- hub 首启数据库不可用 → 进入安装向导（`:8090`），默认值（`db:5432` + go-mon 凭据）确认即可
- 端口：仅映射 `8090`（manifest `service_port`，安装前自动查占用）；8091（agent 互联）NAS 单机用不到（内置 agent），远程 agent 场景在 compose 中自行追加映射

## 构建

```bash
make docker-hub   # 或 make image：产出 go-mon-hub:latest
make fpk          # = bash fpk/build.sh：组装包目录 + 注入版本 + 导出镜像 + fnpack 出包
# 产物 fpk/dist/package/gomon-<version>-x86.fpk（需本机安装 fnpack，未装则暂存目录就绪）
```

本地调试出包：`fnpack build --nosign`（正式发布需应用签名）。

## 目录说明

```
fpk/
├── manifest              # 应用元数据（版本由 build.sh 从 git describe 注入）
├── config/resource       # docker-project 声明（appcenter 执行 compose）
├── config/privilege      # 默认 package 用户
├── app/docker/docker-compose.yaml   # db（在线镜像）+ hub（本地镜像）
├── app/images/           # 构建产物 go-mon-hub.tar.gz（gitignore）
├── app/ui/config         # 桌面入口（iframe :8090）
├── cmd/                  # 生命周期：install_init 载入镜像；main 仅状态检查
├── wizard/install        # 安装前提示（镜像拉取耗时/端口/向导流程/数据卷）
├── LICENSE               # AGPL-3.0
└── build.sh              # 打包脚本
```

## 安装与升级

- 安装：应用中心「手动安装」上传 fpk → 应用中心启动 compose（拉 db 镜像）→ 桌面打开应用 → 浏览器内完成安装向导
- 升级：新 fpk 覆盖安装 → `upgrade_init` 载入新镜像 → `upgrade_callback` 强制重建 hub 容器（卷保留，配置不丢）
- 卸载：容器移除，数据卷保留；彻底清除在飞牛 Docker 界面删除 `gomon-pgdata` / `gomon-config`

## 注意

- `platform=x86`：当前 CI 构建产物为 x86_64；如需 ARM NAS 支持，需构建多架构镜像并改 `platform=all`
- `master key` 自动生成存数据库（NAS 单机场景可接受），数据卷备份请加密保存
