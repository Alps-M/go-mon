// Package hostmon 是 agent 的主机指标采集器（Beszel 式）：
// 采集 agent 所在机器自身的运行状况（CPU/内存/负载/磁盘/网络/温度/进程/运行时长），
// 经与 SNMP 采集相同的 Uploader 通道上报，series 落在装置设备记录下：
//
//	d{id}/host/*        标量指标（CPU、内存、负载、uptime、进程数、汇总带宽、磁盘容量）
//	d{id}/host_fs/*     文件系统用量（实例 = 挂载点，标签 mountpoint/device/fstype）
//	d{id}/host_io/*     磁盘读写速率（实例 = 磁盘名，标签 device）
//	d{id}/host_net/*    网卡吞吐（实例 = 网卡名，标签 iface）
//	d{id}/host_sensors/* 温度（实例 = 传感器名，仅 Linux）
//	d{id}/host_process/* 进程明细（实例 = 进程名，同名 PID 聚合，CPU Top N）
//	d{id}/host_docker/*  Docker 容器（实例 = 容器名；Beszel Docker 集成同款口径）
//
// 全部指标为预先计算好的 gauge（速率在采集端完成差分），不依赖模板处理链。
// 跨平台基于 gopsutil v4（Linux/macOS/Windows/FreeBSD），Windows 平台的部分
// 指标天然缺失（负载/温度），自动缺省不产生样本。
package hostmon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/load"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

// DefaultInterval 是默认采集间隔（Beszel 默认 10s，这里放宽到 15s 降低写放大）。
const DefaultInterval = 15 * time.Second

// ephemeralFS 是伪文件系统集合（无持久数据，不纳入磁盘用量），
// 对齐 beszel 的 fstype 过滤名单。
var ephemeralFS = map[string]bool{
	"aufs": true, "autofs": true, "bdev": true, "binfmt_misc": true, "bpf": true,
	"cgroup": true, "cgroup2fs": true, "cgroupfs": true, "configfs": true,
	"cpuset": true, "debugfs": true, "devfs": true, "devpts": true, "devtmpfs": true,
	"efivarfs": true, "fdescfs": true, "fuse": true, "fuse.gvfs-fuse-daemon": true,
	"fusectl": true, "fuse.rpc": true, "hugetlbfs": true, "iso9660": true, "lsocFS": true,
	"mfs": true, "mqueue": true, "msdosfs": true, "nsfs": true, "overlay": true,
	"overlayfs": true, "pstore": true, "proc": true, "procfs": true, "pymount": true,
	"ramfs": true, "reiserfs": true, "romfs": true, "securityfs": true, "squashfs": true,
	"sysfs": true, "tracefs": true, "tmpfs": true, "udf": true,
}

// ephemeralPrefixes 是排除的挂载点前缀（运行时/伪目录）。
var ephemeralPrefixes = []string{
	"/proc", "/sys", "/dev", "/run", "/var/lib/docker", "/var/lib/kubelet",
	"/boot/efi",
}

// defaultNetDenyPrefixes 是默认网卡排除名单（按名称小写前缀匹配）：
// 回环/容器虚拟网卡/隧道/常见虚拟化与组网虚拟网卡（对齐 beszel 的排除习惯）。
var defaultNetDenyPrefixes = []string{
	"lo",          // 环回（lo、lo0、Loopback Pseudo-Interface）
	"docker",      // docker0
	"veth",        // 容器 veth pair
	"br-",         // docker 自定义网桥
	"zt",          // ZeroTier（zt0/ztCPFHMB…）
	"venethernet", // Windows vEthernet (Hyper-V/WSL)
	"vmnet",       // VMware NAT/bridge
	"utun",        // macOS 隧道
	"virbr",       // libvirt NAT
	"wg",          // WireGuard
	"tailscale",   // Tailscale
	"ham",         // Hamachi
	"nebula",      // Nebula overlay
}

// denyNetIface 按默认黑名单判断网卡是否跳过（全部小写匹配）。
func denyNetIface(name string) bool {
	n := strings.ToLower(name)
	for _, pre := range defaultNetDenyPrefixes {
		if strings.HasPrefix(n, pre) {
			return true
		}
	}
	return false
}

