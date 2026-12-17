// Package dist 内嵌随 hub 分发的 agent 二进制。
// 构建流程（Makefile）先编译 agent 并复制到本目录的 agent 文件，
// 仓库中保留 agent.placeholder 占位，保证源码可直接编译。
package dist

import (
	_ "embed"
)

//go:embed agent
var AgentBinary []byte

// MinRealBinarySize 判断内嵌的是真实二进制还是占位文件（占位为一段说明文本）。
const MinRealBinarySize = 1 << 20 // 1MB

// AgentBinaryAvailable 报告是否内嵌了可分发的 agent 二进制。
func AgentBinaryAvailable() bool {
	return len(AgentBinary) >= MinRealBinarySize
}
