package storage

// migrate_channel_secrets.go：存量渠道密钥一次性加密迁移。
// hub 启动时执行：扫 alert_channels，敏感字段为明文（无 enc:v1: 前缀）→ 加密回写。
// 幂等：已加密的跳过。
import (
	"context"
	"encoding/json"
	"strings"

	"go-mon/internal/domain"
)

// MigrateChannelSecrets 加密存量明文渠道密钥（启动时调用一次）。
func (s *Store) MigrateChannelSecrets(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT id, name, type, config FROM alert_channels`)
	if err != nil {
		return nil // 表不存在等场景静默跳过（迁移未跑时）
	}
	defer rows.Close()
	type row struct {
		id   int64
		ch   domain.AlertChannel
		need bool
	}
	var pending []row
	for rows.Next() {
		var r row
		var cfg []byte
		if err := rows.Scan(&r.id, &r.ch.Name, &r.ch.Type, &cfg); err != nil {
			continue
		}
		if err := json.Unmarshal(cfg, &r.ch.Config); err != nil {
			continue
		}
		fields, ok := channelSecretFields[r.ch.Type]
		if !ok {
			continue
		}
		for _, f := range fields {
			if v, exists := r.ch.Config[f]; exists {
				if str, _ := v.(string); str != "" && !strings.HasPrefix(str, "enc:v1:") && str != channelSecretMask {
					r.need = true
					break
				}
			}
		}
		if r.need {
			pending = append(pending, r)
		}
	}
	for _, r := range pending {
		// 加密（无掩码保留语义，纯明文加密）
		s.encryptChannelConfig(&r.ch, domain.AlertChannel{Config: domain.ChannelConfig{}})
		cfg, err := json.Marshal(r.ch.Config)
		if err != nil {
			continue
		}
		if _, err := s.pool.Exec(ctx,
			`UPDATE alert_channels SET config=$2 WHERE id=$1`, r.id, cfg); err != nil {
			continue
		}
	}
	return nil
}