// Config 是主机采集器配置。
type Config struct {
	DeviceID int64         // 主机对应的设备记录 ID（EnsureHostDevice 创建）
	AgentID  int64         // 上报归属的 agent（内置路径传 0，统计计入内置 agent）
	Interval time.Duration // 采集间隔；<=0 使用默认
	// NetAllow 是网卡白名单正则；设置后仅匹配的网卡上报吞吐（对齐 beszel
	// bandwidth allowlist）。空 = 使用默认黑名单。
	NetAllow string
	// DockerEndpoint 是 Docker Engine API 入口（容器监控，对齐 beszel 的
	// Docker 集成）。空 = unix 默认套接字；"-" / "off" / "0" 显式关闭；
	// 也接受 tcp://host:port 与 http(s)://。套接字不可达时按轮静默跳过。
	DockerEndpoint string
	// HostFS 是宿主根文件系统在容器内的只读挂载路径（如 /hostfs，配合
	// docker volumes 挂载 `/:/hostfs:ro`）。设置后文件系统清单与用量取
	// 宿主真实视角：挂载表读 <HostFS>/proc/mounts、用量 statfs 前缀化为
	// <HostFS>/<挂载点>，卡片展示的挂载点/设备仍是宿主路径；空 = 容器自身
	// 视图（默认）。仅 Linux 有效（依赖 /proc/mounts）。
	HostFS string
	Logger         *slog.Logger
}

// Runner 周期采集本机指标并经 Uploader 上报。
type Runner struct {
	cfg    Config
	up     collector.Uploader
	logger *slog.Logger

	prev       snapshot // 上一轮计数快照（速率差分）
	hasPrev    bool
	failStreak int

	// 进程明细差分基线（host_process：per-PID 累计 CPU 时间）。
	prevProcs   map[int64]float64
	prevProcsAt time.Time
	// Docker 容器差分基线（host_docker：per-容器网络计数）与客户端。
	dockerPrev   map[string]dockerContainerState
	dockerPrevAt time.Time
	dockerHTTP   *dockerClient
	dockerFailed int // 连续失败计数（限流告警日志）

	throttle map[string]time.Time // logThrottled 状态（键 → 上次记录时间）
}

// snapshot 是速率差分所需的计数快照。
type snapshot struct {
	at   time.Time
	cpu  cpu.TimesStat
	disk map[string]disk.IOCountersStat
	net  map[string]net.IOCountersStat
}

// New 构造主机采集器。
func New(cfg Config, up collector.Uploader, logger *slog.Logger) *Runner {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Runner{cfg: cfg, up: up, logger: logger}
}

// Run 启动采集循环，阻塞直至 ctx 结束。即到即采（不带首漂移延时）。
func (r *Runner) Run(ctx context.Context) {
	r.cfg.Logger.Info("hostmon: started",
		"device", r.cfg.DeviceID, "interval", r.cfg.Interval.String(), "os", runtime.GOOS)
	r.collect(ctx) // 首轮立即采集（建立实例集与基线计数，速率下一轮起生效）
	t := time.NewTicker(r.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			r.cfg.Logger.Info("hostmon: stopped", "device", r.cfg.DeviceID)
			return
		case <-t.C:
			r.collect(ctx)
		}
	}
}

// now 为测试注入时间用的时间函数。
var now = time.Now

// collect 执行一轮采集并上报（持续运行不退出；错误计数后转 unreachable）。
func (r *Runner) collect(ctx context.Context) {
	defer func() {
		// 采集异常不终止循环（gopsutil 个别平台失败可恢复）。
		if rec := recover(); rec != nil {
			r.failStreak++
			r.cfg.Logger.Error("hostmon: recover from panic", "err", fmt.Sprint(rec))
		}
		if r.failStreak >= 4 {
			// 连续失败：设备转 unreachable 并附错误（正常恢复自动转回）。
			r.up.SubmitRealtime(ctx, proto.RealtimeUpdate{
				DeviceID: r.cfg.DeviceID, AgentID: r.cfg.AgentID,
				Status: domain.DeviceUnreachable, LastError: "host monitor collect failed", At: now(),
			})
		}
	}()
	samples, instances, err := r.CollectInto(ctx)
	if err != nil {
		r.failStreak++
		r.cfg.Logger.Warn("hostmon: collect failed", "err", err, "streak", r.failStreak)
		return
	}
	r.failStreak = 0
	ts := now()
	r.up.SubmitSamples(ctx, proto.SampleBatch{DeviceID: r.cfg.DeviceID, AgentID: r.cfg.AgentID, Samples: samples})
	for _, set := range instances {
		r.up.SubmitInstances(ctx, *set)
	}
	r.up.SubmitRealtime(ctx, proto.RealtimeUpdate{
		DeviceID: r.cfg.DeviceID, AgentID: r.cfg.AgentID,
		Status: domain.DeviceAvailable, At: ts, Samples: samples,
	})
}

