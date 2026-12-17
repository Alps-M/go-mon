package agent

// hublink_test.go：用 httptest.Server + gorilla/websocket 搭 mock hub，
// 覆盖 HubLink 连接生命周期：hello/welcome 握手（含 B-2 坏载荷断连重试）、
// 读循环消息处理、上行队列与写泵、断线补传（spool 重放 + 陈旧设备丢弃）、
// 重连退避、统计上报与各 Uploader 入口。
//
// 依任务边界跳过的分支（原因见各项）：
//   - 加密握手/协商/篡改/降级：internal/proto 加密层已有 6 用例覆盖，
//     本文件 mock hub 一律回纯 welcome（明文兼容分支）；
//   - 心跳周期触发与重连退避封顶：30s 常量不可注入，等待需分钟级；
//   - handleDiscoverRequest / collectLLDP / runLLDPPoller：依赖真实 SNMP 探测；
//   - handleUpgradeRequest：下载替换二进制有进程副作用（validateBinary 已有测试）。
import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

// ---- mock hub 基础设施 ----

// mockSession 是 mock hub 侧的一条 WebSocket 会话。
type mockSession struct {
	conn      *websocket.Conn
	toAgent   chan proto.Envelope // hub→agent 脚本通道；close 即服务端断连
	fromAgent chan proto.Envelope // agent→hub 上行（缓冲，满则丢弃防死锁）
	done      chan struct{}
	closeOnce sync.Once
	writeMu   sync.Mutex // 单写者约束：writePump 与 sendRaw 共用同一连接
}

func (s *mockSession) disconnect() {
	s.closeOnce.Do(func() {
		close(s.toAgent)
	})
}

// sendRaw 同步发送一帧原始 JSON 线帧（绕过 Envelope 结构的合法性约束，
// 用于构造 Data 字段形状错误的坏载荷——json.RawMessage 含非法 JSON 时
// WriteJSON 会直接序列化失败，无法经结构体通道送达）。返回即代表帧已上线。
func (s *mockSession) sendRaw(raw string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := s.conn.WriteMessage(websocket.TextMessage, []byte(raw)); err != nil {
		s.disconnect() // 写失败说明连接已关（对端断开或写泵退出）
	}
}

// writePump 会话写泵：脚本通道关闭即断开连接。
func (s *mockSession) writePump() {
	defer func() {
		s.conn.Close()
		close(s.done)
	}()
	for {
		env, ok := <-s.toAgent
		if !ok {
			return
		}
		s.writeMu.Lock()
		err := s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err == nil {
			err = s.conn.WriteJSON(env)
		}
		s.writeMu.Unlock()
		if err != nil {
			return
		}
	}
}

// readPump 会话读泵：上行进缓冲通道（不阻塞读循环）。
func (s *mockSession) readPump() {
	for {
		var env proto.Envelope
		if err := s.conn.ReadJSON(&env); err != nil {
			s.disconnect() // 连接异常也终止写泵
			return
		}
		select {
		case s.fromAgent <- env:
		default:
		}
	}
}

// mockHub 是可多连接的 mock hub（每次新连接经 notify 推送）。
type mockHub struct {
	srv      *httptest.Server
	mu       sync.Mutex
	sessions []*mockSession
	notify   chan *mockSession
}

func newMockHub(t *testing.T) *mockHub {
	t.Helper()
	h := &mockHub{notify: make(chan *mockSession, 64)}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/ws", func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		s := &mockSession{
			conn:      conn,
			toAgent:   make(chan proto.Envelope, 32),
			fromAgent: make(chan proto.Envelope, 256),
			done:      make(chan struct{}),
		}
		h.mu.Lock()
		h.sessions = append(h.sessions, s)
		h.mu.Unlock()
		select {
		case h.notify <- s:
		default:
		}
		go s.writePump()
		go s.readPump()
	})
	h.srv = httptest.NewServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *mockHub) url() string {
	return "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/api/agent/ws"
}

// next 等待下一条新连接（仅测试主 goroutine 调用，可 t.Fatal）。
func (h *mockHub) next(t *testing.T, timeout time.Duration) *mockSession {
	t.Helper()
	select {
	case s := <-h.notify:
		return s
	case <-time.After(timeout):
		t.Fatalf("等待 mock hub 新连接超时（%v）", timeout)
		return nil
	}
}

// disconnectAll 断开全部会话（清理用）。
func (h *mockHub) disconnectAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.sessions {
		s.disconnect()
	}
}

// ---- 测试辅助 ----

func silentLogger() *slog.Logger {
	if os.Getenv("GOMON_TEST_DEBUG") != "" {
		return slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// recvFrom 从会话上行读一条消息。
func recvFrom(t *testing.T, s *mockSession, timeout time.Duration) proto.Envelope {
	t.Helper()
	select {
	case env := <-s.fromAgent:
		return env
	case <-time.After(timeout):
		t.Fatalf("等待上行消息超时（%v）", timeout)
		return proto.Envelope{}
	}
}

// recvType 跳过其他类型读一条目标类型上行消息（绕开失败上报等噪声）。
func recvType(t *testing.T, s *mockSession, typ string, timeout time.Duration) proto.Envelope {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case env := <-s.fromAgent:
			if env.Type == typ {
				return env
			}
		case <-deadline:
			t.Fatalf("等待 %q 上行超时", typ)
			return proto.Envelope{}
		}
	}
}

