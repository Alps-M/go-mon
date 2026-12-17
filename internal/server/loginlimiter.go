package server

// loginlimiter.go：登录暴力破解防护（对应安全审计 H-1）。
// 进程内存实现（单实例 hub，无多副本），按 用户名+来源IP 维度计数：
//   连续 5 次失败 → 锁 15 分钟（期间正确密码也拒绝）；成功登录清零。
// 锁定窗口滑动：锁定到期自动解锁允许重试。
import (
	"sync"
	"time"
)

const (
	loginFailThreshold = 5
	loginLockDuration  = 15 * time.Minute
	// limiterIdleAfter 条目空闲回收阈值：距最近一次失败超过该时长即从内存清除。
	// 必须大于 loginLockDuration，保证锁定条目先自然解锁、再有足够观察窗口后才回收。
	limiterIdleAfter = 30 * time.Minute
)

type loginAttempt struct {
	fails    int
	lockedTo time.Time
	lastSeen time.Time // 最近一次失败时间（gc 依据；锁定期间无新失败，靠该字段兜底过期）
}

// loginLimiter 是登录失败计数器（线程安全）。
type loginLimiter struct {
	mu   sync.Mutex
	seen map[string]*loginAttempt
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{seen: map[string]*loginAttempt{}}
}

// locked 报告该键当前是否处于锁定状态。
func (l *loginLimiter) locked(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.seen[key]
	if !ok {
		return false, 0
	}
	if now.Before(a.lockedTo) {
		return true, a.lockedTo.Sub(now)
	}
	return false, 0
}

// recordFailure 记录一次失败；达到阈值进入锁定。返回剩余锁定时长（0=未锁）。
func (l *loginLimiter) recordFailure(key string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.seen[key]
	if a == nil {
		a = &loginAttempt{}
		l.seen[key] = a
	}
	// 锁定过期后的失败重新计数
	if !now.Before(a.lockedTo) && a.lockedTo.After(time.Time{}) {
		a.fails = 0
		a.lockedTo = time.Time{}
	}
	a.fails++
	a.lastSeen = now
	if a.fails >= loginFailThreshold {
		a.lockedTo = now.Add(loginLockDuration)
		return loginLockDuration
	}
	return 0
}

// recordSuccess 成功登录清零计数。
func (l *loginLimiter) recordSuccess(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.seen, key)
}

// gc 清理陈旧条目：距最近一次失败超过 limiterIdleAfter 即回收。
// 原实现只回收"曾被锁定"的键，只失败一两次的键（未达阈值）永驻内存——
// 攻击者可用大量随机用户名+IP 组合慢性撑爆内存；现按最近活动时间统一过期。
// 调用时机：登录成功路径顺带触发（无独立后台 goroutine）。
func (l *loginLimiter) gc(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, a := range l.seen {
		if now.Sub(a.lastSeen) > limiterIdleAfter {
			delete(l.seen, k)
		}
	}
}