// CollectInto 采集一轮全部主机指标。返回样本与各组实例集（按组名排序）。
// 速率类指标在首轮（无基线）时不上报，避免 0 速假象。
func (r *Runner) CollectInto(ctx context.Context) ([]domain.Sample, []*proto.InstanceSet, error) {
	cur := snapshot{at: now(), disk: map[string]disk.IOCountersStat{}, net: map[string]net.IOCountersStat{}}
	var samples []domain.Sample
	addScalar := func(symbol string, v float64) {
		samples = append(samples, gaugeSample(r.cfg.DeviceID, GroupHost, symbol, "", nil, v))
	}
	var instances []*proto.InstanceSet
	mkInstances := func(group string, rows []proto.InstanceSnapshot) *proto.InstanceSet {
		return &proto.InstanceSet{DeviceID: r.cfg.DeviceID, Group: group, Instances: rows}
	}

	// ---- CPU ----
	if times, err := cpu.Times(false); err == nil && len(times) > 0 {
		cur.cpu = times[0]
		if r.hasPrev {
			if util := cpuUtilPercent(r.prev.cpu, times[0]); util >= 0 {
				addScalar("cpu_util", util)
			}
		}
	}
	if cores, err := cpu.Counts(true); err == nil && cores > 0 {
		addScalar("cpu_cores", float64(cores))
	}

	// ---- 负载（Windows 无 loadavg，自动缺省）----
	if avg, err := load.Avg(); err == nil {
		addScalar("load1", avg.Load1)
		addScalar("load5", avg.Load5)
		addScalar("load15", avg.Load15)
	}

	// ---- 内存 / 交换 ----
	if vm, err := mem.VirtualMemory(); err == nil {
		addScalar("mem_total", float64(vm.Total))
		addScalar("mem_used", float64(vm.Used))
		addScalar("mem_used_pct", clampPct(vm.UsedPercent))
	}
	if sw, err := mem.SwapMemory(); err == nil && sw.Total > 0 {
		addScalar("swap_total", float64(sw.Total))
		addScalar("swap_used", float64(sw.Used))
		addScalar("swap_used_pct", clampPct(sw.UsedPercent))
	}

	// ---- 进程数 / 运行时长 ----
	if pids, err := process.Pids(); err == nil {
		addScalar("processes", float64(len(pids)))
	}
	if up, err := host.Uptime(); err == nil {
		addScalar("uptime", float64(up))
	} // ---- 文件系统用量（host_fs）----
	fsUsed := map[string]bool{}
	type fsInst struct {
		key    string
		labels map[string]string
		total  float64
		used   float64
		pct    float64
	}
	fsList := []fsInst{}
	if parts, err := fsPartitions(r.cfg.HostFS); err == nil {
		seenDev := map[string]bool{}
		for _, p := range parts {
			if !usableFS(p, seenDev) {
				continue
			}
			usage, err := disk.Usage(fsUsagePath(r.cfg.HostFS, p.Mountpoint))
			if err != nil || usage.Total <= 0 {
				continue // 已弹出/无容量（如光驱），或 HostFS 前缀下不可见
			}
			key := fsKey(p.Mountpoint, fsUsed)
			seenDev[p.Device] = true
			fsList = append(fsList, fsInst{
				key: key,
				labels: map[string]string{
					"mountpoint": p.Mountpoint, "device": p.Device, "fstype": p.Fstype,
				},
				total: float64(usage.Total), used: float64(usage.Used), pct: clampPct(usage.UsedPercent),
			})
		}
	}
	sort.Slice(fsList, func(i, j int) bool { return fsList[i].labels["mountpoint"] < fsList[j].labels["mountpoint"] })
	// 磁盘容量汇总（Beszel 系统条：总容量/已用；对去重后的物理文件系统求和）。
	var diskCapSum, diskUsedSum float64
	for _, f := range fsList {
		diskCapSum += f.total
		diskUsedSum += f.used
	}
	if diskCapSum > 0 {
		addScalar("disk_capacity", diskCapSum)
		addScalar("disk_used", diskUsedSum)
	}
	for _, f := range fsList {
		if f.total > 0 {
			samples = append(samples,
				gaugeSample(r.cfg.DeviceID, GroupFS, "disk_total", f.key, f.labels, f.total),
				gaugeSample(r.cfg.DeviceID, GroupFS, "disk_used", f.key, f.labels, f.used),
				gaugeSample(r.cfg.DeviceID, GroupFS, "disk_used_pct", f.key, f.labels, f.pct),
			)
		}
	}

	// ---- 磁盘 IO 速率（host_io）----
	if ios, err := disk.IOCounters(); err == nil {
		for name, io := range ios {
			if skipDiskDevice(name) {
				continue
			}
			cur.disk[name] = io
		}
	}

	// ---- 网卡吞吐（host_net）----
	if nios, err := net.IOCounters(true); err == nil {
		var allow *regexp.Regexp
		if r.cfg.NetAllow != "" {
			if re, err := regexp.Compile(r.cfg.NetAllow); err == nil {
				allow = re
			}
		}
		for _, io := range nios {
			if io.Name == "" {
				continue
			}
			if allow != nil {
				if !allow.MatchString(io.Name) {
					continue
				}
			} else if denyNetIface(io.Name) {
				continue
			}
			cur.net[io.Name] = io
		}
	}

	// 汇总带宽（Beszel 首图带宽：全部计入网卡 in/out 之和，差分口径同网卡）。
	if r.hasPrev {
		if dt := cur.at.Sub(r.prev.at).Seconds(); dt > 0 {
			var inSum, outSum, hits float64
			for name, io := range cur.net {
				prev, ok := r.prev.net[name]
				if !ok {
					continue // 本轮才出现的网卡，无基线不做差分
				}
				hits++
				if in := int64(io.BytesRecv) - int64(prev.BytesRecv); in >= 0 {
					inSum += float64(in)
				}
				if out := int64(io.BytesSent) - int64(prev.BytesSent); out >= 0 {
					outSum += float64(out)
				}
			}
			if hits > 0 {
				addScalar("net_in_bps_total", inSum/dt)
				addScalar("net_out_bps_total", outSum/dt)
			}
		}
	}

	// ---- 温度（host_sensors，仅 Linux）----
	sensors := readSensors()
	for _, s := range sensors {
		key := fsKey(s.name, fsUsed) // 复用去重工具（同名传感器加后缀）
		samples = append(samples, gaugeSample(r.cfg.DeviceID, GroupSensors, "temp", key,
			map[string]string{"sensor": s.name}, s.celsius))
	}

	// 文件系统实例集（含标签，供 UI 展示真实挂载点）
	if len(fsList) > 0 {
		rows := make([]proto.InstanceSnapshot, 0, len(fsList))
		for _, f := range fsList {
			rows = append(rows, proto.InstanceSnapshot{Key: f.key, Labels: f.labels})
		}
		instances = append(instances, mkInstances(GroupFS, rows))
	}
	// 磁盘 IO 实例 + 速率（有基线后才产生速率样本）
	if len(cur.disk) > 0 {
		rows := make([]proto.InstanceSnapshot, 0, len(cur.disk))
		names := sortedKeysIO(cur.disk)
		for _, name := range names {
			io := cur.disk[name]
			rows = append(rows, proto.InstanceSnapshot{Key: name, Labels: map[string]string{"device": name}})
			if !r.hasPrev {
				continue
			}
			prev, ok := r.prev.disk[name]
			if !ok {
				continue
			}
			dt := cur.at.Sub(r.prev.at).Seconds()
			if dt <= 0 {
				continue
			}
			if rb := io.ReadBytes - prev.ReadBytes; rb >= 0 {
				samples = append(samples, gaugeSample(r.cfg.DeviceID, GroupIO, "disk_read_bps", name,
					map[string]string{"device": name}, float64(rb)/dt))
			}
			if wb := io.WriteBytes - prev.WriteBytes; wb >= 0 {
				samples = append(samples, gaugeSample(r.cfg.DeviceID, GroupIO, "disk_write_bps", name,
					map[string]string{"device": name}, float64(wb)/dt))
			}
		}
		instances = append(instances, mkInstances(GroupIO, rows))
	}
	// 网卡实例 + 吞吐
	if len(cur.net) > 0 {
		rows := make([]proto.InstanceSnapshot, 0, len(cur.net))
		for _, name := range sortedKeysNet(cur.net) {
			io := cur.net[name]
			labels := map[string]string{"iface": name}
			rows = append(rows, proto.InstanceSnapshot{Key: name, Labels: labels})
			if !r.hasPrev {
				continue
			}
			prev, ok := r.prev.net[name]
			if !ok {
				continue
			}
			dt := cur.at.Sub(r.prev.at).Seconds()
			if dt <= 0 {
				continue
			}
			if in := io.BytesRecv - prev.BytesRecv; in >= 0 {
				samples = append(samples, gaugeSample(r.cfg.DeviceID, GroupNet, "net_in_bps", name,
					labels, float64(in)/dt))
			}
			if out := io.BytesSent - prev.BytesSent; out >= 0 {
				samples = append(samples, gaugeSample(r.cfg.DeviceID, GroupNet, "net_out_bps", name,
					labels, float64(out)/dt))
			}
		}
		instances = append(instances, mkInstances(GroupNet, rows))
	}
	// 传感器实例集
	if len(sensors) > 0 {
		rows := make([]proto.InstanceSnapshot, 0, len(sensors))
		for _, s := range sensors {
			rows = append(rows, proto.InstanceSnapshot{
				Key: fsKey(s.name, fsUsed), Labels: map[string]string{"sensor": s.name},
			})
		}
		instances = append(instances, mkInstances(GroupSensors, rows))
	}

	// ---- 进程明细（host_process，Beszel processes 风格：同名聚合 + CPU Top N）----
	if procs, err := scanProcs(); err == nil {
		rows, next := aggregateProcs(r.prevProcs, r.prevProcsAt, cur.at, procs)
		r.prevProcs, r.prevProcsAt = next, cur.at
		if len(rows) > 0 {
			prows := make([]proto.InstanceSnapshot, 0, len(rows))
			for _, pr := range rows {
				key := procKey(pr.name)
				labels := map[string]string{"pname": pr.name}
				prows = append(prows, proto.InstanceSnapshot{Key: key, Labels: labels})
				if pr.cpuPct > 0 {
					samples = append(samples, gaugeSample(r.cfg.DeviceID, GroupProcess,
						"proc_cpu_pct", key, labels, pr.cpuPct))
				}
				samples = append(samples,
					gaugeSample(r.cfg.DeviceID, GroupProcess, "proc_mem_rss", key, labels, pr.memRSS),
					gaugeSample(r.cfg.DeviceID, GroupProcess, "proc_pids", key, labels, float64(pr.pids)),
				)
			}
			instances = append(instances, mkInstances(GroupProcess, prows))
		}
	} else {
		r.logThrottled("warn", "hostmon: scan processes failed", err)
	}

	// ---- Docker 容器（host_docker，Beszel Docker 集成风格）----
	if !dockerDisabled(r.cfg.DockerEndpoint) {
		r.collectDocker(ctx, cur.at, &samples, &instances, mkInstances)
	}

	// 更新基线
	r.prev = cur
	r.hasPrev = true
	return samples, instances, nil
}