// expectNoType 断言窗口期内不出现指定类型的上行消息。
func expectNoType(t *testing.T, s *mockSession, typ string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		select {
		case env := <-s.fromAgent:
			if env.Type == typ {
				t.Fatalf("不应出现 %q 上行，实际收到 %+v", typ, env)
			}
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// serverHandshake 服务端侧握手：读 hello（校验凭据）并回 welcome。
func serverHandshake(t *testing.T, s *mockSession, w proto.Welcome) {
	t.Helper()
	env := recvFrom(t, s, 3*time.Second)
	if env.Type != proto.MsgHello {
		t.Fatalf("首条消息应为 hello，实际 %q", env.Type)
	}
	var hello proto.Hello
	if err := jsonUnmarshal(env.Data, &hello); err != nil {
		t.Fatalf("hello 载荷解析失败: %v", err)
	}
	if hello.Token != "tok-123" {
		t.Errorf("hello token 不符: %q", hello.Token)
	}
	s.toAgent <- proto.Envelope{Type: proto.MsgWelcome, Data: mustJSON(w)}
}

// newTestHubLink 构造静默日志、短超时、LLDP 关闭的 HubLink。
func newTestHubLink(wsURL string) *HubLink {
	cfg := collector.RunnerConfig{Timeout: 500 * time.Millisecond}
	return NewHubLink(wsURL, "tok-123", "test-v1", cfg, silentLogger())
}

// hubEnv 是一个已启动 Run 循环的完整测试环境（自动清理）。
type hubEnv struct {
	hub    *mockHub
	link   *HubLink
	cancel context.CancelFunc
	done   chan struct{}
}

// startAgent 建立 mock hub 并后台启动连接循环。
func startAgent(t *testing.T) *hubEnv {
	t.Helper()
	hub := newMockHub(t)
	link := newTestHubLink(hub.url())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		link.Run(ctx)
	}()
	env := &hubEnv{hub: hub, link: link, cancel: cancel, done: done}
	t.Cleanup(env.shutdown)
	return env
}

// shutdown 取消 ctx 并断开全部会话，等待 Run 退出。
func (e *hubEnv) shutdown() {
	e.cancel()
	e.hub.disconnectAll()
	select {
	case <-e.done:
	case <-time.After(3 * time.Second):
	}
}

// waitAgentID 等待认证完成。
func waitAgentID(t *testing.T, l *HubLink, timeout time.Duration) {
	t.Helper()
	if !waitFor(timeout, func() bool { return l.RemoteAgentID() != 0 }) {
		t.Fatal("等待认证超时（RemoteAgentID 仍为 0）")
	}
}

// dialWS 手工拨一条 agent 侧连接（直测 writePump/writeJSON/readEnvelope 用）。
func dialWS(t *testing.T, hub *mockHub) (*websocket.Conn, *mockSession) {
	t.Helper()
	ws, _, err := (&websocket.Dialer{HandshakeTimeout: 3 * time.Second}).Dial(hub.url(), nil)
	if err != nil {
		t.Fatalf("agent 侧拨号失败: %v", err)
	}
	s := hub.next(t, 3*time.Second)
	t.Cleanup(func() { ws.Close() })
	return ws, s
}

// recvSend 从上行发送队列读一条（超时 Fatal）。
func recvSend(t *testing.T, ch chan proto.Envelope, timeout time.Duration) proto.Envelope {
	t.Helper()
	select {
	case env := <-ch:
		return env
	case <-time.After(timeout):
		t.Fatalf("等待发送队列消息超时（%v）", timeout)
		return proto.Envelope{}
	}
}

// newMemSpool 打开内存缓冲库。
func newMemSpool(t *testing.T) *Spool {
	t.Helper()
	s, err := OpenSpool(":memory:", DefaultSpoolOptions())
	if err != nil {
		t.Fatalf("OpenSpool 失败: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// ---- 地址推导与构造 ----

func TestHTTPBaseFromWS(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"ws 转 http 并去 ws 路径", "ws://hub:8090/api/agent/ws", "http://hub:8090"},
		{"wss 转 https", "wss://hub.example.com/api/agent/ws", "https://hub.example.com"},
		{"保留前缀路径", "ws://hub:8090/deep/path/api/agent/ws", "http://hub:8090/deep/path"},
		{"非 ws 路径保留", "ws://hub:8090/other", "http://hub:8090/other"},
		{"无路径", "ws://hub:8090", "http://hub:8090"},
		{"解析失败原样返回", "://bad input", "://bad input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := httpBaseFromWS(tc.in); got != tc.want {
				t.Errorf("httpBaseFromWS(%q) = %q，期望 %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNewHubLinkDefaults(t *testing.T) {
	l := NewHubLink("ws://hub:8090/api/agent/ws", "tok", "v1", collector.RunnerConfig{}, nil) // nil logger 回退默认
	if l.logger == nil || l.inner == nil {
		t.Fatal("logger/inner 不应为 nil")
	}
	if l.httpBase != "http://hub:8090" {
		t.Errorf("httpBase 推导不符: %q", l.httpBase)
	}
	if cap(l.send) != sendQueueSize {
		t.Errorf("上行队列容量应为 %d，实际 %d", sendQueueSize, cap(l.send))
	}
	if cap(l.hostCtlCh) != 4 {
		t.Errorf("hostCtlCh 容量应为 4，实际 %d", cap(l.hostCtlCh))
	}
	if l.RemoteAgentID() != 0 {
		t.Errorf("初始 RemoteAgentID 应为 0，实际 %d", l.RemoteAgentID())
	}
	if l.connected.Load() {
		t.Error("初始不应标记已连接")
	}
}

func TestUseInsecureTLS(t *testing.T) {
	l := newTestHubLink("wss://hub/api/agent/ws")
	if l.dialer.TLSClientConfig != nil {
		t.Fatal("默认不应配置 TLS 跳过校验")
	}
	l.UseInsecureTLS()
	if l.dialer.TLSClientConfig == nil || !l.dialer.TLSClientConfig.InsecureSkipVerify {
		t.Error("UseInsecureTLS 后应跳过证书校验")
	}
}

// ---- 握手与会话 ----

// TestHandshakeHelloAndWelcome 握手成功：hello 携带凭据与能力声明，
// welcome 回填 RemoteAgentID。
func TestHandshakeHelloAndWelcome(t *testing.T) {
	env := startAgent(t)
	s1 := env.hub.next(t, 3*time.Second)

	hello := recvFrom(t, s1, 3*time.Second)
	if hello.Type != proto.MsgHello {
		t.Fatalf("首条应为 hello，实际 %q", hello.Type)
	}
	var h proto.Hello
	if err := jsonUnmarshal(hello.Data, &h); err != nil {
		t.Fatalf("hello 解析失败: %v", err)
	}
	if h.Version != "test-v1" {
		t.Errorf("hello version 不符: %q", h.Version)
	}
	foundUpgrade := false
	for _, c := range h.Capabilities {
		if c == "upgrade" {
			foundUpgrade = true
		}
	}
	if !foundUpgrade {
		t.Errorf("hello 应声明 upgrade 能力: %v", h.Capabilities)
	}

	s1.toAgent <- proto.Envelope{Type: proto.MsgWelcome,
		Data: mustJSON(proto.Welcome{AgentID: 42, Name: "a1"})}
	waitAgentID(t, env.link, 3*time.Second)
	if got := env.link.RemoteAgentID(); got != 42 {
		t.Errorf("RemoteAgentID = %d，期望 42", got)
	}
	if !env.link.connected.Load() {
		t.Error("认证后应标记已连接")
	}
}

// TestHelloCarriesHostMonitor 开启主机自监控后 hello 携带 hostname/sysinfo；
// Welcome.HostDeviceID>0 合成等效 host_ctl 兜底指令。
func TestHelloCarriesHostMonitor(t *testing.T) {
	env := startAgent(t)
	env.link.EnableHostMonitor("edge-01", &domain.HostSysInfo{Platform: "debian", KernelArch: "x86_64"})

	s1 := env.hub.next(t, 3*time.Second)
	hello := recvFrom(t, s1, 3*time.Second)
	var h proto.Hello
	if err := jsonUnmarshal(hello.Data, &h); err != nil {
		t.Fatalf("hello 解析失败: %v", err)
	}
	if h.Hostname != "edge-01" {
		t.Errorf("hello hostname 不符: %q", h.Hostname)
	}
	if h.OS == "" {
		t.Error("hello 应携带 runtime.GOOS")
	}
	if h.SysInfo == nil || h.SysInfo.Platform != "debian" {
		t.Errorf("hello sysinfo 不符: %+v", h.SysInfo)
	}

	s1.toAgent <- proto.Envelope{Type: proto.MsgWelcome,
		Data: mustJSON(proto.Welcome{AgentID: 42, HostDeviceID: 88})}
	waitAgentID(t, env.link, 3*time.Second)

	// HostDeviceID 兜底指令进入控制通道
	select {
	case ctl := <-env.link.HostCtlStream():
		if !ctl.Enabled || ctl.DeviceID != 88 {
			t.Errorf("合成 host_ctl 不符: %+v", ctl)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 Welcome 合成的 host_ctl 兜底指令")
	}
}

// TestWelcomeBadPayloadReconnects B-2 回归：welcome 载荷解析失败必须断连重试，
// 不得以 AgentID=0 进入"假认证"状态。
func TestWelcomeBadPayloadReconnects(t *testing.T) {
	env := startAgent(t)
	l := env.link

	// 第一轮：坏 welcome
	s1 := env.hub.next(t, 5*time.Second)
	_ = recvFrom(t, s1, 3*time.Second) // hello
	// 原始帧：信封合法但 Data 是字符串 → Welcome 结构体解析失败 → 命中 B-2 分支
	s1.sendRaw(`{"type":"welcome","data":"garbage"}`)
	s1.disconnect()

	// 1s 退避后应重连
	s2 := env.hub.next(t, 5*time.Second)
	if l.RemoteAgentID() != 0 {
		t.Fatalf("坏 welcome 不应产生假认证（RemoteAgentID=%d）", l.RemoteAgentID())
	}
	// 第二轮仍重试握手
	_ = recvFrom(t, s2, 3*time.Second)
	s2.sendRaw(`{"type":"welcome","data":"garbage"}`)
	s2.disconnect()

	_ = env.hub.next(t, 5*time.Second) // 第三次连接 = 持续重试
	if l.RemoteAgentID() != 0 {
		t.Errorf("持续坏 welcome 期间 RemoteAgentID 应保持 0，实际 %d", l.RemoteAgentID())
	}
}

// TestWelcomeWrongTypeReconnects welcome 前收到非预期类型同样断连重试。
func TestWelcomeWrongTypeReconnects(t *testing.T) {
	env := startAgent(t)
	s1 := env.hub.next(t, 5*time.Second)
	_ = recvFrom(t, s1, 3*time.Second)
	s1.toAgent <- proto.Envelope{Type: proto.MsgPing, Data: mustJSON(proto.Heartbeat{At: time.Now()})}
	s1.disconnect()

	s2 := env.hub.next(t, 5*time.Second)
	_ = recvFrom(t, s2, 3*time.Second) // 第二轮 hello = 重新握手
	if env.link.RemoteAgentID() != 0 {
		t.Error("非预期首消息不应进入认证状态")
	}
}

// TestRunReconnectAfterDrop 稳定连接被服务端断开后按退避重连并重新握手。
func TestRunReconnectAfterDrop(t *testing.T) {
	env := startAgent(t)
	l := env.link

	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 7})
	waitAgentID(t, l, 3*time.Second)

	t1 := time.Now()
	s1.disconnect()

	// 退避（基础 1s）后重连
	s2 := env.hub.next(t, 5*time.Second)
	t2 := time.Now()
	if gap := t2.Sub(t1); gap < 800*time.Millisecond {
		t.Errorf("重连应经历退避等待（≥800ms），实际 %v", gap)
	}
	if gap := t2.Sub(t1); gap > 5*time.Second {
		t.Errorf("重连不应超过退避预期（5s），实际 %v", gap)
	}
	_ = recvFrom(t, s2, 3*time.Second) // 第二轮 hello = 重新握手
	s2.toAgent <- proto.Envelope{Type: proto.MsgWelcome, Data: mustJSON(proto.Welcome{AgentID: 7})}
	waitFor(3*time.Second, func() bool { return l.connected.Load() })
	if !l.connected.Load() {
		t.Error("重连认证后应恢复已连接状态")
	}
}

// ---- 读循环消息处理 ----

// TestPingReply hub ping 触发 heartbeat 回复。
func TestPingReply(t *testing.T) {
	env := startAgent(t)
	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 42})
	waitAgentID(t, env.link, 3*time.Second)

	s1.toAgent <- proto.Envelope{Type: proto.MsgPing, Data: mustJSON(proto.Heartbeat{At: time.Now()})}
	env2 := recvType(t, s1, proto.MsgHeartbeat, 3*time.Second)
	var hb proto.Heartbeat
	if err := jsonUnmarshal(env2.Data, &hb); err != nil {
		t.Fatalf("heartbeat 解析失败: %v", err)
	}
	if hb.At.IsZero() {
		t.Error("heartbeat 应携带时间戳")
	}
}

// TestPlanAppliesAndAcks 计划下发：存储计划、回 plan_ack、
// validDevs 生效（未下发前全部放行）。
func TestPlanAppliesAndAcks(t *testing.T) {
	env := startAgent(t)
	l := env.link
	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 42})
	waitAgentID(t, l, 3*time.Second)

	// 未下发 validDevs：任何设备都放行
	if !l.deviceValid(999) {
		t.Error("未下发有效设备集合时应全部放行")
	}

	s1.toAgent <- proto.Envelope{Type: proto.MsgPlan, Data: mustJSON(proto.PlanPayload{
		Version:        "v2",
		Plans:          []domain.CollectionPlan{unreachablePlan(11, "d11")},
		ValidDeviceIDs: []int64{11},
	})}

	ack := recvType(t, s1, proto.MsgPlanAck, 5*time.Second)
	var pa proto.PlanAck
	if err := jsonUnmarshal(ack.Data, &pa); err != nil {
		t.Fatalf("plan_ack 解析失败: %v", err)
	}
	if pa.Version != "v2" {
		t.Errorf("plan_ack version = %q，期望 v2", pa.Version)
	}

	l.mu.RLock()
	gotPlans, cur := len(l.plans), l.cur
	l.mu.RUnlock()
	if gotPlans != 1 || cur != "v2" {
		t.Errorf("计划应存储（plans=%d cur=%q）", gotPlans, cur)
	}
	if !l.deviceValid(11) {
		t.Error("有效集合内设备应放行")
	}
	if l.deviceValid(12) {
		t.Error("有效集合外设备不应放行")
	}
}

