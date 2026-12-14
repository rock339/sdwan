package store

import (
	"context"
	"errors"
)

// 账户体系相关的持久化模型。
//
// 这些模型只描述数据形状，不包含密码学逻辑；密码哈希与令牌生成在 internal/auth。
// 角色固定为 admin/user，状态固定为 active/disabled，避免自由字符串带来的语义漂移。

// RoleAdmin 是可管理用户/设置/审计的角色。
const (
	RoleAdmin = "admin"
	RoleUser  = "user"

	StatusActive   = "active"
	StatusDisabled = "disabled"
)

// User 是控制台账户。
type User struct {
	ID           uint64
	Username     string
	Email        string
	PasswordHash string
	Role         string
	Status       string
	CreatedAt    int64
	UpdatedAt    int64
	LastLoginAt  int64
}

// PasswordReset 是一次密码重置令牌；明文只在邮件中出现，库中只存 SHA-256。
type PasswordReset struct {
	ID          string
	UserID      uint64
	TokenHash   []byte
	CreatedAt   int64
	ExpiresAt   int64
	UsedAt      int64
	RequestedIP string
}

// Session 是一次登录产生的会话；TokenHash 是令牌的 SHA-256，明文不落库。
type Session struct {
	ID         string
	UserID     uint64
	TokenHash  []byte
	CreatedAt  int64
	ExpiresAt  int64
	LastSeenAt int64
	UserAgent  string
	IP         string
}

// AuditEntry 是一条操作审计记录。
type AuditEntry struct {
	ID       uint64
	At       int64
	UserID   uint64
	Username string
	Action   string
	Target   string
	Detail   string
	IP       string
	Result   string
}

// IdempotencyRecord 缓存一次幂等请求的响应。
type IdempotencyRecord struct {
	UserID    uint64
	Key       string
	Method    string
	Path      string
	Status    int
	Body      []byte
	CreatedAt int64
}

// Page 是 1 基分页参数。
type Page struct {
	Page     int
	PageSize int
}

// Offset 返回 SQL OFFSET。
func (p Page) Offset() int {
	if p.Page < 1 {
		return 0
	}
	return (p.Page - 1) * p.PageSize
}

// UserFilter 是用户列表过滤条件。
type UserFilter struct {
	Query  string
	Status string
	Role   string
}

// AuditFilter 是审计列表过滤条件。
type AuditFilter struct {
	Action string
	UserID uint64
}

// 账户存储错误。
var (
	ErrConflict  = errors.New("store: conflict")
	ErrLastAdmin = errors.New("store: last admin")
)

// Accounts 是账户体系的存储能力。
// 独立于 Store，避免只做数据面的后端被迫实现账户表（与 Revoker 同样的设计）。
type Accounts interface {
	CreateUser(ctx context.Context, u User) (User, error)
	UserByUsername(ctx context.Context, username string) (User, error)
	UserByEmail(ctx context.Context, email string) (User, error)
	UserByID(ctx context.Context, id uint64) (User, error)
	ListUsers(ctx context.Context, f UserFilter, p Page) ([]User, int, error)
	UpdateUser(ctx context.Context, u User) error
	DeleteUser(ctx context.Context, id uint64) error
	CountUsers(ctx context.Context) (int, error)
	CountAdmins(ctx context.Context) (int, error)

	CreateSession(ctx context.Context, s Session) error
	SessionByTokenHash(ctx context.Context, hash []byte) (Session, error)
	ListSessions(ctx context.Context, userID uint64) ([]Session, error)
	DeleteSession(ctx context.Context, id string, userID uint64) (bool, error)
	DeleteUserSessions(ctx context.Context, userID uint64) error
	DeleteOtherSessions(ctx context.Context, userID uint64, keepID string) error
	TouchSession(ctx context.Context, id string, at int64) error
	PurgeExpiredSessions(ctx context.Context, now int64) error

	AppendAudit(ctx context.Context, e AuditEntry) error
	ListAudit(ctx context.Context, f AuditFilter, p Page) ([]AuditEntry, int, error)

	Setting(ctx context.Context, key string) (string, error)
	Settings(ctx context.Context) (map[string]string, error)
	SetSetting(ctx context.Context, key, value string) error

	Idempotency(ctx context.Context, userID uint64, key string) (IdempotencyRecord, error)
	SaveIdempotency(ctx context.Context, r IdempotencyRecord) error
	PurgeIdempotency(ctx context.Context, before int64) error

	CreatePasswordReset(ctx context.Context, r PasswordReset) error
	// ConsumePasswordReset 原子地把未使用且未过期的令牌标记为已用。
	ConsumePasswordReset(ctx context.Context, tokenHash []byte, now int64) (PasswordReset, bool, error)
	PurgePasswordResets(ctx context.Context, before int64) error
	DeleteUserPasswordResets(ctx context.Context, userID uint64) error
}
