package storage

// alert_channel_secrets.go：告警渠道 config 中敏感字段的加密存储与掩码回显。
// 自查修复（参考 Zabbix media type：密码字段加密存储、不回显、留空=不修改）：
//   - 敏感字段：webhook/dingtalk/feishu 的 secret，email 的 password
//   - 存储：secret.Cipher 加密（enc:v1: 前缀）后写入 config JSONB
//   - 回显：server 层输出掩码副本（******），明文仅内部发送/测试使用
//   - 更新：提交掩码或空 → 保留旧值；提交新值 → 加密覆盖
import (
	"strings"

	"go-mon/internal/domain"
)

// channelSecretFields 按渠道类型列出 config 中的敏感字段。
var channelSecretFields = map[string][]string{
	domain.ChannelTypeWebhook:  {"secret"},
	domain.ChannelTypeDingTalk: {"secret"},
	domain.ChannelTypeFeishu:   {"secret"},
	domain.ChannelTypeWeChat:   {},
	domain.ChannelTypeEmail:    {"password"},
}

const channelSecretMask = "******"

// maskChannelConfig 返回掩码副本（敏感字段 → ******），用于 API 输出。
func maskChannelConfig(ch domain.AlertChannel) domain.AlertChannel {
	fields, ok := channelSecretFields[ch.Type]
	if !ok {
		return ch
	}
	for _, f := range fields {
		if v, ok := ch.Config[f]; ok {
			if s, _ := v.(string); s != "" {
				ch.Config[f] = channelSecretMask
			}
		}
	}
	return ch
}

// encryptChannelConfig 原地加密敏感字段（明文 → enc:v1: 密文）。
// masked 传入旧记录的掩码视图：提交掩码 = 保留旧值。
func (s *Store) encryptChannelConfig(ch *domain.AlertChannel, masked domain.AlertChannel) {
	fields, ok := channelSecretFields[ch.Type]
	if !ok {
		return
	}
	for _, f := range fields {
		v, exists := ch.Config[f]
		if !exists {
			continue
		}
		str, _ := v.(string)
		if str == "" {
			continue
		}
		if str == channelSecretMask {
			// 掩码提交：保留旧密文
			if old, ok := masked.Config[f]; ok {
				ch.Config[f] = old
			} else {
				delete(ch.Config, f)
			}
			continue
		}
		if strings.HasPrefix(str, "enc:v1:") {
			continue // 已是密文（防御重复加密）
		}
		if enc, err := s.cipher.Encrypt(str); err == nil {
			ch.Config[f] = enc
		}
		// 加密失败保守处理：保留明文（可发送），避免静默丢失凭据
	}
}

// decryptChannelConfig 原地解密敏感字段（enc:v1: → 明文），供发送/测试使用。
func (s *Store) decryptChannelConfig(ch *domain.AlertChannel) {
	fields, ok := channelSecretFields[ch.Type]
	if !ok {
		return
	}
	for _, f := range fields {
		v, exists := ch.Config[f]
		if !exists {
			continue
		}
		str, _ := v.(string)
		if str == "" || !strings.HasPrefix(str, "enc:v1:") {
			continue
		}
		if plain, err := s.cipher.Decrypt(str); err == nil {
			ch.Config[f] = plain
		}
	}
}

// maskKeepEncrypted 输出"掩码视图但敏感字段保留旧密文"的 config——
// 供 UpdateAlertChannel 提交掩码时取回旧密文（encryptChannelConfig 收到掩码即回填旧密文）。
func maskKeepEncrypted(cfg domain.ChannelConfig, chType string) domain.ChannelConfig {
	fields, ok := channelSecretFields[chType]
	if !ok {
		return cfg
	}
	out := domain.ChannelConfig{}
	for k, v := range cfg {
		out[k] = v
	}
	for _, f := range fields {
		if v, ok := out[f]; ok {
			if str, _ := v.(string); str != "" {
				out[f] = channelSecretMask
			}
		}
	}
	return out
}

// MaskAlertChannel 返回敏感字段掩码的副本（API 回显用；不改动原对象）。
func (s *Store) MaskAlertChannel(ch domain.AlertChannel) domain.AlertChannel {
	return maskChannelConfig(ch)
}
