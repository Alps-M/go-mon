package server

// handlers_device_secrets.go：设备 SNMP 凭据的掩码回显与掩码保留。
// 参考 Zabbix host 的宏敏感字段：明文只在采集内部流转，API 一律掩码输出；
// 编辑表单提交掩码 = 保留旧值，提交新值 = 覆盖。
import (
	"context"

	"go-mon/internal/domain"
)

const credMask = "******"

// maskDeviceCredentials 返回凭据掩码副本（community/v3 口令 → ******），其余字段原样。
func (s *Server) maskDeviceCredentials(d domain.Device) domain.Device {
	if d.Auth.Community != "" {
		d.Auth.Community = credMask
	}
	if d.AuthCommunity != "" {
		d.AuthCommunity = credMask
	}
	if d.Auth.V3.AuthPass != "" {
		d.V3AuthPass = credMask
		d.Auth.V3.AuthPass = credMask
	}
	if d.Auth.V3.PrivPass != "" {
		d.V3PrivPass = credMask
		d.Auth.V3.PrivPass = credMask
	}
	return d
}

// resolveMaskedDeviceAuth 把编辑表单提交的掩码凭据替换回旧明文（供加密存库）。
// 提交掩码 = 保留旧值；提交新值 = 使用新值；提交空 = 由原有"留空保持"逻辑处理。
func (s *Server) resolveMaskedDeviceAuth(p *devicePayload, deviceID int64) {
	old, err := s.store.GetDevice(context.Background(), deviceID)
	if err != nil {
		return
	}
	if p.Auth.Community == credMask {
		p.Auth.Community = old.Auth.Community
	}
	if p.Auth.V3.AuthPass == credMask {
		p.Auth.V3.AuthPass = old.Auth.V3.AuthPass
	}
	if p.Auth.V3.PrivPass == credMask {
		p.Auth.V3.PrivPass = old.Auth.V3.PrivPass
	}
}
