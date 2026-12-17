package hostmon

import (
	"sort"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// TopProcessLimit 每轮上报的进程实例上限（对齐 Beszel processes 的 top25 思路，
// 收紧到 15 控制序列基数；按 CPU 占用降序取前 N）。
const TopProcessLimit = 15

// procSample 是单个 PID 的一次扫描采样（CPU 累计时间 + RSS 内存）。
type procSample struct {
	name string  // 进程名（聚合键）
	cpu  float64 // 累计 CPU 时间（秒，进程启动至今）
	rss  float64 // 常驻内存（字节）
}

// procRow 是聚合后的进程行（同名 PID 合并：CPU 占用 = 各 PID 差分之和，
// 内存 = 各 PID RSS 之和，进程数 = PID 计数）。
type procRow struct {
	name   string
	cpuPct float64
	memRSS float64
	pids   int
}

// procKey 把进程名转换为安全实例键（series key 不能含 '/' 等）。
func procKey(name string) string {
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

// scanProcs 扫描全部存活 PID：进程名 / 累计 CPU 时间 / RSS，键为真实 PID。
// 已退出或权限不足的 PID 跳过（进程表天然抖动，无需容错）。
func scanProcs() (map[int64]procSample, error) {
	pids, err := process.Pids()
	if err != nil {
		return nil, err
	}
	out := make(map[int64]procSample, len(pids))
	for _, pid := range pids {
		p, err := process.NewProcess(pid)
		if err != nil {
			continue // 刚退出的 PID
		}
		name, err := p.Name()
		if err != nil || name == "" {
			continue // 已退出/内核线程（可见性受限）
		}
		cpuT, err := p.Times()
		if err != nil {
			continue
		}
		s := procSample{name: name, cpu: cpuT.Total()}
		if mi, err := p.MemoryInfo(); err == nil && mi != nil {
			s.rss = float64(mi.RSS)
		}
		out[int64(pid)] = s
	}
	return out, nil
}

// aggregateProcs 按进程名聚合并选出 CPU 占用 Top N：
// 每轮 CPU 占用 = (∑本名 PID 累计 CPU 时间差分)/采集间隔 × 100；
// 首次出现的 PID 无基线，本轮仅计入内存（下一轮起 CPU 生效，避免冷启动跳变）。
// 返回 Top N 行与供下一轮差分的 per-PID CPU 基线。
func aggregateProcs(prev map[int64]float64, prevAt, at time.Time, cur map[int64]procSample) ([]procRow, map[int64]float64) {
	dt := at.Sub(prevAt).Seconds()
	type aggRow struct {
		cpuPct, memRSS float64
		pids           int
	}
	agg := map[string]*aggRow{}
	next := make(map[int64]float64, len(cur))
	for pid, s := range cur {
		a, ok := agg[s.name]
		if !ok {
			a = &aggRow{}
			agg[s.name] = a
		}
		a.memRSS += s.rss
		a.pids++
		if pc, ok := prev[pid]; ok && dt > 0 && s.cpu >= pc {
			a.cpuPct += (s.cpu - pc) / dt * 100
		}
		next[pid] = s.cpu
	}
	rows := make([]procRow, 0, len(agg))
	for name, a := range agg {
		rows = append(rows, procRow{
			name:   name,
			cpuPct: clampPct(a.cpuPct),
			memRSS: a.memRSS,
			pids:   a.pids,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].cpuPct != rows[j].cpuPct {
			return rows[i].cpuPct > rows[j].cpuPct
		}
		return rows[i].memRSS > rows[j].memRSS
	})
	if len(rows) > TopProcessLimit {
		rows = rows[:TopProcessLimit]
	}
	return rows, next
}
