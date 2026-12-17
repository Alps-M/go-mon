# go-mon — 轻量 SNMP 采集监控系统

单二进制 Hub + 可选分布式 Agent，仅需一个 TimescaleDB（PostgreSQL 扩展）实例即可运行——时序压缩与连续聚合是其原生能力，无需外部 TSDB。设计参照 Zabbix（采集语义）、Beszel（轻量化与 UI）。

## 特性

- **开箱即用**：Web 安装向导引导配置数据库，浏览器完成全部部署
- **模板化采集**（Zabbix 风格）：采集组 / 指标级间隔 / LLD 实例发现 / 处理链（rate·delta·表达式·枚举）/ sysObjectID 自动挂载
- **模板触发器**：Zabbix trigger 表达式语义（last/avg/min/max/count/nodata/change），阈值宏外置，OK 事件三模式
- **存储自动化**：TimescaleDB hypertable 按天/月分区 + 列存压缩 + 保留策略 + 5m/1h 趋势聚合，长区间图表自动路由原始/趋势数据
- **告警**：模板触发器联动告警引擎，多渠道通知（聚合与抖动抑制）
- **分布式 Agent**：目标网络区域就地采集，WebSocket 出站回传，SQLite 断链缓冲，一键远程升级
- **内置 Agent**：单区域部署时 Hub 进程内嵌采集器 + 主机/Docker 自监控
- **可视化**：总览仪表盘 / 最新数据 / 拓扑图（LLDP 连线）/ 设备在线热图 / 报表订阅 / Prometheus `/metrics`
- **RBAC 权限**：admin / operator / viewer 角色，数据面与管理面权限分离

## 架构

```
┌── Hub（单二进制）────────────────────────────────────┐
│  :8090  Web UI + REST API + SSE（管理面）             │
│  :8091  Agent 互联（自注册 / WebSocket / 二进制下载）  │
│  TimescaleDB + 内置采集器 + 时序压缩/生命周期 + 告警    │
└────────────────────┬───────────────────────────────────┘
                     │ WebSocket 出站（wss，令牌认证）
┌── Agent（单二进制，部署在目标网络区域）────────────────┐
│  SNMP 采集引擎（v2c/v3）+ SQLite 断链缓冲              │
│  处理管道（rate/wrap/enum/expr）+ LLD 发现             │
└────────────────────┬───────────────────────────────────┘
                     │ SNMP（UDP 161）
                     ▼
              交换机 / AP / 路由器 / UPS …
```

## 快速开始

### 方式一：Docker Compose（推荐）

```bash
git clone https://github.com/Alps-M/go-mon.git
cd go-mon/docker-code/hub
cp .env.example .env
docker compose -f deploy.yml up -d    # db + hub 两容器
```

浏览器打开 `http://<host>:8090` 进入**安装向导**：填入数据库连接信息（容器内主机填 `db`、端口 `5432`，凭据为 db 首启的 `POSTGRES_*`，默认 `go-mon/go-mon/go-mon`）→ 测试连接 → 设置 admin 密码 → 完成，无需重启。

- 数据持久化：`docker-code/hub/data/postgres-tsdb/`
- 向导连接信息落盘：`docker-code/hub/data/config/hub.env`（容器重建不丢）
- 内置数据库开关：`.env` 中 `COMPOSE_PROFILES=local-db`（默认）启动内置 TimescaleDB；置空则仅起 hub，向导中填外部数据库地址

### 方式二：二进制部署

```bash
make build    # 前端 dist + Go 单二进制 bin/go-mon-hub
```

启动 TimescaleDB（官方 `postgres:18-alpine` 镜像**不含** timescaledb 扩展，须用社区 HA 镜像）：

```bash
docker run -d --name go-mon-db \
  -p 5433:5432 \
  -v $(pwd)/data/postgres-tsdb:/home/postgres/pgdata \
  -e POSTGRES_USER=go-mon -e POSTGRES_PASSWORD=go-mon -e POSTGRES_DB=go-mon \
  -e PGDATA=/home/postgres/pgdata/data \
  --user 1000:1000 \
  timescale/timescaledb:latest-pg18
```

```bash
GOMON_ADMIN_PASSWORD=admin123 \
GOMON_DATABASE_URL='postgres://go-mon:go-mon@127.0.0.1:5433/go-mon?sslmode=disable' \
  ./bin/go-mon-hub
```

首次启动自动创建 admin 账号（未设 `GOMON_ADMIN_PASSWORD` 时随机密码打印在日志中）。DSN 也可以不填——hub 会以安装向导模式启动，浏览器完成配置后连接信息落盘 `data/hub.env`。

### 方式三：预编译二进制（免构建）

仓库 `dist/` 附带与本仓库源码同版本构建的预编译二进制（linux/amd64，CGO 禁用静态链接）：

| 文件 | 说明 | 大小 |
|---|---|---|
| `dist/go-mon-hub` | Hub 单二进制（内嵌 Web UI） | ~39MB |
| `dist/go-mon-agent` | 分布式采集 Agent | ~15MB |

```bash
# GitHub 直链下载（内网环境从内网 git 的 release 分支获取）
curl -LO https://github.com/Alps-M/go-mon/raw/main/dist/go-mon-hub
curl -LO https://github.com/Alps-M/go-mon/raw/main/dist/go-mon-agent
chmod +x go-mon-hub go-mon-agent
```

下载后按「方式二」启动（数据库仍需自备 TimescaleDB 实例）。

### Agent 部署（可选，分布式采集）

1. Web UI → **Agent 页** → 注册 Agent → 复制生成的部署命令
2. 在能 SNMP 可达目标设备的目标节点上执行（自动下载二进制并连接 hub）
3. 设备表单「采集方」选择该 Agent，采集计划自动下发

