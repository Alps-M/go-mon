package hostmon

import (
	"os"
	"strings"
)

// Hostname 返回本机主机名（失败回退 "localhost"），供 agent 标识主机设备。
func Hostname() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "localhost"
	}
	return strings.TrimSpace(h)
}
