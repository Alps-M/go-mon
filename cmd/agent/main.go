// Command agent 是 go-mon 的远程采集代理：部署在能 SNMP 可达目标设备的
// 网络区域（跳板/管理节点），通过 WebSocket 出站连接 hub，接收采集计划、
// 就地执行采集并回传数据。hub 地址与令牌由命令行或环境变量提供。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go-mon/internal/agent"
	"go-mon/internal/collector"
	"go-mon/internal/hostmon"
	"go-mon/internal/version"
)

// agentVersion 引用统一版本源（internal/version）：与 hub 共用同一 ldflags
// 注入值，保证双端版本一致（整改 F-7 前置）。
var agentVersion = version.Version

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	var (
		hubURL         = flag.String("hub", envOr("GOMON_AGENT_HUB", ""), "hub WebSocket 地址，如 wss://hub:8091/api/agent/ws")
		token          = flag.String("token", os.Getenv("GOMON_AGENT_TOKEN"), "接入令牌（hub 创建 agent 时签发）")
		timeoutSecs    = flag.Int("snmp-timeout", envInt("GOMON_SNMP_TIMEOUT_SECONDS", 3), "SNMP 单请求超时（秒）")
		retries        = flag.Int("snmp-retries", envInt("GOMON_SNMP_RETRIES", 2), "SNMP 重试次数")
		maxRepetitions = flag.Int("snmp-max-repetitions", envInt("GOMON_SNMP_MAX_REPETITIONS", 25), "GETBULK 每次对象数")
		lldpInterval   = flag.Int("lldp-interval", envInt("GOMON_LLDP_INTERVAL", 300), "LLDP 邻居轮询间隔（秒，0 = 禁用）")
		insecureTLS    = flag.Bool("insecure", envInt("GOMON_AGENT_INSECURE_TLS", 0) == 1, "跳过 hub TLS 证书校验（自签名场景）")
		spoolDB        = flag.String("spool-db", envOr("GOMON_AGENT_SPOOL_DB", "go-mon-agent-spool.db"), "断链缓冲 SQLite 路径（:memory: 关闭落盘缓冲）")
		spoolMaxAgeH   = flag.Int("spool-max-age-hours", envInt("GOMON_AGENT_SPOOL_MAX_AGE_HOURS", 48), "缓冲记录保留时长（小时）")
		spoolMaxSizeMB = flag.Int("spool-max-size-mb", envInt("GOMON_AGENT_SPOOL_MAX_SIZE_MB", 100), "缓冲文件大小上限（MB，超限清理最旧一半）")
		name           = flag.String("name", envOr("GOMON_AGENT_NAME", ""), "agent 名称：设置后 -token 视为 hub 注册令牌，自动自注册")
		region         = flag.String("region", envOr("GOMON_AGENT_REGION", ""), "区域说明（自注册时随名称提交）")
		hostMonitor    = flag.Bool("host-monitor", envInt("GOMON_AGENT_HOST_MONITOR", 1) == 1, "开启主机自监控（Beszel 式采集本机 CPU/内存/磁盘/网络等）")
		hostInterval   = flag.Int("host-interval", envInt("GOMON_HOST_MONITOR_INTERVAL", 15), "主机采集间隔（秒）")
		hostNetAllow   = flag.String("host-net-allow", os.Getenv("GOMON_HOST_MONITOR_NET_ALLOW"), "网卡吞吐白名单正则（空 = 默认排除回环/容器/隧道）")
		hostDocker     = flag.String("host-docker", envStr("GOMON_HOST_MONITOR_DOCKER", ""), "Docker Engine API 入口（空 = 默认 unix:///var/run/docker.sock；- 关闭容器监控）")
		hostFS         = flag.String("host-fs", envOr("GOMON_HOSTMON_HOSTFS", ""), "宿主根文件系统在容器内的只读挂载路径（如 /hostfs，配合挂载 /:/hostfs:ro；设置后文件系统用量取宿主真实视角）")
		showVer        = flag.Bool("v", false, "输出版本号（internal/version 构建注入值）后退出")
	)
	flag.Parse()
	// -v 版本校验出口：容器构建后验证 ldflags 注入是否生效（应显示 git describe 推导值而非 dev）
	if *showVer {
		bt := version.BuildTime
		if bt == "" {
			bt = "未知构建时间"
		}
		fmt.Printf("go-mon-agent %s (built %s)\n", agentVersion, bt)
		return
	}

	if *hubURL == "" || *token == "" {
		// 精确指出缺失项与获取途径——容器部署时这些值来自
		// GOMON_AGENT_HUB / GOMON_AGENT_TOKEN（deploy.yml 已映射），
		// 典型原因是 .env 的 AGENT_TOKEN 留空。
		var missing []string
		if *hubURL == "" {
			missing = append(missing, "hub 地址（-hub / GOMON_AGENT_HUB，如 ws://hub主机:8091/api/agent/ws）")
		}
		if *token == "" {
			missing = append(missing, "接入令牌（-token / GOMON_AGENT_TOKEN：Web 注册一次性令牌直连，或与 hub .env REGISTRATION_TOKEN 同值自注册）")
		}
		logger.Error(fmt.Sprintf("agent: 启动配置缺失：%s（.env 的 AGENT_TOKEN/AGENT_HUB_URL 留空即报此错）", strings.Join(missing, "；")))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rc := collector.DefaultRunnerConfig()
	rc.Timeout = time.Duration(*timeoutSecs) * time.Second
	rc.Retries = *retries
	rc.MaxRepetitions = *maxRepetitions
	rc.LLDPInterval = time.Duration(*lldpInterval) * time.Second

	link := agent.NewHubLink(*hubURL, *token, agentVersion, rc, logger)
	if *insecureTLS {
		link.UseInsecureTLS()
	}
	// 主机自监控开启：以 hub 下发的 MsgHostCtl 为准启停 hostmon 采集器。
	// Welcome 携带 device_id 时会先收到一条合成的开启指令（兼容未下发 ctl 的
	// hub），随后 hub 的正式指令（含页面开关与间隔）覆盖之；本地开关关闭时
	// host_ctl 消息一律忽略（站点级 kill switch 保持有效）。
	if *hostMonitor {
		hostname := hostmon.Hostname()
		link.EnableHostMonitor(hostname, hostmon.SysInfo(agentVersion))
		go runHostMonitorController(ctx, link, *hostInterval, *hostNetAllow, *hostDocker, *hostFS, logger)
		logger.Info("agent: host monitor enabled", "interval_secs", *hostInterval)
	}
	if *spoolDB != "" && *spoolDB != ":memory:" {
		opts := agent.DefaultSpoolOptions()
		if *spoolMaxAgeH > 0 {
			opts.MaxAge = time.Duration(*spoolMaxAgeH) * time.Hour
		}
		if *spoolMaxSizeMB > 0 {
			opts.MaxBytes = int64(*spoolMaxSizeMB) << 20
		}
		spool, err := agent.OpenSpool(*spoolDB, opts)
		if err != nil {
			logger.Error("agent: open spool failed", "err", err)
			os.Exit(1)
		}
		defer spool.Close()
		link.AttachSpool(spool)
		go spool.RunPurgeLoop(ctx)
		logger.Info("agent: offline spool enabled", "path", *spoolDB,
			"max_age_hours", *spoolMaxAgeH, "max_size_mb", *spoolMaxSizeMB)
	}
	if *name != "" {
		// Beszel 式自注册：-name 存在时 -token 为 hub 注册令牌。
		regCtx, cancelReg := context.WithTimeout(ctx, 15*time.Second)
		if err := link.RegisterSelf(regCtx, *name, *token, *region); err != nil {
			cancelReg()
			logger.Error("agent: self-registration failed", "err", err)
			os.Exit(1)
		}
		cancelReg()
	}
	logger.Info("agent: starting", "hub", *hubURL, "version", agentVersion)

	link.Run(ctx)
	logger.Info("agent: stopped")
}

