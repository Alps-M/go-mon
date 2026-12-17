package server

// loginlimiter_test.go：登录暴力破解防护单测（审计 H-1）。
// 覆盖：阈值触发锁定与剩余时长、锁定窗口内持续拒绝、到期自动解锁、
// 解锁后重新计数、成功登录清零移除、lastSeen 空闲 30 分钟 gc 回收（含边界）。
// 全程用固定基准时刻推演，不依赖真实时钟、无阻塞等待。
import (
	"testing"
	"time"
)

func TestLoginLimiterLockout(t *testing.T) {
	l := newLoginLimiter()
	now := time.Unix(1700000000, 0)

	// 前 4 次失败不锁定。
	for i := 0; i < loginFailThreshold-1; i++ {
		if wait := l.recordFailure("u|10.0.0.1", now.Add(time.Duration(i)*time.Second)); wait != 0 {
			t.Fatalf("第 %d 次失败即返回锁定时长 %v", i+1, wait)
		}
	}
	if locked, _ := l.locked("u|10.0.0.1", now); locked {
		t.Fatal("未达阈值不应锁定")
	}

	// 第 5 次：锁定 15 分钟。
	if wait := l.recordFailure("u|10.0.0.1", now); wait != loginLockDuration {
		t.Fatalf("第 %d 次失败 wait = %v, want %v", loginFailThreshold, wait, loginLockDuration)
	}

	// 锁定窗口内持续拒绝，剩余时长正确（锁定 5 分钟后剩 10 分钟）。
	locked, remain := l.locked("u|10.0.0.1", now.Add(5*time.Minute))
	if !locked || remain != 10*time.Minute {
		t.Fatalf("locked=%v remain=%v, want true/10m", locked, remain)
	}

	// 到期自动解锁。
	if locked, _ := l.locked("u|10.0.0.1", now.Add(loginLockDuration)); locked {
		t.Fatal("锁定到期应自动解锁")
	}
}

// TestLoginLimiterResetAfterExpiry 锁定过期后的失败重新计数：
// 首次失败不再直接续锁，重新累计满 5 次才再次锁定。
func TestLoginLimiterResetAfterExpiry(t *testing.T) {
	l := newLoginLimiter()
	t0 := time.Unix(1700000000, 0)
	for i := 0; i < loginFailThreshold; i++ {
		l.recordFailure("k", t0)
	}
	after := t0.Add(loginLockDuration + time.Minute) // 已过锁定窗口
	if wait := l.recordFailure("k", after); wait != 0 {
		t.Fatalf("解锁后首次失败 wait = %v, want 0（重新计数）", wait)
	}
	if locked, _ := l.locked("k", after); locked {
		t.Fatal("重新计数 1 次不应锁定")
	}
	// 补足至阈值后重新锁定。
	for i := 0; i < loginFailThreshold-1; i++ {
		l.recordFailure("k", after)
	}
	if locked, _ := l.locked("k", after); !locked {
		t.Fatal("解锁后累计 5 次失败应重新锁定")
	}
}

func TestLoginLimiterRecordSuccessClears(t *testing.T) {
	l := newLoginLimiter()
	now := time.Unix(1700000000, 0)
	for i := 0; i < loginFailThreshold; i++ {
		l.recordFailure("k", now)
	}
	l.recordSuccess("k")
	if locked, _ := l.locked("k", now); locked {
		t.Fatal("成功登录后应立即清零解锁")
	}
	if _, ok := l.seen["k"]; ok {
		t.Fatal("成功登录后条目应从内存移除")
	}
	// 未记录过的键 recordSuccess 安全无副作用。
	l.recordSuccess("missing")
}

// TestLoginLimiterGCIdle gc 按 lastSeen 空闲 30 分钟回收：
// 曾锁定与仅失败一两次（未达阈值）的键一视同仁，边界为严格大于。
func TestLoginLimiterGCIdle(t *testing.T) {
	l := newLoginLimiter()
	now := time.Unix(1700000000, 0)
	l.recordFailure("stale", now)          // 曾锁定键
	l.recordFailure("oneoff", now)         // 仅失败 1 次未达阈值
	l.recordFailure("fresh", now.Add(10*time.Minute))

	// stale/oneoff 空闲超 30 分钟 → 回收；fresh 空闲 20 分钟 → 保留。
	l.gc(now.Add(limiterIdleAfter + time.Second))
	if _, ok := l.seen["stale"]; ok {
		t.Fatal("曾锁定的键空闲超时后应回收")
	}
	if _, ok := l.seen["oneoff"]; ok {
		t.Fatal("未达阈值的失败键空闲超时后也应回收（防慢性内存膨胀）")
	}
	if _, ok := l.seen["fresh"]; !ok {
		t.Fatal("活跃条目不应回收")
	}

	// 边界：空闲恰好 30 分钟不回收（> 严格大于），超过 1 秒即回收。
	l.gc(now.Add(10*time.Minute + limiterIdleAfter))
	if _, ok := l.seen["fresh"]; !ok {
		t.Fatal("空闲恰好 30 分钟不应回收")
	}
	l.gc(now.Add(10*time.Minute + limiterIdleAfter + time.Second))
	if _, ok := l.seen["fresh"]; ok {
		t.Fatal("空闲超过 30 分钟应回收")
	}
}
