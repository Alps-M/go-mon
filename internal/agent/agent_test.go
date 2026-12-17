package agent

// agent_test.go：Agent 调度器生命周期（Start/Reload/Stop、跳过不支持版本）与
// planFingerprint 稳定性。runner 行为用「不可达设备」观察——拨号失败会经
// reportFailure 上报 RealtimeUpdate（LastError 非空），形成可断言的外部信号。
// 依赖真实 SNMP 设备交互的路径（成功采集样本、处理链运算）不属于本文件范围。
import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

// fakeUploader 记录全部上行提交（线程安全，轮询断言用）。
type fakeUploader struct {
	mu        sync.Mutex
	samples   []proto.SampleBatch
	realtimes []proto.RealtimeUpdate
	instances []proto.InstanceSet
	neighbors []proto.NeighborsReport
}

func (f *fakeUploader) SubmitSamples(_ context.Context, b proto.SampleBatch) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.samples = append(f.samples, b)
}

func (f *fakeUploader) SubmitRealtime(_ context.Context, u proto.RealtimeUpdate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.realtimes = append(f.realtimes, u)
}

func (f *fakeUploader) SubmitInstances(_ context.Context, s proto.InstanceSet) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.instances = append(f.instances, s)
}

func (f *fakeUploader) SubmitNeighbors(_ context.Context, r proto.NeighborsReport) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.neighbors = append(f.neighbors, r)
}

func (f *fakeUploader) realtimeFor(devID int64) []proto.RealtimeUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []proto.RealtimeUpdate
	for _, u := range f.realtimes {
		if u.DeviceID == devID {
			out = append(out, u)
		}
	}
	return out
}

// waitFor 轮询条件直到满足或超时。
func waitFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

// unreachablePlan 构造一个确定性拨号失败的 v2c 计划（空 community 使
// collector.Dial 立即报错，不依赖网络行为；组间隔 1h：首轮立即执行一次
// 失败上报后不再重复，避免测试期噪声）。
func unreachablePlan(devID int64, name string) domain.CollectionPlan {
	return domain.CollectionPlan{
		DeviceID: devID,
		Name:     name,
		Host:     "127.0.0.1",
		Port:     1,
		Auth:     domain.SNMPAuth{Version: domain.SNMPVersion2c, Community: ""},
		Groups: []domain.MetricGroup{{
			Name:     "sys",
			Interval: "1h",
			Metrics:  []domain.MetricDef{{Symbol: "sysname", OID: ".1.3.6.1.2.1.1.5.0"}},
		}},
	}
}

// planStore 是 PlansProvider 的可变后端。
type planStore struct {
	mu    sync.Mutex
	plans []domain.CollectionPlan
	calls int
}

func (s *planStore) provider(_ context.Context) ([]domain.CollectionPlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	out := make([]domain.CollectionPlan, len(s.plans))
	copy(out, s.plans)
	return out, nil
}

func (s *planStore) set(plans []domain.CollectionPlan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plans = plans
}

