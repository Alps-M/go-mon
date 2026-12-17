package hostmon

import (
	"context"
	"runtime"

	"github.com/shirou/gopsutil/v4/host"

	"go-mon/internal/domain"
)

// SysInfo 采集本机静态系统信息（发行版/内核/架构），供 hello 携带并在
// hub 侧写入 devices.sys_info（主机信息面板展示内核升级等变更经 agent
// 重连对齐）。agentVersion 为 agent 二进制版本（内置 hub 路径可传 ""）。
func SysInfo(agentVersion string) *domain.HostSysInfo {
	si := &domain.HostSysInfo{
		OS:           runtime.GOOS,
		GoArch:       runtime.GOARCH,
		AgentVersion: agentVersion,
	}
	if info, err := host.InfoWithContext(context.Background()); err == nil && info != nil {
		si.Hostname = info.Hostname
		si.Platform = info.Platform
		si.PlatformVersion = info.PlatformVersion
		si.KernelVersion = info.KernelVersion
		si.KernelArch = info.KernelArch
	}
	return si
}
