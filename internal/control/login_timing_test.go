package control

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"sdwan/internal/auth"
	"sdwan/internal/store"
)

// TestLoginTimingUniformity 是 B4 的回归测试：
// "用户不存在"与"用户存在但密码错"必须跑等价成本的 Argon2，
// 否则可按时延枚举用户名（修复前实测相差 16 倍）。
// 容差刻意放得很宽（3 倍），只用来防回归，不做性能断言。
func TestLoginTimingUniformity(t *testing.T) {
	if testing.Short() {
		t.Skip("Argon2 计时用例在 -short 下跳过")
	}
	env := newAPIEnv(t)
	env.setupAdmin()

	// 直接用固定哈希建 5 个用户，避免用例本身被 5 次 HashPassword 拖慢。
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		now := env.clock.Now().Unix()
		if _, err := env.acct.CreateUser(ctx, store.User{
			Username:     fmt.Sprintf("timing%02d", i),
			PasswordHash: auth.DummyPasswordHash,
			Role:         store.RoleUser,
			Status:       store.StatusActive,
			CreatedAt:    now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
	}

	// 每个用户名只打一次，避免触发账号/IP 锁定导致后续请求直接 429。
	median := func(names []string) time.Duration {
		t.Helper()
		var samples []time.Duration
		for _, name := range names {
			start := time.Now()
			code, _, _ := env.do(http.MethodPost, "/api/v1/auth/login", map[string]string{
				"username": name, "password": "definitely-wrong-pass",
			}, "", nil)
			samples = append(samples, time.Since(start))
			if code != http.StatusUnauthorized && code != http.StatusTooManyRequests {
				t.Fatalf("%s 登录返回 %d, want 401/429", name, code)
			}
		}
		return medianOf(samples)
	}

	existing := median([]string{"timing00", "timing01", "timing02", "timing03", "timing04"})
	missing := median([]string{"nosuch01", "nosuch02", "nosuch03", "nosuch04", "nosuch05"})

	t.Logf("已存在用户 p50=%v；不存在用户 p50=%v；比值=%.2fx",
		existing.Round(100*time.Microsecond), missing.Round(100*time.Microsecond),
		float64(existing)/float64(missing))

	// 修复前这里是 16x。留 3 倍容差以吸收共享 CPU 抖动。
	if missing*3 < existing {
		t.Fatalf("登录耗时不均匀：存在用户 %v vs 不存在用户 %v（>3x，B4 回归）", existing, missing)
	}
}

func medianOf(d []time.Duration) time.Duration {
	if len(d) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), d...)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	return sorted[len(sorted)/2]
}