// TestBadPayloadsKeepLoopAlive 坏载荷（plan/host_ctl/upgrade_req）只记录不中断读循环。
func TestBadPayloadsKeepLoopAlive(t *testing.T) {
	env := startAgent(t)
	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 42})
	waitAgentID(t, env.link, 3*time.Second)

	// 原始帧构造坏载荷（Data 形状错误，信封本身合法）
	s1.sendRaw(`{"type":"plan","data":"garbage"}`)
	s1.sendRaw(`{"type":"host_ctl","data":[1]}`)
	s1.sendRaw(`{"type":"upgrade_req","data":123}`)
	s1.toAgent <- proto.Envelope{Type: proto.MsgPing, Data: mustJSON(proto.Heartbeat{At: time.Now()})}

	// 循环仍存活：ping 之后的 heartbeat 应答可达
	_ = recvType(t, s1, proto.MsgHeartbeat, 3*time.Second)
}

// TestHostCtlConsumed MsgHostCtl 经控制通道投递（本地开关开启时）。
func TestHostCtlConsumed(t *testing.T) {
	env := startAgent(t)
	env.link.EnableHostMonitor("edge-01", nil)
	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 42})
	waitAgentID(t, env.link, 3*time.Second)

	s1.toAgent <- proto.Envelope{Type: proto.MsgHostCtl,
		Data: mustJSON(proto.HostCtl{Enabled: true, DeviceID: 5, IntervalSec: 30})}
	select {
	case ctl := <-env.link.HostCtlStream():
		if !ctl.Enabled || ctl.DeviceID != 5 || ctl.IntervalSec != 30 {
			t.Errorf("host_ctl 投递不符: %+v", ctl)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到 host_ctl")
	}

	s1.toAgent <- proto.Envelope{Type: proto.MsgHostCtl,
		Data: mustJSON(proto.HostCtl{Enabled: false})}
	select {
	case ctl := <-env.link.HostCtlStream():
		if ctl.Enabled {
			t.Errorf("关闭指令应 Enabled=false: %+v", ctl)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("未收到关闭指令")
	}
}

// TestHostCtlIgnoredWhenLocalOff 本地开关关闭时 host_ctl 一律忽略。
func TestHostCtlIgnoredWhenLocalOff(t *testing.T) {
	env := startAgent(t)
	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 42})
	waitAgentID(t, env.link, 3*time.Second)

	s1.toAgent <- proto.Envelope{Type: proto.MsgHostCtl,
		Data: mustJSON(proto.HostCtl{Enabled: true, DeviceID: 5})}
	time.Sleep(300 * time.Millisecond)
	select {
	case ctl := <-env.link.HostCtlStream():
		t.Errorf("本地关闭时不应投递 host_ctl: %+v", ctl)
	default:
	}
}

