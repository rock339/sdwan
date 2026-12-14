package mail

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

const testToken = "Zm9vYmFyLXRva2VuLXZhbHVlLTEyMzQ1Ng"

func captureLog(t *testing.T, s LogSender) string {
	t.Helper()
	var buf bytes.Buffer
	s.Logger = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := s.Send(context.Background(), Message{
		To:      "user@example.com",
		Subject: "SD-WAN 密码重置",
		Text:    "账户 alice 的密码重置令牌：" + testToken + "\n有效期 30 分钟。",
		Secret:  testToken,
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	return buf.String()
}

// TestLogSenderMasksSecret 是 B5 的回归测试：默认不得把重置令牌原文写进日志。
func TestLogSenderMasksSecret(t *testing.T) {
	out := captureLog(t, LogSender{})
	if strings.Contains(out, testToken) {
		t.Fatalf("日志里出现完整重置令牌：\n%s", out)
	}
	masked := MaskSecret(testToken)
	if !strings.Contains(out, masked) {
		t.Fatalf("日志里没有掩码 %q：\n%s", masked, out)
	}
	if !strings.Contains(out, testToken[:4]) {
		t.Fatalf("掩码应保留前 4 位便于比对：\n%s", out)
	}
}

// TestLogSenderDebugKeepsSecret 验证显式调试开关仍可拿到原文。
func TestLogSenderDebugKeepsSecret(t *testing.T) {
	out := captureLog(t, LogSender{Debug: true})
	if !strings.Contains(out, testToken) {
		t.Fatalf("Debug=true 时应输出完整令牌：\n%s", out)
	}
}

func TestMaskSecret(t *testing.T) {
	cases := []struct{ in, wantPrefix string }{
		{"", ""},
		{"abc", "abc"},
		{"abcdefgh", "abcd"},
	}
	for _, c := range cases {
		got := MaskSecret(c.in)
		if c.in == "" {
			if got != "" {
				t.Fatalf("空串掩码 = %q", got)
			}
			continue
		}
		if !strings.HasPrefix(got, c.wantPrefix) {
			t.Fatalf("MaskSecret(%q) = %q, want prefix %q", c.in, got, c.wantPrefix)
		}
		if !strings.Contains(got, "…") {
			t.Fatalf("MaskSecret(%q) = %q, 缺少掩码标记", c.in, got)
		}
	}
	// 同一个令牌的掩码必须稳定（便于日志比对），且不同令牌不碰撞。
	if MaskSecret(testToken) == MaskSecret(testToken+"x") {
		t.Fatal("不同令牌的掩码不应相同")
	}
}