进程管理建议 systemd（`Restart=always`），Agent 支持从 Agent 页一键远程升级。自注册模式、容器部署、HTTPS/WSS 反代接入等见仓库内完整文档。

## 配置参考

### Hub 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `GOMON_DATABASE_URL` | 空（进入安装向导） | PG 连接串；env 与 `data/hub.env` 均无时以安装向导模式启动 |
| `GOMON_HTTP_ADDR` | `:8090` | HTTP 监听地址（Web 管理面） |
| `GOMON_AGENT_HTTP_ADDR` | `:8091` | Agent 互联监听地址（与 Web 端口分离） |
| `GOMON_ADMIN_PASSWORD` | 随机生成 | 初始 admin 密码（仅首启生效；也可在安装向导内设置） |
| `GOMON_MASTER_KEY` | 自动生成 | SNMP 凭据加密密钥（64 位 hex） |
| `GOMON_AGENT_REGISTRATION_TOKEN` | 空（禁用） | Agent 自注册密钥 |
| `GOMON_SNMP_TIMEOUT_SECONDS` | 3 | SNMP 超时（秒） |
| `GOMON_SNMP_RETRIES` | 2 | 单请求重试次数 |
| `GOMON_SNMP_MAX_REPETITIONS` | 25 | GETBULK 每次请求对象数 |
| `GOMON_COLLECT_CONCURRENCY` | 64 | 并发采集设备数上限 |
| `GOMON_DISCOVERY_PROBE_TIMEOUT_MS` | 1000 | 网段发现单 IP 探测超时 |
| `GOMON_RETENTION_DETAIL_DAYS` | 7 | 指标未配置 `history_days` 时的全局默认 raw 保存天数 |
| `GOMON_RETENTION_RAW_DAYS` | 90 | raw 数据保留天数（硬上限） |
| `GOMON_RETENTION_5M_DAYS` | 180 | 5 分钟趋势保留天数 |
| `GOMON_RETENTION_1H_DAYS` | 365 | 1 小时趋势保留天数 |
| `GOMON_COMPRESSION_DAYS` | 7 | raw 分区列存压缩启动延迟（天） |
| `GOMON_LOG_RETENTION_DAYS` | 90 | 操作日志与 Agent 事件日志保留天数 |
| `GOMON_SESSION_TTL_HOURS` | 24 | 登录会话有效期（1~720） |
| `GOMON_EXTERNAL_URL` | 空 | 对外访问地址（告警消息中的图表链接）；空=不带链接 |
| `GOMON_HOST_MONITOR` | 1 | hub 内置 agent 主机自监控开关 |
| `GOMON_HOST_MONITOR_INTERVAL` | 15 | 主机自监控采集间隔（秒） |
| `GOMON_HOST_MONITOR_NET_ALLOW` | 空 | 主机网卡吞吐白名单正则（空=自动排除回环/容器/隧道） |
| `GOMON_HOST_MONITOR_DOCKER` | 空 | Docker 主机监控端点（如 `unix:///var/run/docker.sock`） |
| `GOMON_HOSTMON_HOSTFS` | 空 | 容器部署时宿主机 `/proc` 挂载路径 |
| `GOMON_TRUSTED_PROXIES` | 空（不信任） | 可信反代网段（CIDR 逗号分隔），配置后才采信 `X-Forwarded-For` |
| `GOMON_METRICS_TOKEN` | 空（禁用） | Prometheus `/metrics` 端点的 Bearer 令牌，配置后才启用端点 |
| `GOMON_ALERT_NOTIFY_WORKERS` | 16 | 告警通知发送 worker 池大小 |
| `GOMON_ALERT_GROUP_THRESHOLD` | 3 | 同轮同渠道告警通知聚合阈值（0=逐条） |
| `GOMON_ALERT_FLAP_WINDOW` | 300 | 抖动抑制窗口（秒，0=禁用） |
| `GOMON_LLDP_INTERVAL` | 300 | LLDP 邻居轮询间隔（秒，0=禁用） |
| `GOMON_ENV_FILE` | `data/hub.env` | 安装向导配置文件路径（KEY=VALUE，0600） |

> **生产部署安全要求**：`GOMON_MASTER_KEY` 与 `GOMON_AGENT_REGISTRATION_TOKEN` 必须以环境变量注入（自动生成的密钥存入数据库，DB 备份泄露即全部 SNMP 凭据可解密）。DB 备份单独加密保存。

### 数据库内存调优

`timescale/timescaledb` 镜像首启按整机内存自动 tune（8GB 机 → `shared_buffers≈2.4GB`），小型部署显得占用很大。`docker-code/hub/deploy.yml` 已内置小型部署参数（`shared_buffers=256MB`、`max_connections=60`、`huge_pages=off` 等），改后 `docker compose up -d` 重建生效，数据卷不受影响。设备上百后再按需回调。

## 数据备份

```bash
# 备份（推荐 pg_dump，跨版本安全且兼容压缩 chunk）
docker exec go-mon-db pg_dump -U go-mon go-mon > backup_$(date +%Y%m%d).sql

# 恢复
cat backup.sql | docker exec -i go-mon-db psql -U go-mon go-mon
```

## 构建

```bash
make build           # 前端 dist + Go 单二进制 bin/go-mon-hub
make docker-images   # hub / agent 镜像（版本经 git describe 自动注入）
make test            # 后端测试 + 冒烟
```

版本号由构建时 `git describe --tags` 自动注入（登录页、顶栏徽标、Agent 页三处同源展示）。

## License

本项目以 [AGPL-3.0](LICENSE) 协议开源：自部署使用、修改、再分发均免费，衍生作品（含网络服务形态）须以同协议开源。商用授权（闭源集成、OEM、免除 AGPL 义务）另行联系仓库所有者。