// ---- 断线补传（spool 重放）----

// TestSpoolReplayOnReconnect 断链期间落盘的消息按序补传并清空缓冲。
func TestSpoolReplayOnReconnect(t *testing.T) {
	env := startAgent(t)
	spool := newMemSpool(t)
	env.link.AttachSpool(spool)

	// 未连接时提交三类上行 → 全部落盘
	env.link.SubmitSamples(context.Background(), proto.SampleBatch{DeviceID: 1,
		Samples: []domain.Sample{{SeriesKey: "a", Value: 1}}})
	env.link.SubmitRealtime(context.Background(), proto.RealtimeUpdate{DeviceID: 2, Status: domain.DeviceAvailable})
	env.link.SubmitInstances(context.Background(), proto.InstanceSet{DeviceID: 1, Group: "g"})
	if got := spool.PendingCount(); got != 3 {
		t.Fatalf("断链期消息应全部落盘，实际 %d", got)
	}

	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 1})
	waitAgentID(t, env.link, 3*time.Second)

	// 补传保序：samples → realtime → instances
	wantOrder := []string{proto.MsgSamples, proto.MsgRealtime, proto.MsgInstances}
	for i, want := range wantOrder {
		got := recvFrom(t, s1, 3*time.Second)
		if got.Type != want {
			t.Errorf("补传第 %d 条应为 %s，实际 %s（FIFO 保序）", i, want, got.Type)
		}
	}

	if !waitFor(3*time.Second, func() bool { return spool.PendingCount() == 0 }) {
		t.Errorf("补传完成后缓冲应清空，实际剩 %d 条", spool.PendingCount())
	}
}

