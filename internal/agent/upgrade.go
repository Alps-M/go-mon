package agent

// upgrade.go 实现 agent 自升级（整改 F-7）：hub 下发 MsgUpgradeReq 后，
// agent 用自身 token 从 hub 下载当前分发二进制（/download/agent，审计 L-2
// 鉴权），原子替换自身可执行文件（同目录临时文件 + rename），回报
// upgrade_ack 后退出——由 systemd/supervisor 等进程管理器拉起新版本
// （部署要求 Restart=always，见 README「部署 Agent」）。
import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"go-mon/internal/proto"
)

// maxBinarySize 下载二进制的防呆上限（256MB）：异常响应不落盘。
const maxBinarySize = 256 << 20

// handleUpgradeRequest 异步执行自升级：下载与替换可能耗时，不阻塞读循环。
// 无论成败都回报 upgrade_ack（成功 = 即将退出重启；失败 = 旧版继续运行）。
// 升级中互斥（F-8）：批量场景下 hub 可能因重试/手点叠加发出多条指令，
// CAS 占用保证同一进程内只有一条升级链路执行，其余立即回报 busy。
func (l *HubLink) handleUpgradeRequest(req proto.UpgradeRequest) {
	go func() {
		if !l.upgrading.CompareAndSwap(false, true) {
			l.logger.Warn("agent: upgrade already in progress, reject duplicate", "target_version", req.Version)
			l.writeHub(proto.Envelope{Type: proto.MsgUpgradeAck,
				Data: mustJSON(proto.UpgradeAck{Version: req.Version, OK: false, Error: "upgrade already in progress"})})
			return
		}
		defer l.upgrading.Store(false) // 成功路径以 os.Exit 结束，defer 仅复位失败路径
		l.logger.Info("agent: upgrade requested", "target_version", req.Version, "current", l.version)
		data, err := l.downloadAgentBinary()
		if err == nil {
			err = replaceBinaryAt(selfPath(), data)
		}
		if err != nil {
			l.logger.Warn("agent: upgrade failed, keep running old version", "err", err)
			l.writeHub(proto.Envelope{Type: proto.MsgUpgradeAck,
				Data: mustJSON(proto.UpgradeAck{Version: req.Version, OK: false, Error: err.Error()})})
			return
		}
		l.writeHub(proto.Envelope{Type: proto.MsgUpgradeAck,
			Data: mustJSON(proto.UpgradeAck{Version: req.Version, OK: true})})
		l.logger.Info("agent: binary replaced, exiting for restart by supervisor", "version", req.Version)
		time.Sleep(500 * time.Millisecond) // 给 ack 写出留缓冲，防退出竞态
		os.Exit(0)
	}()
}

// selfPath 解析当前进程可执行文件的真实路径（EvalSymlinks 穿透 systemd
// ExecStart 可能存在的符号链接，确保 rename 落在真实二进制上）。
func selfPath() string {
	self, err := os.Executable()
	if err != nil {
		return os.Args[0] // 兜底：argv[0]（相对路径场景由 replace 失败回报）
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		return resolved
	}
	return self
}

// downloadAgentBinary 用自身 token 从 hub 下载当前分发的 agent 二进制
// （/download/agent 接受 X-Agent-Token：agent 专属 token 经 sha256 哈希查库放行）。
func (l *HubLink) downloadAgentBinary() ([]byte, error) {
	l.mu.RLock()
	token, base := l.token, l.httpBase
	l.mu.RUnlock()
	req, err := http.NewRequest(http.MethodGet, base+"/download/agent", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Agent-Token", token)
	// 独立客户端带超时：下载大文件给足带宽余量，但不无限等待。
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBinarySize))
	if err != nil {
		return nil, fmt.Errorf("read download body: %w", err)
	}
	if err := validateBinary(data); err != nil {
		return nil, err
	}
	return data, nil
}

// validateBinary 校验下载内容确为 ELF 可执行文件（F-8 健壮性）：防反代/网关
// 返回 200 + HTML 错误页被当二进制落盘替换（404 已在上方拦截，此处兜底内容层）。
// 分发二进制固定 CGO_ENABLED=0 linux 构建，ELF magic 判定成立。
func validateBinary(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("downloaded binary is empty")
	}
	if len(data) < 4 || string(data[:4]) != "\x7fELF" {
		return fmt.Errorf("downloaded content is not a valid ELF binary (%d bytes)", len(data))
	}
	return nil
}

// replaceBinaryAt 原子替换指定路径的二进制：写同目录临时文件（保证同一
// 文件系统，rename 才是原子操作）→ chmod 0755（WriteFile 的 mode 受 umask
// 削减，显式补齐可执行位）→ rename。任一步失败都不破坏旧二进制。
func replaceBinaryAt(self string, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("refuse to replace with empty binary")
	}
	tmp := self + ".upgrade-tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmp, self); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("atomic rename: %w", err)
	}
	return nil
}