func (s *planStore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// TestPlanFingerprint 计划指纹：内容稳定、map 键序无关、内容变更即变。
func TestPlanFingerprint(t *testing.T) {
	base := unreachablePlan(1, "d1")

	same := unreachablePlan(1, "d1")
	if planFingerprint(base) != planFingerprint(same) {
		t.Error("相同计划应得到相同指纹")
	}

	// Macros 键序不影响指纹（json.Marshal 对 map 键排序）
	a := unreachablePlan(1, "d1")
	a.Macros = map[string]string{"a": "1", "b": "2"}
	b := unreachablePlan(1, "d1")
	b.Macros = map[string]string{"b": "2", "a": "1"}
	if planFingerprint(a) != planFingerprint(b) {
		t.Error("仅 map 插入顺序不同应得到相同指纹")
	}

	renamed := unreachablePlan(1, "d1-renamed")
	if planFingerprint(base) == planFingerprint(renamed) {
		t.Error("设备名变更应改变指纹")
	}
	reID := unreachablePlan(2, "d1")
	if planFingerprint(base) == planFingerprint(reID) {
		t.Error("DeviceID 变更应改变指纹")
	}
}

// TestAgentStopBeforeStart 未启动时 Stop 是空操作（不阻塞、不 panic）。
func TestAgentStopBeforeStart(t *testing.T) {
	a := New(func(context.Context) ([]domain.CollectionPlan, error) { return nil, nil },
		&fakeUploader{}, collector.RunnerConfig{}, slog.New(slog.DiscardHandler))
	done := make(chan struct{})
	go func() {
		a.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("未启动时 Stop 不应阻塞")
	}
}

// TestAgentStartIdempotent Start 幂等：重复调用不重复加载计划（plans 闭包只被
// 首轮 launchLocked 调用一次），空计划下无 runner、Stop 正常收口。
func TestAgentStartIdempotent(t *testing.T) {
	store := &planStore{}
	up := &fakeUploader{}
	a := New(store.provider, up, collector.RunnerConfig{Timeout: 500 * time.Millisecond}, slog.New(slog.DiscardHandler))

	a.Start(context.Background())
	a.Start(context.Background()) // 第二次调用应为空操作
	if got := store.callCount(); got != 1 {
		t.Errorf("重复 Start 后 plans 闭包应只调用 1 次，实际 %d 次", got)
	}
	a.Stop()
	if len(up.realtimes) != 0 {
		t.Errorf("空计划不应有任何上报，实际 %d 条", len(up.realtimes))
	}
}

// TestAgentReloadBeforeStartNoop 未启动时 Reload 不加载计划。
func TestAgentReloadBeforeStartNoop(t *testing.T) {
	store := &planStore{plans: []domain.CollectionPlan{unreachablePlan(1, "d1")}}
	a := New(store.provider, &fakeUploader{}, collector.RunnerConfig{}, slog.New(slog.DiscardHandler))
	a.Reload()
	if got := store.callCount(); got != 0 {
		t.Errorf("未启动时 Reload 不应调用 plans 闭包，实际 %d 次", got)
	}
}

// TestAgentLifecycleReload 增量下发核心语义：
//  1. Start 启动设备 runner，拨号失败立即上报 RealtimeUpdate（LastError 非空）
//  2. 指纹未变的 Reload 保持 runner 运行（不再产生新的首轮上报）
//  3. 指纹变化仅重建该设备 runner（新 runner 首轮立即上报）
//  4. 移除设备后 Reload 不再上报，Stop 等待全部 runner 退出
func TestAgentLifecycleReload(t *testing.T) {
	store := &planStore{}
	up := &fakeUploader{}
	cfg := collector.RunnerConfig{
		Timeout:              500 * time.Millisecond,
		Retries:              0,
		UnreachableThreshold: 2,
	}
	a := New(store.provider, up, cfg, slog.New(slog.DiscardHandler))

	// 1. 首轮：设备 1 启动并立即上报失败
	plan1 := unreachablePlan(1, "d1")
	store.set([]domain.CollectionPlan{plan1})
	a.Start(context.Background())
	if !waitFor(5*time.Second, func() bool { return len(up.realtimeFor(1)) > 0 }) {
		t.Fatal("5s 内未观察到设备 1 的失败上报（runner 未启动或拨号未失败）")
	}
	rt := up.realtimeFor(1)[0]
	if rt.LastError == "" {
		t.Error("不可达设备的失败上报应携带 LastError")
	}
	if rt.Status == domain.DeviceUnreachable {
		t.Errorf("单次失败（阈值 2）不应判定 unreachable，实际 %q", rt.Status)
	}

	// 2. 指纹未变 Reload：runner 保持运行，1h 组间隔下无新的首轮上报
	mark := len(up.realtimeFor(1))
	store.set([]domain.CollectionPlan{plan1})
	a.Reload()
	time.Sleep(1500 * time.Millisecond)
	if got := len(up.realtimeFor(1)); got != mark {
		t.Errorf("指纹未变 Reload 不应重建 runner（1h 间隔内无新上报），实际新增 %d 条", got-mark)
	}

	// 3. 指纹变化：重建 runner，新 runner 首轮立即上报
	changed := unreachablePlan(1, "d1-v2") // 名称变更 → 指纹变化
	store.set([]domain.CollectionPlan{changed})
	a.Reload()
	if !waitFor(5*time.Second, func() bool { return len(up.realtimeFor(1)) > mark }) {
		t.Fatal("指纹变化后应在 5s 内观察到重建 runner 的首轮上报")
	}

	// 4. 移除设备：Reload 后不再新增上报，Stop 收口
	store.set(nil)
	a.Reload()
	time.Sleep(1200 * time.Millisecond)
	before := len(up.realtimeFor(1))
	time.Sleep(500 * time.Millisecond)
	if got := len(up.realtimeFor(1)); got != before {
		t.Errorf("设备移除后不应再有上报，实际从 %d 增至 %d", before, got)
	}

	done := make(chan struct{})
	go func() {
		a.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop 应等待全部 runner 退出（5s 未返回）")
	}
}

// TestAgentSkipsUnsupportedVersion 不支持 SNMP 版本（v1）的设备计划被跳过：
// 不启动 runner（1.5s 内无失败上报；对照：v2c 计划 ~1s 内必上报）。
func TestAgentSkipsUnsupportedVersion(t *testing.T) {
	store := &planStore{}
	up := &fakeUploader{}
	a := New(store.provider, up,
		collector.RunnerConfig{Timeout: 500 * time.Millisecond}, slog.New(slog.DiscardHandler))

	v1 := unreachablePlan(9, "d9")
	v1.Auth.Version = "1" // 仅 2c/3 受支持
	store.set([]domain.CollectionPlan{v1})
	a.Start(context.Background())
	defer a.Stop()

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(up.realtimeFor(9)) > 0 {
			t.Fatalf("v1 设备不应启动 runner，却观察到 %d 条上报", len(up.realtimeFor(9)))
		}
		time.Sleep(50 * time.Millisecond)
	}
}