// TestSpoolReplayDropsStaleDevices 补传丢弃已删除设备的消息：
// plan 下发 validDevs 后断连，落盘含已删设备（9）与有效设备（7）的消息，
// 重连后只补传有效设备，陈旧记录也被删除（不反复重放）。
func TestSpoolReplayDropsStaleDevices(t *testing.T) {
	env := startAgent(t)
	l := env.link
	spool := newMemSpool(t)
	l.AttachSpool(spool)

	// 阶段一：下发 validDevs=[7] 后断连
	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 1})
	waitAgentID(t, l, 3*time.Second)
	s1.toAgent <- proto.Envelope{Type: proto.MsgPlan, Data: mustJSON(proto.PlanPayload{
		Version: "v1", ValidDeviceIDs: []int64{7},
	})}
	_ = recvType(t, s1, proto.MsgPlanAck, 5*time.Second)
	s1.disconnect()
	if !waitFor(2*time.Second, func() bool { return !l.connected.Load() }) {
		t.Fatal("断开后应退出已连接状态")
	}

	// 阶段二：落盘有效 + 陈旧两条
	l.SubmitSamples(context.Background(), proto.SampleBatch{DeviceID: 7})
	l.SubmitSamples(context.Background(), proto.SampleBatch{DeviceID: 9}) // 已删除设备
	if got := spool.PendingCount(); got != 2 {
		t.Fatalf("应落盘 2 条，实际 %d", got)
	}

	// 阶段三：重连补传（validDevs 跨连接保留）
	s2 := env.hub.next(t, 5*time.Second)
	serverHandshake(t, s2, proto.Welcome{AgentID: 1})

	env2 := recvType(t, s2, proto.MsgSamples, 3*time.Second)
	var b proto.SampleBatch
	if err := jsonUnmarshal(env2.Data, &b); err != nil {
		t.Fatalf("补传载荷解析失败: %v", err)
	}
	if b.DeviceID != 7 {
		t.Errorf("应只补传有效设备 7，实际 device_id=%d", b.DeviceID)
	}
	expectNoType(t, s2, proto.MsgSamples, 700*time.Millisecond) // 陈旧设备消息不补传
	if !waitFor(3*time.Second, func() bool { return spool.PendingCount() == 0 }) {
		t.Errorf("有效与陈旧记录都应删除，实际剩 %d 条", spool.PendingCount())
	}
}

// ---- 上行队列与写泵 ----

// TestEnqueueNilPayloadDrops mustJSON 失败的 nil 载荷被丢弃：
// 不入发送队列、不落盘（避免毒丸反复重放，B-2 哨兵语义）。
func TestEnqueueNilPayloadDrops(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")
	spool := newMemSpool(t)
	l.AttachSpool(spool)

	l.enqueue(proto.Envelope{Type: proto.MsgSamples, Data: nil})
	if got := spool.PendingCount(); got != 0 {
		t.Errorf("nil 载荷不应落盘，实际 %d", got)
	}
	if len(l.send) != 0 {
		t.Errorf("nil 载荷不应入队，实际 %d", len(l.send))
	}

	l.connected.Store(true)
	l.enqueue(proto.Envelope{Type: proto.MsgSamples, Data: nil})
	if len(l.send) != 0 {
		t.Errorf("已连接时 nil 载荷同样不应入队，实际 %d", len(l.send))
	}
}

// TestEnqueueQueueFullSpools 连接正常但发送队列满时溢出消息落盘补传。
func TestEnqueueQueueFullSpools(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")
	spool := newMemSpool(t)
	l.AttachSpool(spool)
	l.connected.Store(true)

	for i := 0; i < cap(l.send); i++ { // 填满发送队列
		l.send <- proto.Envelope{Type: proto.MsgStats, Data: mustJSON(proto.StatsReport{})}
	}
	l.enqueue(proto.Envelope{Type: proto.MsgSamples, Data: mustJSON(proto.SampleBatch{DeviceID: 1})})

	if got := spool.PendingCount(); got != 1 {
		t.Errorf("队列满时应落盘 1 条，实际 %d", got)
	}
	if len(l.send) != cap(l.send) {
		t.Errorf("队列应保持满载 %d，实际 %d", cap(l.send), len(l.send))
	}
}

// TestEnqueueDisconnectedSpools 未连接时普通消息直接落盘。
func TestEnqueueDisconnectedSpools(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")
	spool := newMemSpool(t)
	l.AttachSpool(spool)

	l.enqueue(proto.Envelope{Type: proto.MsgSamples, Data: mustJSON(proto.SampleBatch{DeviceID: 3})})
	if got := spool.PendingCount(); got != 1 {
		t.Errorf("未连接应落盘，实际 %d", got)
	}
	if len(l.send) != 0 {
		t.Errorf("未连接不应占发送队列，实际 %d", len(l.send))
	}
}

