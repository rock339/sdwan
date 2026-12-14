package auth

import (
	"sync"
	"time"
)

// 登录失败限流：内存实现，进程重启后清零（账号锁定与失败窗口）。
//
// 设计：
//   - 每个维度（账号、IP）一个桶，桶内保存窗口内的失败时间戳；
//   - 达到阈值即写入 lockedUntil = now + Lock，期间一律拒绝；
//   - 超过窗口的失败记录在下次访问时裁剪；条目总量超限时顺手清理空桶。

// LimitConfig 是可配置的阈值与冷却。
type LimitConfig struct {
	AccountMax int
	IPMax      int
	Window     time.Duration
	Lock       time.Duration
}

// KeyLimit 是单个维度的键与阈值。
type KeyLimit struct {
	Key string
	Max int
}

type attemptBucket struct {
	failures    []time.Time
	lockedUntil time.Time
}

// Limiter 是并发安全的失败计数器。
type Limiter struct {
	mu      sync.Mutex
	entries map[string]*attemptBucket
	now     func() time.Time
}

// NewLimiter 创建限流器；now 为空时使用 time.Now。
func NewLimiter(now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{entries: make(map[string]*attemptBucket), now: now}
}

// Blocked 返回剩余锁定时长；未锁定返回 0,false。
func (l *Limiter) Blocked(cfg LimitConfig, keys []KeyLimit) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	var remaining time.Duration
	blocked := false
	for _, k := range keys {
		b := l.entries[k.Key]
		if b == nil {
			continue
		}
		if b.lockedUntil.After(now) {
			if d := b.lockedUntil.Sub(now); d > remaining {
				remaining, blocked = d, true
			}
			continue
		}
		// 未锁定但窗口内失败数已达阈值（例如配置被调小）：同样视为锁定。
		b.failures = pruneBefore(b.failures, now.Add(-cfg.Window))
		if k.Max > 0 && len(b.failures) >= k.Max {
			b.lockedUntil = now.Add(cfg.Lock)
			b.failures = nil // 冷却期结束后重新计数
			remaining, blocked = cfg.Lock, true
		}
	}
	l.compactLocked(now, cfg.Window)
	return remaining, blocked
}

// Failure 记录一次失败；达到阈值时返回锁定后的剩余时长。
func (l *Limiter) Failure(cfg LimitConfig, keys []KeyLimit) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	var locked time.Duration
	hit := false
	for _, k := range keys {
		if k.Max <= 0 {
			continue
		}
		b := l.entries[k.Key]
		if b == nil {
			b = &attemptBucket{}
			l.entries[k.Key] = b
		}
		b.failures = pruneBefore(append(b.failures, now), now.Add(-cfg.Window))
		if len(b.failures) >= k.Max {
			b.lockedUntil = now.Add(cfg.Lock)
			b.failures = nil // 冷却期结束后重新计数
			locked, hit = cfg.Lock, true
		}
	}
	return locked, hit
}

// Success 清空对应维度的失败记录（登录成功后调用）。
func (l *Limiter) Success(keys []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		delete(l.entries, key)
	}
}

// ResetAll 清空全部状态（测试与运维使用）。
func (l *Limiter) ResetAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = make(map[string]*attemptBucket)
}

// compactLocked 在条目过多时清理无失败且锁已过期的桶。
func (l *Limiter) compactLocked(now time.Time, window time.Duration) {
	if len(l.entries) < 4096 {
		return
	}
	for k, b := range l.entries {
		if b.lockedUntil.After(now) {
			continue
		}
		b.failures = pruneBefore(b.failures, now.Add(-window))
		if len(b.failures) == 0 {
			delete(l.entries, k)
		}
	}
}

func pruneBefore(items []time.Time, cutoff time.Time) []time.Time {
	out := items[:0]
	for _, t := range items {
		if t.After(cutoff) {
			out = append(out, t)
		}
	}
	return out
}
