package auth

import (
	"strings"
	"testing"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=32768,t=2,p=2$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	if !VerifyPassword(hash, "correct-horse-battery") {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword(hash, "wrong-password") {
		t.Fatal("wrong password accepted")
	}
	if VerifyPassword("not-a-hash", "x") {
		t.Fatal("invalid hash accepted")
	}

	// 同一密码两次哈希的盐不同。
	second, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	if second == hash {
		t.Fatal("salt 未随机化")
	}
}

func TestPasswordPolicy(t *testing.T) {
	cases := []struct {
		password string
		ok       bool
	}{
		{"short", false},
		{"        ", false},
		{"12345678", true},
		{"中文密码需要足够长度", true},
		{strings.Repeat("a", MaxPasswordLength+1), false},
	}
	for _, c := range cases {
		err := ValidatePassword(c.password)
		if (err == nil) != c.ok {
			t.Fatalf("ValidatePassword(%q) err=%v, want ok=%v", c.password, err, c.ok)
		}
	}
}

func TestUsernamePolicy(t *testing.T) {
	for _, name := range []string{"admin", "a.b-c_1", "user_01"} {
		if err := ValidateUsername(name); err != nil {
			t.Fatalf("ValidateUsername(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"ab", "has space", "bad/slash", "用户", strings.Repeat("a", 33)} {
		if err := ValidateUsername(name); err == nil {
			t.Fatalf("ValidateUsername(%q) 应失败", name)
		}
	}
}

func TestTokensAreUniqueAndHashed(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		plain, hash, err := NewToken()
		if err != nil {
			t.Fatal(err)
		}
		if len(plain) < 32 || len(hash) != 32 {
			t.Fatalf("token 长度异常: plain=%d hash=%d", len(plain), len(hash))
		}
		if seen[plain] {
			t.Fatal("token 重复")
		}
		seen[plain] = true
		if string(HashToken(plain)) != string(hash) {
			t.Fatal("HashToken 与 NewToken 不一致")
		}
	}
	id, err := NewID()
	if err != nil || len(id) < 8 {
		t.Fatalf("NewID = %q, %v", id, err)
	}
}

func TestEmailValidation(t *testing.T) {
	for _, email := range []string{"", "admin@example.com", "a.b+c@sub.example.org"} {
		if err := ValidateEmail(email); err != nil {
			t.Fatalf("ValidateEmail(%q) = %v", email, err)
		}
	}
	for _, email := range []string{"not-an-email", "a@b", "a b@example.com", "a@example.com "} {
		if err := ValidateEmail(email); err == nil {
			t.Fatalf("ValidateEmail(%q) 应失败", email)
		}
	}
}