// TestWriteJSONRefusesNilPayload writeJSON 拒发 nil 载荷；合法载荷正常写出。
func TestWriteJSONRefusesNilPayload(t *testing.T) {
	hub := newMockHub(t)
	l := newTestHubLink(hub.url())
	ws, s1 := dialWS(t, hub)

	if err := l.writeJSON(ws, proto.Envelope{Type: "x-refused", Data: nil}); err == nil {
		t.Error("nil 载荷应拒发（返回错误）")
	}
	expectNoType(t, s1, "x-refused", 500*time.Millisecond)

	if err := l.writeJSON(ws, proto.Envelope{Type: proto.MsgStats,
		Data: mustJSON(proto.StatsReport{})}); err != nil {
		t.Errorf("合法载荷应正常写出: %v", err)
	}
	_ = recvType(t, s1, proto.MsgStats, 2*time.Second)
}

// TestWritePumpForwardsOrder 写泵按队列顺序转发，ctx 取消后退出并复位状态。
func TestWritePumpForwardsOrder(t *testing.T) {
	hub := newMockHub(t)
	l := newTestHubLink(hub.url())
	ws, s1 := dialWS(t, hub)
	spool := newMemSpool(t)
	l.AttachSpool(spool)
	l.connected.Store(true)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		l.writePump(ws, ctx)
	}()

	wantTypes := []string{proto.MsgSamples, proto.MsgRealtime, proto.MsgInstances}
	for _, typ := range wantTypes {
		l.enqueue(proto.Envelope{Type: typ, Data: mustJSON(proto.SampleBatch{})})
	}
	for i, want := range wantTypes {
		env := recvType(t, s1, want, 3*time.Second)
		if env.Type != want {
			t.Errorf("第 %d 条应为 %s", i, want)
		}
	}
	cancel()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后写泵应退出")
	}
	if l.connected.Load() {
		t.Error("写泵退出后应复位已连接状态")
	}
	if got := spool.PendingCount(); got != 0 {
		t.Errorf("队列已清空时应无落盘，实际 %d", got)
	}
}

// TestWritePumpSpoolsOnWriteFailure 写失败退出时残留队列落盘（补传兜底）。
// 在途写失败的那条按生产语义丢弃，队列中剩余的落盘。
func TestWritePumpSpoolsOnWriteFailure(t *testing.T) {
	hub := newMockHub(t)
	l := newTestHubLink(hub.url())
	ws, _ := dialWS(t, hub)
	spool := newMemSpool(t)
	l.AttachSpool(spool)
	ws.Close() // 先关连接：后续写必然失败

	l.send <- proto.Envelope{Type: proto.MsgSamples, Data: mustJSON(proto.SampleBatch{DeviceID: 1})}
	l.send <- proto.Envelope{Type: proto.MsgSamples, Data: mustJSON(proto.SampleBatch{DeviceID: 2})}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		l.writePump(ws, ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("写失败后写泵应退出")
	}
	if !waitFor(2*time.Second, func() bool { return spool.PendingCount() == 1 }) {
		t.Errorf("残留队列应落盘 1 条，实际 %d", spool.PendingCount())
	}
}

// TestReadEnvelopeExpectMismatch readEnvelope 期待类型不匹配报错（握手断连依据）。
func TestReadEnvelopeExpectMismatch(t *testing.T) {
	hub := newMockHub(t)
	l := newTestHubLink(hub.url())
	ws, s1 := dialWS(t, hub)

	s1.toAgent <- proto.Envelope{Type: proto.MsgPing, Data: mustJSON(proto.Heartbeat{})}
	if _, err := l.readEnvelope(ws, proto.MsgWelcome); err == nil {
		t.Error("期待 welcome 却收到 ping 应报错")
	} else if !strings.Contains(err.Error(), "unexpected message") {
		t.Errorf("错误应说明类型不匹配: %v", err)
	}
}

// TestReadEnvelopeHappyPath readEnvelope 匹配类型返回信封；连接关闭报错。
func TestReadEnvelopeHappyPath(t *testing.T) {
	hub := newMockHub(t)
	l := newTestHubLink(hub.url())
	ws, s1 := dialWS(t, hub)

	s1.toAgent <- proto.Envelope{Type: proto.MsgPlan, Data: mustJSON(proto.PlanPayload{Version: "v9"})}
	env, err := l.readEnvelope(ws, proto.MsgPlan)
	if err != nil {
		t.Fatalf("匹配类型应成功: %v", err)
	}
	if env.Type != proto.MsgPlan {
		t.Errorf("返回类型不符: %q", env.Type)
	}

	ws.Close()
	time.Sleep(100 * time.Millisecond)
	if _, err := l.readEnvelope(ws, ""); err == nil {
		t.Error("连接关闭后读取应报错")
	}
}

// ---- 统计与 Uploader 入口 ----

// TestSendStatsContent sendStats 组装 StatsReport：设备/序列计数、队列水位、
// 错误计数、每秒取值速率、运行时长与缓冲最早时间。
func TestSendStatsContent(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")
	spool := newMemSpool(t)
	l.AttachSpool(spool)
	if err := spool.Add(newEnv(proto.MsgSamples, 1)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}
	if err := spool.Add(newEnv(proto.MsgSamples, 2)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}

	p1 := unreachablePlan(1, "d1")
	p2 := unreachablePlan(2, "d2")
	p2.Groups = append(p2.Groups, domain.MetricGroup{Name: "extra", Interval: "1h",
		Metrics: []domain.MetricDef{{Symbol: "y", OID: ".1.2.4"}}})
	l.mu.Lock()
	l.plans = []domain.CollectionPlan{p1, p2}
	l.mu.Unlock()
	l.startedAt = time.Now().Add(-65 * time.Second)
	l.itemsCollected.Store(10)
	l.valuesThisCycle.Store(7)
	l.collectErrors.Store(2)
	l.connected.Store(true)

	l.sendStats()

	env := recvSend(t, l.send, 2*time.Second)
	if env.Type != proto.MsgStats {
		t.Fatalf("应为 stats 消息，实际 %q", env.Type)
	}
	var st proto.StatsReport
	if err := jsonUnmarshal(env.Data, &st); err != nil {
		t.Fatalf("stats 载荷解析失败: %v", err)
	}
	if st.DevicesMonitored != 2 {
		t.Errorf("DevicesMonitored = %d，期望 2", st.DevicesMonitored)
	}
	// 序列数 = 组内指标数之和（1 组 1 指标 + 2 组 1+1 指标）
	if st.SeriesCount != 3 {
		t.Errorf("SeriesCount = %d，期望 3", st.SeriesCount)
	}
	if st.ItemsCollected != 10 {
		t.Errorf("ItemsCollected = %d，期望 10", st.ItemsCollected)
	}
	if st.CollectErrors != 2 {
		t.Errorf("CollectErrors = %d，期望 2", st.CollectErrors)
	}
	if st.QueueSize != 2 {
		t.Errorf("QueueSize = %d，期望 2", st.QueueSize)
	}
	if st.ValuesPerSec < (7.0/30.0)-0.01 || st.ValuesPerSec > (7.0/30.0)+0.01 {
		t.Errorf("ValuesPerSec = %v，期望约 %.4f", st.ValuesPerSec, 7.0/30.0)
	}
	if st.UptimeSec < 65 {
		t.Errorf("UptimeSec = %d，应 ≥ 65", st.UptimeSec)
	}
	if st.SpoolEarliestAt == 0 {
		t.Error("SpoolEarliestAt 应反映缓冲最早记录时间")
	}
}