// gaugeSample 构造数值样本。
func gaugeSample(deviceID int64, group, symbol, instance string, labels map[string]string, v float64) domain.Sample {
	return domain.Sample{
		SeriesKey: domain.SeriesKey(deviceID, group, symbol, instance),
		Kind:      domain.SampleNumeric,
		TS:        now(),
		Value:     v,
		Labels:    labels,
	}
}

// cpuUtilPercent 由两次 CPU 时间快照差分出使用率百分比（0~100；异常返回 -1）。
func cpuUtilPercent(prev, cur cpu.TimesStat) float64 {
	busy := func(t cpu.TimesStat) float64 { return t.Total() - t.Idle - t.Iowait }
	dbusy := busy(cur) - busy(prev)
	dtotal := cur.Total() - prev.Total()
	if dtotal <= 0 {
		return -1
	}
	return clampPct(dbusy / dtotal * 100)
}

// clampPct 将百分比夹在 0~100。
func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// logThrottled 是同一条消息的限流告警：首次出现立即记录，其后至多每分钟一条。
// 键 = level+msg；args 附加计数等上下文。采集循环单 goroutine 调用，无并发。
func (r *Runner) logThrottled(level, msg string, err error, args ...any) {
	if r.throttle == nil {
		r.throttle = map[string]time.Time{}
	}
	k := level + "|" + msg
	nowT := now()
	if last, ok := r.throttle[k]; ok && nowT.Sub(last) < time.Minute {
		return
	}
	r.throttle[k] = nowT
	all := append([]any{"err", err}, args...)
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "info":
		lv = slog.LevelInfo
	case "warn":
		lv = slog.LevelWarn
	default:
		lv = slog.LevelError
	}
	r.cfg.Logger.Log(context.Background(), lv, msg, all...)
}

