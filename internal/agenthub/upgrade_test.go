package agenthub

import "testing"

// TestUpgradeInFlightLock 校验 per-agent 升级互斥（F-8）：手点与批量并发时，
// 同一 agent 只允许一次 RequestUpgrade 占用等待回报；释放后可再次占用。
// 不同 agent 互不影响（失败隔离的前提）。
func TestUpgradeInFlightLock(t *testing.T) {
	h := &Hub{}

	// 首次占用成功
	if !h.TryBeginUpgrade(1) {
		t.Fatal("首次占用应成功")
	}
	// 同 agent 重复占用被拒（防 pending 通道被第二个请求抢占）
	if h.TryBeginUpgrade(1) {
		t.Fatal("占用中重复占用应被拒绝")
	}
	// 其他 agent 不受影响
	if !h.TryBeginUpgrade(2) {
		t.Fatal("不同 agent 占用应成功")
	}
	// 释放后可再次占用
	h.EndUpgrade(1)
	if !h.TryBeginUpgrade(1) {
		t.Fatal("释放后应可再次占用")
	}
	h.EndUpgrade(1)
	h.EndUpgrade(2)
}
