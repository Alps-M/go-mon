package hostmon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

// DockerEndpointDefault 是本机 Docker 的默认套接字。
const DockerEndpointDefault = "unix:///var/run/docker.sock"

// dockerMaxContainers 单轮统计的容器上限（按名称排序取前 N），控制序列基数；
// 超出部分跳过并记日志。与 Beszel 的容器面板定位一致——监控长期运行的服务容器。
const dockerMaxContainers = 30

// dockerClient 是极简 Docker Engine API 客户端（仅 list + stats 两个接口，
// 标准库实现，不引第三方依赖）。
type dockerClient struct {
	base string // 请求根（unix 是占位 host，tcp/http 是完整 URL 根）
	http *http.Client
}

// newDockerClient 按 endpoint 构造客户端。
// 支持三种形态：
//
//	""（默认 unix:///var/run/docker.sock）
//	unix:///path/to/socket
//	tcp://host:port / http(s)://host[:port]
func newDockerClient(endpoint string) (*dockerClient, error) {
	if endpoint == "" {
		endpoint = DockerEndpointDefault
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("docker endpoint %q: %w", endpoint, err)
	}
	c := &dockerClient{}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	switch u.Scheme {
	case "unix", "":
		path := u.Path
		if path == "" {
			path = "/var/run/docker.sock"
		}
		if _, err := net.DialTimeout("unix", path, 2*time.Second); err != nil {
			return nil, fmt.Errorf("docker socket %s: %w", path, err)
		}
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}
		c.base = "http://docker" // unix 场景的占位 Host
	case "tcp", "http", "https":
		if u.Scheme == "tcp" {
			c.base = "http://" + u.Host
		} else {
			c.base = u.Scheme + "://" + u.Host
		}
	default:
		return nil, fmt.Errorf("unsupported docker endpoint scheme: %q", u.Scheme)
	}
	tr.ResponseHeaderTimeout = 5 * time.Second
	c.http = &http.Client{Transport: tr, Timeout: 8 * time.Second}
	return c, nil
}

// dockerContainerRaw 是 /containers/json 列表项（只取所需字段）。
type dockerContainerRaw struct {
	ID    string   `json:"Id"`
	Names []string `json:"Names"`
	State string   `json:"State"`
	Image string   `json:"Image"`
}

// dockerContainerState 是单容器的跨轮差分基线（容器网络需要计数差分）。
type dockerContainerState struct {
	rx uint64
	tx uint64
}

// list 返回全部运行中的容器（按首个名称排序；超出上限的截断，short=true 提示）。
func (c *dockerClient) list(ctx context.Context) (rows []dockerContainerRaw, short bool, err error) {
	all, err := getJSON[[]dockerContainerRaw](ctx, c, "/containers/json")
	if err != nil {
		return nil, false, err
	}
	for _, ct := range all {
		if !strings.EqualFold(ct.State, "running") {
			continue // Beszel 仅监控运行中的容器
		}
		rows = append(rows, ct)
	}
	sort.Slice(rows, func(i, j int) bool { return dockerName(rows[i]) < dockerName(rows[j]) })
	if len(rows) > dockerMaxContainers {
		rows = rows[:dockerMaxContainers]
		short = true
	}
	return rows, short, nil
}

// dockerName 取容器显示名（首位 / 去前导斜杠）。
func dockerName(ct dockerContainerRaw) string {
	if len(ct.Names) == 0 || ct.Names[0] == "" {
		return ct.ID
	}
	return strings.TrimPrefix(ct.Names[0], "/")
}

// dockerStatsRaw 是 /containers/{id}/stats?stream=false 的子集。
type dockerStatsRaw struct {
	CPU struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs     int    `json:"online_cpus"`
	} `json:"cpu_stats"`
	PreCPU struct {
		CPUUsage struct {
			TotalUsage uint64 `json:"total_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
	} `json:"precpu_stats"`
	Memory struct {
		Usage uint64            `json:"usage"`
		Limit uint64            `json:"limit"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

// stats 拉取单容器瞬时统计（stream=false）。
func (c *dockerClient) stats(ctx context.Context, id string) (dockerStatsRaw, error) {
	// 容器 ID 由 Docker 返回（十六进制），仍转义路径段保险。
	return getJSON[dockerStatsRaw](ctx, c,
		"/containers/"+(&url.URL{Path: id}).EscapedPath()+"/stats?stream=false")
}

// getJSON 通用 GET + JSON 解码（泛型宿主为独立函数，便于测试注入）。
func getJSON[T any](ctx context.Context, c *dockerClient, path string) (T, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		var zero T
		return zero, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var zero T
		return zero, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		var zero T
		return zero, fmt.Errorf("%s: HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		var zero T
		return zero, fmt.Errorf("%s: decode: %w", path, err)
	}
	return v, nil
}

// containerCPUPercent 由 precpu/cpu 双快照差分出容器 CPU 百分比（Docker CLI 公式）：
// (cpuTotal-preTotal)/(system-preSystem) × 在线核数 × 100。
func containerCPUPercent(st dockerStatsRaw) float64 {
	dCpu := float64(st.CPU.CPUUsage.TotalUsage) - float64(st.PreCPU.CPUUsage.TotalUsage)
	dSys := float64(st.CPU.SystemCPUUsage) - float64(st.PreCPU.SystemCPUUsage)
	if dSys <= 0 || dCpu < 0 {
		return -1
	}
	cpus := float64(st.CPU.OnlineCPUs)
	if cpus <= 0 {
		cpus = float64(len(st.CPU.CPUUsage.PercpuUsage))
	}
	if cpus <= 0 {
		cpus = 1
	}
	return clampPct(dCpu / dSys * cpus * 100)
}

// containerMemUsed 计算 Docker CLI 同口径的容器内存用量：
// usage - 缓存（Linux cgroup v2: stats.inactive_file；v1: stats.cache；
// Windows: stats.private_working_set）。
func containerMemUsed(st dockerStatsRaw) float64 {
	stts := st.Memory.Stats
	cache := stts["inactive_file"]
	if cache == 0 {
		cache = stts["cache"]
	}
	if cache == 0 {
		cache = stts["private_working_set"]
	}
	used := float64(st.Memory.Usage) - float64(cache)
	if used < 0 {
		used = float64(st.Memory.Usage)
	}
	return used
}

// dockerKey 把容器名转换为安全实例键（series key 不能含 '/' 等）。
func dockerKey(name string) string {
	k := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ' ', ':':
			return '%'
		}
		return r
	}, name)
	if k == "" {
		return "noname"
	}
	return k
}