// TestSubmitCountersAndPayloads 各 Uploader 入口：正确封装信封类型并累计计数器。
func TestSubmitCountersAndPayloads(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")
	l.connected.Store(true)

	// 样本批次
	l.SubmitSamples(context.Background(), proto.SampleBatch{DeviceID: 3,
		Samples: []domain.Sample{{SeriesKey: "a", Value: 1}, {SeriesKey: "b", Value: 2}}})
	env := recvSend(t, l.send, 2*time.Second)
	if env.Type != proto.MsgSamples {
		t.Fatalf("应为 samples，实际 %q", env.Type)
	}
	var b proto.SampleBatch
	if err := jsonUnmarshal(env.Data, &b); err != nil || b.DeviceID != 3 || len(b.Samples) != 2 {
		t.Errorf("样本载荷不符: %+v err=%v", b, err)
	}
	if got := l.itemsCollected.Load(); got != 2 {
		t.Errorf("itemsCollected = %d，期望 2", got)
	}
	if l.lastCollectAt.Load() == 0 {
		t.Error("lastCollectAt 应更新")
	}

	// 实时状态（含错误）
	l.SubmitRealtime(context.Background(), proto.RealtimeUpdate{DeviceID: 3, LastError: "boom"})
	env = recvSend(t, l.send, 2*time.Second)
	if env.Type != proto.MsgRealtime {
		t.Fatalf("应为 realtime，实际 %q", env.Type)
	}
	if got := l.collectErrors.Load(); got != 1 {
		t.Errorf("collectErrors = %d，期望 1", got)
	}

	// 实例集
	l.SubmitInstances(context.Background(), proto.InstanceSet{DeviceID: 5})
	env = recvSend(t, l.send, 2*time.Second)
	if env.Type != proto.MsgInstances {
		t.Fatalf("应为 instances，实际 %q", env.Type)
	}

	// 邻居报告
	l.SubmitNeighbors(context.Background(), proto.NeighborsReport{DeviceID: 6})
	env = recvSend(t, l.send, 2*time.Second)
	if env.Type != proto.MsgNeighbors {
		t.Fatalf("应为 neighbors，实际 %q", env.Type)
	}
}

// TestHandleTestRequest 设备测试：不在计划内直接拒绝；在计划内但认证非法时报拨号错误。
func TestHandleTestRequest(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")

	// 不在计划内：纯逻辑拒绝
	resp := l.handleTestRequest(proto.TestRequest{DeviceID: 5})
	if resp.OK || resp.Error != "device not in local plan" || resp.DeviceID != 5 {
		t.Errorf("计划外设备应拒绝: %+v", resp)
	}

	// 计划内但 community 为空 → 拨号失败带错误说明
	p := unreachablePlan(5, "d5")
	p.Auth.Community = "" // 空社区名 → Dial 直接报错
	l.mu.Lock()
	l.plans = []domain.CollectionPlan{p}
	l.mu.Unlock()
	resp = l.handleTestRequest(proto.TestRequest{DeviceID: 5})
	if resp.OK {
		t.Errorf("空 community 应失败: %+v", resp)
	}
	if resp.Error == "" || resp.Error == "device not in local plan" {
		t.Errorf("应携带具体拨号错误: %q", resp.Error)
	}
}

// TestWalkReqAsync F-14 Walk 浏览器：walk_req 异步执行并经 writeHub 回 walk_resp——
// 计划外设备立即拒绝；计划内拨号失败回具体错误（走异步 goroutine 路径）；
// 期间读循环保持存活（后续 heartbeat 可达）。
func TestWalkReqAsync(t *testing.T) {
	env := startAgent(t)
	s1 := env.hub.next(t, 3*time.Second)
	serverHandshake(t, s1, proto.Welcome{AgentID: 42})
	waitAgentID(t, env.link, 3*time.Second)

	// 计划外设备：立即回错误（ReqID 关联回执）
	s1.toAgent <- proto.Envelope{Type: proto.MsgWalkReq, Data: mustJSON(proto.WalkRequest{ReqID: "w1", DeviceID: 5, Root: "1.3.6.1", Limit: 10})}
	env1 := recvType(t, s1, proto.MsgWalkResp, 5*time.Second)
	var wr proto.WalkResponse
	if err := jsonUnmarshal(env1.Data, &wr); err != nil {
		t.Fatalf("walk_resp 解析失败: %v", err)
	}
	if wr.ReqID != "w1" || wr.Error != "device not in local plan" {
		t.Errorf("计划外设备应拒绝: %+v", wr)
	}

	// 计划内不可达设备：异步 goroutine 中拨号失败仍回 walk_resp
	s1.toAgent <- proto.Envelope{Type: proto.MsgPlan, Data: mustJSON(proto.PlanPayload{
		Version: "v1",
		Plans:   []domain.CollectionPlan{unreachablePlan(7, "d7")},
	})}
	_ = recvType(t, s1, proto.MsgPlanAck, 5*time.Second)
	s1.toAgent <- proto.Envelope{Type: proto.MsgWalkReq, Data: mustJSON(proto.WalkRequest{ReqID: "w2", DeviceID: 7, Root: "1.3.6.1", Limit: 10})}
	env2 := recvType(t, s1, proto.MsgWalkResp, 5*time.Second)
	if err := jsonUnmarshal(env2.Data, &wr); err != nil {
		t.Fatalf("walk_resp 解析失败: %v", err)
	}
	if wr.ReqID != "w2" || wr.Error == "" {
		t.Errorf("不可达设备应失败且带 ReqID: %+v", wr)
	}

	// 读循环仍存活
	s1.toAgent <- proto.Envelope{Type: proto.MsgPing, Data: mustJSON(proto.Heartbeat{At: time.Now()})}
	_ = recvType(t, s1, proto.MsgHeartbeat, 3*time.Second)
}

