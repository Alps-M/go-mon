package hostmon

// HostTemplateKey 是内置主机自监控采集模板的 template 字段（唯一键）。
// 卡片/触发器/系列注册表统一由 internal/template/builtin/host-monitor.yaml 承载
// （kind: host），hub 启动时同步进 templates 表，主机组 host 设备的模板绑定、
// 默认布局播种见 internal/storage/hosts.go。
const HostTemplateKey = "host-monitor"

// 组名常量：与内置主机模板的 metric_groups 及图表引用保持一致。
const (
	GroupHost    = "host"         // 标量指标组（CPU/内存/负载/uptime/进程/汇总带宽/磁盘容量）
	GroupFS      = "host_fs"      // 文件系统用量
	GroupIO      = "host_io"      // 磁盘 IO 速率
	GroupNet     = "host_net"     // 网卡吞吐
	GroupSensors = "host_sensors" // 温度（仅 Linux）
	GroupProcess = "host_process" // 进程明细（Beszel processes：同名聚合 + CPU Top N）
	GroupDocker  = "host_docker"  // Docker 容器（Beszel Docker 集成：CPU/内存/容器网络）
)
