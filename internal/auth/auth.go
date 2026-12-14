// Package auth 提供控制台账户所需的密码哈希与会话令牌。
// 只做密码学原语，不依赖存储与 HTTP，便于单测与复用。
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// 密码策略与会话令牌参数。
const (
	// MinPasswordLength 是注册/改密的最小长度。
	MinPasswordLength = 8
	// MaxPasswordLength 防止超长输入拖慢 Argon2。
	MaxPasswordLength = 256

	tokenBytes = 32
	saltBytes  = 16
	keyBytes   = 32

	argonTime    = 2
	argonMemory  = 32 * 1024 // 32 MiB
	argonThreads = 2
)

// 认证错误。
var (
	ErrWeakPassword = errors.New("auth: password too weak")
	ErrBadHash      = errors.New("auth: invalid password hash")
)

// ValidateUsername 限制用户名为 3-32 位字母数字与 . _ -，避免与保留名冲突。
func ValidateUsername(name string) error {
	if len(name) < 3 || len(name) > 32 {
		return errors.New("用户名长度需为 3-32")
	}
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return errors.New("用户名只允许字母、数字、点、下划线与连字符")
		}
	}
	return nil
}

// ValidatePassword 检查长度与基本强度（长度 + 非纯空白）。
func ValidatePassword(password string) error {
	runes := len([]rune(password))
	if runes < MinPasswordLength || runes > MaxPasswordLength {
		return fmt.Errorf("%w: 长度需在 %d-%d 位之间", ErrWeakPassword, MinPasswordLength, MaxPasswordLength)
	}
	if strings.TrimSpace(password) == "" {
		return fmt.Errorf("%w: 不能为空白字符", ErrWeakPassword)
	}
	return nil
}

// DummyPasswordHash 是一个参数与 HashPassword 完全一致的占位哈希（口令不可知）。
// 登录时若用户名不存在，也要对它与用户输入的密码跑一次 Argon2，
// 使"用户不存在"与"密码错误"的耗时一致，避免用户名枚举侧信道。
const DummyPasswordHash = "$argon2id$v=19$m=32768,t=2,p=2$pY/AofG2llFSd19V1POrZA$231Tq9xv+gq0+Eyw/UdlKPi1sIZhHWYYhL+T6/geqGk"

// HashPassword 返回 PHC 字符串：$argon2id$v=19$m=32768,t=2,p=2$<salt>$<hash>。
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, keyBytes)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// VerifyPassword 常量时间校验密码；格式损坏一律返回 false。
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var memory uint32
	var timeCost uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		pair := strings.SplitN(kv, "=", 2)
		if len(pair) != 2 {
			return false
		}
		n, err := strconv.ParseUint(pair[1], 10, 32)
		if err != nil || n > 1<<20 {
			return false
		}
		switch pair[0] {
		case "m":
			memory = uint32(n)
		case "t":
			timeCost = uint32(n)
		case "p":
			threads = uint8(n)
		}
	}
	if memory == 0 || timeCost == 0 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// NewToken 生成会话令牌：返回给客户端的明文与入库的 SHA-256。
func NewToken() (plain string, hash []byte, err error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	plain = base64.RawURLEncoding.EncodeToString(raw)
	return plain, HashToken(plain), nil
}

// HashToken 计算令牌摘要（数据库只存摘要）。
func HashToken(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// NewID 生成会话 ID（对外可见，不含秘密）。
func NewID() (string, error) {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