// TestRegisterSelf HTTP 注册：成功换发 token；失败/坏载荷报错。
func TestRegisterSelf(t *testing.T) {
	cases := []struct {
		name      string
		handler   http.HandlerFunc
		wantErr   string
		wantToken string
	}{
		{
			name: "成功注册换发 token",
			handler: func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req["registration_token"] != "reg-123" {
					t.Errorf("注册请求应携带 token: %+v", req)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"agent_id":9,"agent_token":"agent-tok-2"}`))
			},
			wantToken: "agent-tok-2",
		},
		{
			name: "非 2xx 报 register failed",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"denied"}`))
			},
			wantErr: "register failed",
		},
		{
			name: "坏 JSON 载荷报 decode 错误",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`not-json`))
			},
			wantErr: "decode",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			l := NewHubLink(srv.URL+"/api/agent/ws", "old-tok", "v1",
				collector.RunnerConfig{}, silentLogger())

			err := l.RegisterSelf(context.Background(), "edge-01", "reg-123", "cn")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("错误应包含 %q，实际 %v", tc.wantErr, err)
				}
			} else {
				if err != nil {
					t.Fatalf("成功注册不应报错: %v", err)
				}
				l.mu.RLock()
				tok := l.token
				l.mu.RUnlock()
				if tok != tc.wantToken {
					t.Errorf("token 应换发为 %q，实际 %q", tc.wantToken, tok)
				}
			}
		})
	}
}

// ---- 纯函数：设备有效性 / 控制通道 / 设备号提取 ----

func TestDeviceValid(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")

	if !l.deviceValid(1) || !l.deviceValid(2) {
		t.Error("未下发有效集合时应全部放行")
	}

	l.mu.Lock()
	l.validDevs = map[int64]bool{7: true}
	l.mu.Unlock()
	if !l.deviceValid(7) {
		t.Error("集合内设备应放行")
	}
	if l.deviceValid(8) {
		t.Error("集合外设备不应放行")
	}

	l.mu.Lock()
	l.validDevs = nil
	l.mu.Unlock()
	if !l.deviceValid(8) {
		t.Error("集合清空后应恢复放行")
	}
}

func TestPushHostCtl(t *testing.T) {
	l := newTestHubLink("ws://127.0.0.1:1/x")

	// 本地开关关闭：不投递
	l.pushHostCtl(proto.HostCtl{Enabled: true, DeviceID: 1})
	select {
	case ctl := <-l.hostCtlCh:
		t.Errorf("本地关闭时不应投递: %+v", ctl)
	default:
	}

	// 开启：投递
	l.EnableHostMonitor("h", nil)
	l.pushHostCtl(proto.HostCtl{Enabled: true, DeviceID: 1})
	select {
	case ctl := <-l.hostCtlCh:
		if ctl.DeviceID != 1 {
			t.Errorf("投递内容不符: %+v", ctl)
		}
	default:
		t.Fatal("本地开启时应投递")
	}

	// 溢出：丢最旧留最新
	for i := int64(1); i <= 5; i++ {
		l.pushHostCtl(proto.HostCtl{Enabled: true, DeviceID: i})
	}
	var got []int64
	for {
		select {
		case ctl := <-l.hostCtlCh:
			got = append(got, ctl.DeviceID)
			continue
		default:
		}
		break
	}
	if len(got) != 4 || got[0] != 2 || got[3] != 5 {
		t.Errorf("溢出应丢最旧留最新 4 条 [2 3 4 5]，实际 %v", got)
	}
}

func TestEnvDeviceID(t *testing.T) {
	cases := []struct {
		name string
		env  proto.Envelope
		want int64
	}{
		{"样本批次", proto.Envelope{Type: proto.MsgSamples,
			Data: mustJSON(proto.SampleBatch{DeviceID: 3})}, 3},
		{"实时状态", proto.Envelope{Type: proto.MsgRealtime,
			Data: mustJSON(proto.RealtimeUpdate{DeviceID: 4})}, 4},
		{"实例集", proto.Envelope{Type: proto.MsgInstances,
			Data: mustJSON(proto.InstanceSet{DeviceID: 5})}, 5},
		{"邻居报告不归类", proto.Envelope{Type: proto.MsgNeighbors,
			Data: mustJSON(proto.NeighborsReport{DeviceID: 6})}, 0},
		{"未知类型", proto.Envelope{Type: "unknown", Data: mustJSON(map[string]int{"device_id": 7})}, 0},
		{"坏载荷", proto.Envelope{Type: proto.MsgSamples, Data: json.RawMessage("{bad")}, 0},
		{"空载荷", proto.Envelope{Type: proto.MsgSamples}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := envDeviceID(tc.env); got != tc.want {
				t.Errorf("envDeviceID = %d，期望 %d", got, tc.want)
			}
		})
	}
}


