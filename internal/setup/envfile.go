package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WriteEnvFile 原子写入 KEY=VALUE 配置文件（安装向导落盘 data/hub.env）：
// 目录 0700、临时文件 0600、rename 原子替换——半写入状态不可能被读到。
func WriteEnvFile(path string, kv map[string]string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("setup: create env dir %s: %w", dir, err)
	}
	var b strings.Builder
	b.WriteString("# go-mon hub 配置（由安装向导生成，权限 0600；环境变量优先于本文件）\n")
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.ContainsAny(k, "=\n") || strings.ContainsAny(kv[k], "\n") {
			return fmt.Errorf("setup: env key/value contains invalid character: %s", k)
		}
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(kv[k])
		b.WriteString("\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("setup: write env file %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("setup: rename env file %s: %w", path, err)
	}
	return nil
}

// EnvFileExists 判断配置文件是否已存在（安装锁定的依据：存在即视为已安装）。
func EnvFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
