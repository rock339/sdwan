package auth

import (
	"testing"
	"time"
)

func TestLimiterLocksAndExpires(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewLimiter(func() time.Time { return now })
	cfg := LimitConfig{AccountMax: 3, IPMax: 10, Window: 15 * time.Minute, Lock: 10 * time.Minute}
	keys := []KeyLimit{{Key: "acct:alice", Max: cfg.AccountMax}, {Key: "ip:1.2.3.4", Max: cfg.IPMax}}

	for i := 0; i < 2; i++ {
		if d, ok := l.Failure(cfg, keys); ok {
			t.Fatalf("第 %d 次失败不应锁定: %v", i+1, d)
		}
	}
	now = now.Add(time.Second)
	d, ok := l.Failure(cfg, keys)
	if !ok || d != cfg.Lock {
		t.Fatalf("第 3 次失败应锁定 %v，得到 %v,%v", cfg.Lock, d, ok)
	}
	if remain, blocked := l.Blocked(cfg, keys); !blocked || remain <= 0 {
		t.Fatalf("锁定期间应拒绝: %v,%v", remain, blocked)
	}

	// 冷却结束后恢复。
	now = now.Add(cfg.Lock + time.Second)
	if _, blocked := l.Blocked(cfg, keys); blocked {
		t.Fatal("冷却结束后不应继续锁定")
	}

	// 成功登录清空账号维度。
	l.Success([]string{"acct:alice"})
	now = now.Add(time.Second)
	if _, ok := l.Failure(cfg, keys); ok {
		t.Fatal("清空后单次失败不应立即锁定")
	}
}

func TestLimiterWindowPruning(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewLimiter(func() time.Time { return now })
	cfg := LimitConfig{AccountMax: 2, IPMax: 2, Window: time.Minute, Lock: time.Minute}
	keys := []KeyLimit{{Key: "acct:bob", Max: 2}}

	if _, ok := l.Failure(cfg, keys); ok {
		t.Fatal("首次失败不应锁定")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := l.Failure(cfg, keys); ok {
		t.Fatal("窗口外的失败应被裁剪，不应锁定")
	}
}

func TestLimiterIPDimension(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := NewLimiter(func() time.Time { return now })
	cfg := LimitConfig{AccountMax: 100, IPMax: 2, Window: time.Minute, Lock: time.Minute}
	keys := []KeyLimit{{Key: "acct:u1", Max: 100}, {Key: "ip:9.9.9.9", Max: 2}}

	l.Failure(cfg, keys)
	l.Failure(cfg, keys)
	if _, blocked := l.Blocked(cfg, []KeyLimit{{Key: "ip:9.9.9.9", Max: 2}}); !blocked {
		t.Fatal("IP 达到阈值后应锁定")
	}
	// 另一个账号同一 IP 也被 IP 维度拦截。
	if _, blocked := l.Blocked(cfg, []KeyLimit{{Key: "ip:9.9.9.9", Max: 2}}); !blocked {
		t.Fatal("同 IP 其它账号应被 IP 锁拦截")
	}
}