// runHostMonitorController 消费 hub 下发的 MsgHostCtl，按需启动/停止/换间隔
// 重建 hostmon 采集器。每条指令幂等：与当前运行态一致时零动作。
// 运行态与启停全部在同一 goroutine 串行化（通道顺序即指令顺序）。
func runHostMonitorController(ctx context.Context, link *agent.HubLink, defaultIntervalSecs int,
	netAllow, dockerEndpoint, hostFS string, logger *slog.Logger) {
	type instance struct {
		cancel   context.CancelFunc
		deviceID int64
		interval time.Duration
	}
	var cur *instance

	start := func(deviceID int64, interval time.Duration) {
		if cur != nil && cur.deviceID == deviceID && cur.interval == interval {
			return
		}
		if cur != nil {
			cur.cancel()
			cur = nil
		}
		runCtx, cancel := context.WithCancel(ctx)
		go func() {
			hostmon.New(hostmon.Config{
				DeviceID:       deviceID,
				AgentID:        link.RemoteAgentID(), // 归属远程 agent（区分内置路径统计）
				Interval:       interval,
				NetAllow:       netAllow,
				DockerEndpoint: dockerEndpoint,
				HostFS:         hostFS,
				Logger:         logger,
			}, link, logger).Run(runCtx)
		}()
		cur = &instance{cancel: cancel, deviceID: deviceID, interval: interval}
		logger.Info("agent: host monitor running", "device", deviceID, "interval", interval.String())
	}
	defer func() {
		if cur != nil {
			cur.cancel()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case ctl, ok := <-link.HostCtlStream():
			if !ok {
				return
			}
			// 关闭指令或非法载荷：停采集（保留设备记录；hub 已将其置 unknown）。
			if !ctl.Enabled || ctl.DeviceID <= 0 {
				if cur != nil {
					cur.cancel()
					cur = nil
					logger.Info("agent: host monitor stopped")
				}
				continue
			}
			interval := time.Duration(defaultIntervalSecs) * time.Second
			if interval <= 0 {
				interval = hostmon.DefaultInterval
			}
			if ctl.IntervalSec > 0 {
				interval = time.Duration(ctl.IntervalSec) * time.Second
			}
			start(ctl.DeviceID, interval)
		}
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// envStr 读取字符串环境变量（空串不改写 fallback；显式传 "-" 等关闭值由消费方落识别）。
func envStr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
