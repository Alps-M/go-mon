// alerting_marshal_test.go：动作字段编组纯逻辑单测（不依赖 DB）。
// 覆盖 operations → 旧列（channel_ids/escalate_*，NOT NULL 数组列）的合成兜底：
// 无对应操作步骤时必须写空数组而非 NULL，否则触发 23502 违反非空约束。
package storage

import (
	"encoding/json"
	"testing"

	"go-mon/internal/domain"
)

func TestMarshalActionFieldsNilLegacyArrays(t *testing.T) {
	// 场景一（本次线上 23502 报错）：只有立即操作步骤、无升级步骤——
	// 旧列 escalate_channel_ids 无来源，必须得到空数组而非 nil/NULL。
	a := domain.AlertAction{
		Name:        "高严重级别通知",
		EventSource: domain.EventSourceTrigger,
		Conditions:  []domain.ActionCondition{{Type: domain.CondTypeSeverity, Op: "ge", Value: "high"}},
		Operations:  []domain.ActionOperation{{Type: domain.OpTypeNotify, ChannelIDs: []int64{5}}},
	}
	_, conds, ops, legacy, err := marshalActionFields(a)
	if err != nil {
		t.Fatalf("marshalActionFields: %v", err)
	}
	if len(legacy.channelIDs) != 1 || legacy.channelIDs[0] != 5 {
		t.Fatalf("immediate op should map to channel_ids, got %v", legacy.channelIDs)
	}
	if legacy.escalateChannelIDs == nil || len(legacy.escalateChannelIDs) != 0 {
		t.Fatalf("escalate_channel_ids must be empty array (NOT NULL column), got %v", legacy.escalateChannelIDs)
	}
	var opsOut []domain.ActionOperation
	if err := json.Unmarshal(ops, &opsOut); err != nil || len(opsOut) != 1 {
		t.Fatalf("operations roundtrip = %s (%v)", ops, err)
	}
	var condsOut []domain.ActionCondition
	if err := json.Unmarshal(conds, &condsOut); err != nil || len(condsOut) != 1 {
		t.Fatalf("conditions roundtrip = %s (%v)", conds, err)
	}

	// 场景二：只有延迟升级步骤、无立即通知——channel_ids 必须得到空数组而非 nil。
	b := domain.AlertAction{
		EventSource: domain.EventSourceTrigger,
		Operations:  []domain.ActionOperation{{Type: domain.OpTypeNotify, Delay: "1h", ChannelIDs: []int64{7}}},
	}
	_, _, _, legacy0, err := marshalActionFields(b)
	if err != nil {
		t.Fatalf("marshalActionFields delayed-only: %v", err)
	}
	if legacy0.channelIDs == nil || len(legacy0.channelIDs) != 0 {
		t.Fatalf("channel_ids must be empty array (NOT NULL column), got %v", legacy0.channelIDs)
	}
	if legacy0.escalateAfter != "1h" || len(legacy0.escalateChannelIDs) != 1 {
		t.Fatalf("delayed op should map to escalate columns, got %+v", legacy0)
	}

	// 场景三：纯旧数据更新（operations 为空）——旧字段原样回写。
	c := domain.AlertAction{
		ChannelIDs: []int64{1, 2}, SendInterval: "30m",
		EscalateAfter: "1h", EscalateChannelIDs: []int64{3},
	}
	_, _, _, legacy2, err := marshalActionFields(c)
	if err != nil {
		t.Fatalf("marshalActionFields legacy: %v", err)
	}
	if len(legacy2.channelIDs) != 2 || legacy2.sendInterval != "30m" ||
		legacy2.escalateAfter != "1h" || len(legacy2.escalateChannelIDs) != 1 {
		t.Fatalf("legacy passthrough = %+v", legacy2)
	}
}

func TestLegacyFromOperationsMapping(t *testing.T) {
	ops := []domain.ActionOperation{
		{ChannelIDs: []int64{1}, Interval: "30m"},
		{Delay: "1h", ChannelIDs: []int64{2, 3}, Interval: "30m"},
	}
	chIDs, sendInterval, escalateAfter, escIDs := legacyFromOperations(ops)
	if len(chIDs) != 1 || chIDs[0] != 1 || sendInterval != "30m" {
		t.Fatalf("immediate op mapping = %v %q", chIDs, sendInterval)
	}
	if escalateAfter != "1h" || len(escIDs) != 2 || escIDs[0] != 2 {
		t.Fatalf("delayed op mapping = %q %v", escalateAfter, escIDs)
	}
}