// fsPartitions 返回文件系统挂载清单。HostFS 为空时走 gopsutil（容器/原生各取
// 自身视角）；否则解析 <HostFS>/proc/mounts（宿主挂载表），挂载点/设备字段保持
// 宿主真实值，供磁盘用量卡片展示真实路径。
func fsPartitions(hostFS string) ([]disk.PartitionStat, error) {
	if hostFS == "" {
		return disk.Partitions(false)
	}
	return parseHostMounts(filepath.Join(hostFS, "proc", "mounts"), hostFS)
}

// fsUsagePath 计算用量探测路径：容器原生视角直接用挂载点；宿主视角前缀化为
// <HostFS>/<挂载点>（statfs 的是宿主根只读挂载下的对应目录，数值即宿主真实值）。
func fsUsagePath(hostFS, mountpoint string) string {
	if hostFS == "" {
		return mountpoint
	}
	return filepath.Join(hostFS, mountpoint)
}

// parseHostMounts 解析 /proc/mounts 格式（device mountpoint fstype opts…，
// 挂载点中空格/制表/反斜杠等以八进制转义存储）。仅保留位于 hostFS 前缀下的
// 挂载——宿主根只读挂进容器后，宿主真实文件系统以 <hostFS>/… 形式出现，
// 容器自身命名空间条目（overlay、/etc/hosts、容器卷等）不带前缀，据此剔除；
// 返回前剥掉前缀：宿主根还原为 "/"，卡片展示与用量键即为宿主真实路径。
// 解析失败（如文件不存在）返回错误，由调用方按整组跳过处理。
func parseHostMounts(path, hostFS string) ([]disk.PartitionStat, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var parts []disk.PartitionStat
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		mp := unescapeMount(fields[1])
		underPrefix := mp == hostFS || strings.HasPrefix(mp, hostFS+string(os.PathSeparator))
		if !underPrefix {
			continue // 容器自身命名空间条目不在宿主根挂载内
		}
		if mp == hostFS {
			mp = "/" // 宿主根
		} else {
			mp = strings.TrimPrefix(mp, hostFS)
		}
		parts = append(parts, disk.PartitionStat{
			Device: fields[0], Mountpoint: mp, Fstype: fields[2], Opts: fields[3:],
		})
	}
	return parts, nil
}