// dockerDisabled 判断 Docker 采集是否被显式关闭（-" off 0 none false）。
func dockerDisabled(endpoint string) bool {
	switch strings.ToLower(strings.TrimSpace(endpoint)) {
	case "-", "off", "0", "none", "false":
		return true
	}
	return false
}

// collectDocker 采集一轮 Docker 容器指标（CPU/内存/容器网络速率）。
// 套接字不可达或 Docker 未安装属正常场景：按连续失败限流告警，不产生样本。
func (r *Runner) collectDocker(ctx context.Context, at time.Time, samples *[]domain.Sample,
	instances *[]*proto.InstanceSet, mk func(string, []proto.InstanceSnapshot) *proto.InstanceSet) {

	const cycleBudget = 10 * time.Second // 单轮容器统计总预算（超时跳过剩余容器）
	if dockerDisabled(r.cfg.DockerEndpoint) {
		return
	}
	if r.dockerHTTP == nil {
		cl, err := newDockerClient(r.cfg.DockerEndpoint)
		if err != nil {
			r.dockerFailed++
			r.logThrottled("debug", "hostmon: docker unavailable", err, r.dockerFailed)
			return
		}
		r.dockerHTTP = cl
	}
	cctx, cancel := context.WithTimeout(ctx, cycleBudget)
	defer cancel()

	containers, short, err := r.dockerHTTP.list(cctx)
	if err != nil {
		r.dockerFailed++
		r.logThrottled("warn", "hostmon: docker list failed", err, r.dockerFailed)
		return
	}
	r.dockerFailed = 0
	if short {
		r.logThrottled("info", "hostmon: docker containers capped", nil, dockerMaxContainers)
	}
	if len(containers) == 0 {
		r.dockerPrev = map[string]dockerContainerState{}
		// 全部容器已停止：提交空实例集，让 hub 清掉上一轮的容器行（表不留残行）。
		*instances = append(*instances, mk(GroupDocker, []proto.InstanceSnapshot{}))
		return
	}

	newPrev := make(map[string]dockerContainerState, len(containers))
	dt := at.Sub(r.dockerPrevAt).Seconds()
	irows := make([]proto.InstanceSnapshot, 0, len(containers))
	for _, ct := range containers {
		st, err := r.dockerHTTP.stats(cctx, ct.ID)
		if err != nil || cctx.Err() != nil {
			if ctx.Err() == nil { // 采集循环仍活着才值得记日志
				r.logThrottled("debug", "hostmon: docker stats failed", err, dockerName(ct))
			}
			continue
		}
		name := dockerName(ct)
		key := dockerKey(name)
		labels := map[string]string{"cname": name, "image": ct.Image, "status": ct.State}
		irows = append(irows, proto.InstanceSnapshot{Key: key, Labels: labels})

		// CPU / 内存（瞬时值，无需本地差分）
		if pct := containerCPUPercent(st); pct >= 0 {
			*samples = append(*samples, gaugeSample(r.cfg.DeviceID, GroupDocker,
				"container_cpu_pct", key, labels, pct))
		}
		used := containerMemUsed(st)
		*samples = append(*samples, gaugeSample(r.cfg.DeviceID, GroupDocker,
			"container_mem_used", key, labels, used))
		if st.Memory.Limit > 0 {
			*samples = append(*samples, gaugeSample(r.cfg.DeviceID, GroupDocker,
				"container_mem_pct", key, labels, clampPct(used/float64(st.Memory.Limit)*100)))
		}

		// 容器网络（累计计数 → 跨轮差分出速率；首轮仅记基线）
		var rxSum, txSum uint64
		for _, n := range st.Networks {
			rxSum += n.RxBytes
			txSum += n.TxBytes
		}
		newPrev[ct.ID] = dockerContainerState{rx: rxSum, tx: txSum}
		if prev, ok := r.dockerPrev[ct.ID]; ok && dt > 0 {
			if in := int64(rxSum) - int64(prev.rx); in >= 0 {
				*samples = append(*samples, gaugeSample(r.cfg.DeviceID, GroupDocker,
					"container_net_in_bps", key, labels, float64(in)/dt))
			}
			if out := int64(txSum) - int64(prev.tx); out >= 0 {
				*samples = append(*samples, gaugeSample(r.cfg.DeviceID, GroupDocker,
					"container_net_out_bps", key, labels, float64(out)/dt))
			}
		}
	}
	r.dockerPrev = newPrev
	r.dockerPrevAt = at
	if len(irows) > 0 {
		*instances = append(*instances, mk(GroupDocker, irows))
	}
}
