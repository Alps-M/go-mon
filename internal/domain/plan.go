package domain

import (
	"fmt"
	"time"
)

// ParsedInterval 将 MetricGroup.Interval 解析为 time.Duration。
// Interval 以字符串存储（YAML 原生形态），解析在编译期完成一次。
func (g *MetricGroup) ParsedInterval() (time.Duration, error) {
	if g.Interval == "" {
		return time.Minute, nil
	}
	d, err := time.ParseDuration(g.Interval)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid interval %q: %w", g.Interval, err)
	}
	return d, nil
}

// ParsedMetricInterval 解析单个指标的采集间隔。
// 若 MetricDef.Interval 为空，回退到组的默认间隔 groupInterval。
func (m MetricDef) ParsedMetricInterval(groupInterval time.Duration) (time.Duration, error) {
	if m.Interval == "" {
		return groupInterval, nil
	}
	d, err := time.ParseDuration(m.Interval)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid metric interval %q: %w", m.Interval, err)
	}
	return d, nil
}

// NormalizeOID 保证 OID 以 "." 开头并去除空白，形如 ".1.3.6.1.2.1.1.5.0"。
func NormalizeOID(oid string) string {
	for len(oid) > 0 && (oid[0] == ' ' || oid[0] == '\t') {
		oid = oid[1:]
	}
	for len(oid) > 0 && (oid[len(oid)-1] == ' ' || oid[len(oid)-1] == '\t') {
		oid = oid[:len(oid)-1]
	}
	if oid == "" {
		return oid
	}
	if oid[0] != '.' {
		return "." + oid
	}
	return oid
}

// ScalarOID 返回标量对象在协议层的完整实例 OID（追加 ".0"）。
func ScalarOID(oid string) string {
	return NormalizeOID(oid) + ".0"
}

// SeriesKey 拼接时序数据的 series key：d{device}/{group}/{symbol}/{instance}。
// 标量指标的 instance 为空串。
func SeriesKey(deviceID int64, group, symbol, instance string) string {
	key := fmt.Sprintf("d%d/%s/%s", deviceID, group, symbol)
	if instance != "" {
		key += "/" + instance
	}
	return key
}