// unescapeMount 还原挂载点八进制转义（\040 空格、\011 制表、\012 换行、\134 反斜杠）。
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if i+4 <= len(s) && s[i] == '\\' {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// usableFS 判断分区是否计入磁盘用量：跳过伪文件系统、重复设备（bind 挂载）、
// 排除前缀路径。
func usableFS(p disk.PartitionStat, seenDev map[string]bool) bool {
	ft := strings.ToLower(p.Fstype)
	if ephemeralFS[ft] {
		return false
	}
	if seenDev[p.Device] {
		return false // 同一设备多次挂载（bind/overlay），只保留首个
	}
	for _, pre := range ephemeralPrefixes {
		if strings.HasPrefix(p.Mountpoint, pre) && p.Mountpoint != "/" {
			// /run/xxx、/proc/xxx 等伪路径；注意 /run 自身不误伤真实盘
			return false
		}
	}
	return true
}

// fsKey 把挂载点转换为安全实例键（series key 不能含 '/'），并保证唯一。
// 原始路径通过标签 mountpoint 原样展示，键仅作路由标识。
func fsKey(mountpoint string, used map[string]bool) string {
	k := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ' ', ':':
			return '%'
		}
		return r
	}, mountpoint)
	if k == "" {
		k = "root"
	}
	base := k
	for i := 2; used[k]; i++ {
		k = base + "-" + strconv.Itoa(i)
	}
	used[k] = true
	return k
}

// skipDiskDevice 过滤无关磁盘设备（回环/内存盘；Windows 命名保持原样）。
func skipDiskDevice(name string) bool {
	n := strings.ToLower(name)
	for _, pre := range []string{"loop", "ram", "zram", "fd", "sr", "md"} {
		if strings.HasPrefix(n, pre) {
			return true
		}
	}
	return name == ""
}

func sortedKeysIO(m map[string]disk.IOCountersStat) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedKeysNet(m map[string]net.IOCountersStat) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
