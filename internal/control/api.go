package control

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"sdwan/internal/auth"
	"sdwan/internal/mail"
	"sdwan/internal/store"
)

// 控制台 API v1：账户体系 + 管理能力。
//
// 约定：
//   - 统一错误体 {"error":{"code","message"}}，HTTP 状态码与码表见 docs/api.md；
//   - 列表统一 {"items":[...],"page":1,"pageSize":20,"total":N}；
//   - 变更类请求支持 Idempotency-Key（同一用户 24h 内重放返回原响应）；
//   - 鉴权只认 Bearer：会话令牌或 -admin-token 服务令牌。

const (
	settingSiteName                = "site_name"
	settingAllowRegistration       = "allow_registration"
	settingSessionTTLHours         = "session_ttl_hours"
	settingLoginMaxFailures        = "login_max_failures"
	settingLoginIPMaxFailures      = "login_ip_max_failures"
	settingLoginWindowMinutes      = "login_window_minutes"
	settingLoginLockMinutes        = "login_lock_minutes"
	settingPasswordResetTTLMinutes = "password_reset_ttl_minutes"

	defaultSiteName                = "SD-WAN 控制台"
	defaultSessionTTLHours         = 24
	maxSessionTTLHours             = 720
	defaultLoginMaxFailures        = 5
	defaultLoginIPMaxFailures      = 20
	defaultLoginWindowMinutes      = 15
	defaultLoginLockMinutes        = 15
	defaultPasswordResetTTLMinutes = 30
	maxPasswordResetTTLMinutes     = 1440
	// resetRequestIPLimit 是同一 IP 申请重置的次数上限（窗口内），防止邮件轰炸。
	resetRequestIPLimit      = 10
	defaultPageSize          = 20
	maxPageSize              = 100
	idempotencyTTL           = 24 * time.Hour
	sessionTouchIntervalSecs = 60
)

// apiError 是统一错误码。
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorEnvelope struct {
	Error     apiError `json:"error"`
	RequestID string   `json:"requestId,omitempty"`
}

// api 持有 API v1 的依赖。
type api struct {
	acct    store.Accounts
	base    store.Store
	policy  *PolicyStore
	token   string // 兼容 -admin-token 服务令牌
	mailer  mail.Sender
	limiter *auth.Limiter

	now func() time.Time
	mu  sync.Mutex // 串行化首次初始化，避免并发创建两个管理员
}

func newAPI(acct store.Accounts, base store.Store, policy *PolicyStore, token string, mailer mail.Sender, now func() time.Time) *api {
	if now == nil {
		now = time.Now
	}
	return &api{
		acct: acct, base: base, policy: policy, token: token, mailer: mailer,
		limiter: auth.NewLimiter(now), now: now,
	}
}

// routes 注册 /api/v1 下的全部端点（Go 1.22 方法路由）。
func (a *api) routes() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/v1/setup/status", a.handleSetupStatus)
	mux.HandleFunc("POST /api/v1/setup", a.handleSetup)

	mux.HandleFunc("POST /api/v1/auth/login", a.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/register", a.handleRegister)
	mux.HandleFunc("POST /api/v1/auth/password/forgot", a.handleForgotPassword)
	mux.HandleFunc("POST /api/v1/auth/password/reset", a.handleResetPassword)
	mux.HandleFunc("POST /api/v1/auth/logout", a.require(false, a.handleLogout))
	mux.HandleFunc("GET /api/v1/auth/me", a.require(false, a.handleMe))
	mux.HandleFunc("POST /api/v1/auth/password", a.require(false, a.handleChangePassword))
	mux.HandleFunc("GET /api/v1/auth/sessions", a.require(false, a.handleListSessions))
	mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", a.require(false, a.handleRevokeSession))

	mux.HandleFunc("GET /api/v1/users", a.require(true, a.handleListUsers))
	mux.HandleFunc("POST /api/v1/users", a.require(true, a.handleCreateUser))
	mux.HandleFunc("GET /api/v1/users/{id}", a.require(true, a.handleGetUser))
	mux.HandleFunc("PATCH /api/v1/users/{id}", a.require(true, a.handlePatchUser))
	mux.HandleFunc("DELETE /api/v1/users/{id}", a.require(true, a.handleDeleteUser))
	mux.HandleFunc("POST /api/v1/users/{id}/revoke-sessions", a.require(true, a.handleRevokeUserSessions))

	mux.HandleFunc("GET /api/v1/settings", a.require(false, a.handleGetSettings))
	mux.HandleFunc("PUT /api/v1/settings", a.require(true, a.handlePutSettings))

	mux.HandleFunc("GET /api/v1/audit", a.require(true, a.handleListAudit))
	mux.HandleFunc("GET /api/v1/overview", a.require(false, a.handleOverview))

	// 未命中的 API 路径统一返回 JSON 404（方法不匹配仍由 ServeMux 返回 405）。
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		a.writeError(w, r, http.StatusNotFound, "not_found", "接口不存在")
	})
	return mux
}

// authInfo 是一次已认证请求的上下文。
type authInfo struct {
	User      store.User
	SessionID string
	Legacy    bool // 通过 -admin-token 认证（无会话、无用户 ID）
}

// require 包装鉴权；adminOnly 为 true 时要求 admin 角色。
func (a *api) require(adminOnly bool, next func(http.ResponseWriter, *http.Request, authInfo)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		info, err := a.authenticate(r)
		if err != nil {
			a.writeError(w, r, http.StatusUnauthorized, "unauthorized", "未登录或会话已失效")
			return
		}
		if adminOnly && info.User.Role != store.RoleAdmin {
			a.writeError(w, r, http.StatusForbidden, "forbidden", "需要管理员权限")
			return
		}
		next(w, r, info)
	}
}

// authenticate 解析 Bearer：先比服务令牌，再查会话。
func (a *api) authenticate(r *http.Request) (authInfo, error) {
	raw := bearerToken(r)
	if raw == "" {
		return authInfo{}, errors.New("missing token")
	}
	if a.token != "" && subtle.ConstantTimeCompare([]byte(raw), []byte(a.token)) == 1 {
		return authInfo{
			User:   store.User{ID: 0, Username: "admin-token", Role: store.RoleAdmin, Status: store.StatusActive},
			Legacy: true,
		}, nil
	}

	sess, err := a.acct.SessionByTokenHash(r.Context(), auth.HashToken(raw))
	if err != nil {
		return authInfo{}, err
	}
	now := a.now().Unix()
	if sess.ExpiresAt <= now {
		_, _ = a.acct.DeleteSession(r.Context(), sess.ID, sess.UserID)
		return authInfo{}, errors.New("session expired")
	}
	u, err := a.acct.UserByID(r.Context(), sess.UserID)
	if err != nil {
		return authInfo{}, err
	}
	if u.Status != store.StatusActive {
		return authInfo{}, errors.New("user disabled")
	}
	if now-sess.LastSeenAt >= sessionTouchIntervalSecs {
		_ = a.acct.TouchSession(r.Context(), sess.ID, now)
	}
	return authInfo{User: u, SessionID: sess.ID}, nil
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func (a *api) writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeAPIError(w, r, status, code, message)
}

// writeAPIError 是包级统一错误输出，旧版 REST 也复用它。
func writeAPIError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	id := requestID(w, r)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorEnvelope{
		Error:     apiError{Code: code, Message: message},
		RequestID: id,
	})
}

func (a *api) writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// requestID 读取或生成请求 ID，并写回响应头。
func requestID(w http.ResponseWriter, r *http.Request) string {
	if id := r.Header.Get("X-Request-Id"); id != "" && len(id) <= 64 {
		w.Header().Set("X-Request-Id", id)
		return id
	}
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	id := hex.EncodeToString(raw)
	w.Header().Set("X-Request-Id", id)
	return id
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return fmt.Errorf("Content-Type 需为 application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func parsePage(r *http.Request) (store.Page, error) {
	page, size := 1, defaultPageSize
	if raw := r.URL.Query().Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return store.Page{}, errors.New("page 需为正整数")
		}
		page = n
	}
	if raw := r.URL.Query().Get("pageSize"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxPageSize {
			return store.Page{}, fmt.Errorf("pageSize 需在 1-%d 之间", maxPageSize)
		}
		size = n
	}
	return store.Page{Page: page, PageSize: size}, nil
}

// pageBody 是列表统一响应。
type pageBody struct {
	Items    any `json:"items"`
	Page     int `json:"page"`
	PageSize int `json:"pageSize"`
	Total    int `json:"total"`
}

// userDTO 是对外用户视图（不含密码哈希）。
type userDTO struct {
	ID          uint64 `json:"id"`
	Username    string `json:"username"`
	Email       string `json:"email"`
	Role        string `json:"role"`
	Status      string `json:"status"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
	LastLoginAt int64  `json:"lastLoginAt"`
}

func toUserDTO(u store.User) userDTO {
	return userDTO{
		ID: u.ID, Username: u.Username, Email: u.Email, Role: u.Role, Status: u.Status,
		CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt, LastLoginAt: u.LastLoginAt,
	}
}

func validRole(r string) bool { return r == store.RoleAdmin || r == store.RoleUser }

func validStatus(s string) bool { return s == store.StatusActive || s == store.StatusDisabled }

// effectiveSetting 读取设置或返回默认值。
func (a *api) setting(ctx context.Context, key, fallback string) string {
	v, err := a.acct.Setting(ctx, key)
	if err != nil || v == "" {
		return fallback
	}
	return v
}

func (a *api) sessionTTL(ctx context.Context) time.Duration {
	raw := a.setting(ctx, settingSessionTTLHours, strconv.Itoa(defaultSessionTTLHours))
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxSessionTTLHours {
		n = defaultSessionTTLHours
	}
	return time.Duration(n) * time.Hour
}

func (a *api) registrationOpen(ctx context.Context) bool {
	return a.setting(ctx, settingAllowRegistration, "false") == "true"
}

// intSetting 读取整数设置并做范围收敛，非法值回退默认值。
func (a *api) intSetting(ctx context.Context, key string, def, min, max int) int {
	raw := a.setting(ctx, key, strconv.Itoa(def))
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return def
	}
	return n
}

func (a *api) loginLimitConfig(ctx context.Context) auth.LimitConfig {
	return auth.LimitConfig{
		AccountMax: a.intSetting(ctx, settingLoginMaxFailures, defaultLoginMaxFailures, 1, 100),
		IPMax:      a.intSetting(ctx, settingLoginIPMaxFailures, defaultLoginIPMaxFailures, 1, 1000),
		Window:     time.Duration(a.intSetting(ctx, settingLoginWindowMinutes, defaultLoginWindowMinutes, 1, 1440)) * time.Minute,
		Lock:       time.Duration(a.intSetting(ctx, settingLoginLockMinutes, defaultLoginLockMinutes, 1, 1440)) * time.Minute,
	}
}

func (a *api) passwordResetTTL(ctx context.Context) time.Duration {
	return time.Duration(a.intSetting(ctx, settingPasswordResetTTLMinutes, defaultPasswordResetTTLMinutes, 5, maxPasswordResetTTLMinutes)) * time.Minute
}

// newSession 创建会话并返回明文令牌（只在这里出现一次）。
func (a *api) newSession(ctx context.Context, u store.User, r *http.Request) (string, store.Session, error) {
	// 顺手清理过期会话与 24h 前的幂等记录，避免长期运行后表膨胀。
	nowUnix := a.now().Unix()
	_ = a.acct.PurgeExpiredSessions(ctx, nowUnix)
	_ = a.acct.PurgeIdempotency(ctx, nowUnix-int64(idempotencyTTL/time.Second))

	plain, hash, err := auth.NewToken()
	if err != nil {
		return "", store.Session{}, err
	}
	id, err := auth.NewID()
	if err != nil {
		return "", store.Session{}, err
	}
	now := a.now()
	sess := store.Session{
		ID: id, UserID: u.ID, TokenHash: hash,
		CreatedAt: now.Unix(), ExpiresAt: now.Add(a.sessionTTL(ctx)).Unix(), LastSeenAt: now.Unix(),
		UserAgent: truncate(r.UserAgent(), 200), IP: clientIP(r),
	}
	if err := a.acct.CreateSession(ctx, sess); err != nil {
		return "", store.Session{}, err
	}
	return plain, sess, nil
}

func (a *api) audit(r *http.Request, u store.User, action, target, detail, result string) {
	_ = a.acct.AppendAudit(r.Context(), store.AuditEntry{
		At: a.now().Unix(), UserID: u.ID, Username: u.Username,
		Action: action, Target: target, Detail: detail, IP: clientIP(r), Result: result,
	})
}

func (a *api) auditUsername(r *http.Request, username, action, target, detail, result string) {
	_ = a.acct.AppendAudit(r.Context(), store.AuditEntry{
		At: a.now().Unix(), Username: username,
		Action: action, Target: target, Detail: detail, IP: clientIP(r), Result: result,
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return truncate(r.RemoteAddr, 64)
	}
	return host
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// idempotent 处理幂等键：命中则回放，未命中执行并保存。
func (a *api) idempotent(w http.ResponseWriter, r *http.Request, info authInfo, fn func() (int, any)) {
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || info.Legacy || info.User.ID == 0 {
		status, payload := fn()
		a.writeJSON(w, r, status, payload)
		return
	}
	if len(key) > 128 {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", "Idempotency-Key 过长")
		return
	}

	rec, err := a.acct.Idempotency(r.Context(), info.User.ID, key)
	switch {
	case err == nil:
		if rec.Method != r.Method || rec.Path != r.URL.Path {
			a.writeError(w, r, http.StatusConflict, "idempotency_conflict", "幂等键已用于其它请求")
			return
		}
		if len(rec.Body) > 0 {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		w.Header().Set("Idempotent-Replayed", "true")
		w.WriteHeader(rec.Status)
		_, _ = w.Write(rec.Body)
		return
	case !errors.Is(err, store.ErrNotFound):
		a.writeError(w, r, http.StatusInternalServerError, "internal", "读取幂等记录失败")
		return
	}

	status, payload := fn()
	var body []byte
	if payload != nil {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			a.writeError(w, r, http.StatusInternalServerError, "internal", "序列化响应失败")
			return
		}
	}
	_ = a.acct.SaveIdempotency(r.Context(), store.IdempotencyRecord{
		UserID: info.User.ID, Key: key, Method: r.Method, Path: r.URL.Path,
		Status: status, Body: body, CreatedAt: a.now().Unix(),
	})
	if len(body) > 0 {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// ---- 初始化与认证 ----

func (a *api) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := a.acct.CountUsers(r.Context())
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "读取账户状态失败")
		return
	}
	a.writeJSON(w, r, http.StatusOK, map[string]any{
		"initialized":       n > 0,
		"allowRegistration": a.registrationOpen(r.Context()),
		"siteName":          a.setting(r.Context(), settingSiteName, defaultSiteName),
	})
}

func (a *api) handleSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
		SiteName string `json:"siteName"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	n, err := a.acct.CountUsers(r.Context())
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "读取账户状态失败")
		return
	}
	if n > 0 {
		a.writeError(w, r, http.StatusConflict, "already_initialized", "系统已初始化")
		return
	}
	if err := auth.ValidateUsername(body.Username); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_username", err.Error())
		return
	}
	if err := auth.ValidatePassword(body.Password); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	if err := auth.ValidateEmail(body.Email); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_email", err.Error())
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "生成密码哈希失败")
		return
	}
	now := a.now().Unix()
	u, err := a.acct.CreateUser(r.Context(), store.User{
		Username: body.Username, Email: strings.TrimSpace(body.Email), PasswordHash: hash,
		Role: store.RoleAdmin, Status: store.StatusActive,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		a.writeError(w, r, http.StatusConflict, "username_taken", "用户名已存在")
		return
	}
	if name := strings.TrimSpace(body.SiteName); name != "" && len(name) <= 64 {
		_ = a.acct.SetSetting(r.Context(), settingSiteName, name)
	}
	token, sess, err := a.newSession(r.Context(), u, r)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "创建会话失败")
		return
	}
	a.audit(r, u, "setup", "system", "初始化管理员", "ok")
	a.writeJSON(w, r, http.StatusCreated, map[string]any{
		"token": token, "expiresAt": sess.ExpiresAt, "user": toUserDTO(u),
	})
}

func (a *api) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	username := strings.TrimSpace(body.Username)
	cfg := a.loginLimitConfig(r.Context())
	keys := []auth.KeyLimit{
		{Key: "acct:" + strings.ToLower(username), Max: cfg.AccountMax},
		{Key: "ip:" + clientIP(r), Max: cfg.IPMax},
	}
	if retry, blocked := a.limiter.Blocked(cfg, keys); blocked {
		a.auditUsername(r, username, "login_blocked", "auth", "冷却中", "denied")
		writeRetryAfter(w, retry)
		a.writeError(w, r, http.StatusTooManyRequests, "too_many_attempts",
			fmt.Sprintf("尝试次数过多，请 %s 后再试", humanDuration(retry)))
		return
	}

	u, err := a.acct.UserByUsername(r.Context(), username)
	// 无论用户是否存在都对同一份成本跑一次 Argon2：否则"不存在"会快 16 倍，
	// 统一文案也挡不住按耗时枚举用户名（见 TestLoginTimingUniformity）。
	hash := u.PasswordHash
	if err != nil || hash == "" {
		hash = auth.DummyPasswordHash
	}
	verified := auth.VerifyPassword(hash, body.Password)
	if err != nil || !verified {
		locked, hit := a.limiter.Failure(cfg, keys)
		a.auditUsername(r, username, "login_failed", "auth", "", "denied")
		if hit {
			writeRetryAfter(w, locked)
			a.auditUsername(r, username, "login_blocked", "auth", "达到失败阈值", "denied")
			a.writeError(w, r, http.StatusTooManyRequests, "too_many_attempts",
				fmt.Sprintf("尝试次数过多，请 %s 后再试", humanDuration(locked)))
			return
		}
		a.writeError(w, r, http.StatusUnauthorized, "invalid_credentials", "用户名或密码错误")
		return
	}
	if u.Status != store.StatusActive {
		locked, hit := a.limiter.Failure(cfg, keys)
		a.audit(r, u, "login_failed", "auth", "账户已停用", "denied")
		if hit {
			writeRetryAfter(w, locked)
			a.writeError(w, r, http.StatusTooManyRequests, "too_many_attempts",
				fmt.Sprintf("尝试次数过多，请 %s 后再试", humanDuration(locked)))
			return
		}
		a.writeError(w, r, http.StatusForbidden, "account_disabled", "账户已停用")
		return
	}
	a.limiter.Success([]string{"acct:" + strings.ToLower(username), "ip:" + clientIP(r)})

	token, sess, err := a.newSession(r.Context(), u, r)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "创建会话失败")
		return
	}
	u.LastLoginAt = a.now().Unix()
	u.UpdatedAt = u.LastLoginAt
	_ = a.acct.UpdateUser(r.Context(), u)
	a.audit(r, u, "login", "auth", "", "ok")
	a.writeJSON(w, r, http.StatusOK, map[string]any{
		"token": token, "expiresAt": sess.ExpiresAt, "user": toUserDTO(u),
	})
}

// writeRetryAfter 把剩余冷却时间写入 Retry-After（向上取整秒）。
func writeRetryAfter(w http.ResponseWriter, d time.Duration) {
	secs := int64((d + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.FormatInt(secs, 10))
}

func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()+0.5))
	}
	return fmt.Sprintf("%d 分钟", int((d+time.Minute-1)/time.Minute))
}

func (a *api) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !a.registrationOpen(r.Context()) {
		a.writeError(w, r, http.StatusForbidden, "registration_closed", "未开放注册，请联系管理员创建账户")
		return
	}
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err := auth.ValidateEmail(body.Email); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_email", err.Error())
		return
	}
	if err := auth.ValidateUsername(body.Username); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_username", err.Error())
		return
	}
	if err := auth.ValidatePassword(body.Password); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "生成密码哈希失败")
		return
	}
	now := a.now().Unix()
	u, err := a.acct.CreateUser(r.Context(), store.User{
		Username: body.Username, Email: strings.TrimSpace(body.Email), PasswordHash: hash,
		Role: store.RoleUser, Status: store.StatusActive,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		a.writeError(w, r, http.StatusConflict, "username_taken", "用户名已存在")
		return
	}
	token, sess, err := a.newSession(r.Context(), u, r)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "创建会话失败")
		return
	}
	a.audit(r, u, "register", "auth", "", "ok")
	a.writeJSON(w, r, http.StatusCreated, map[string]any{
		"token": token, "expiresAt": sess.ExpiresAt, "user": toUserDTO(u),
	})
}

func (a *api) handleLogout(w http.ResponseWriter, r *http.Request, info authInfo) {
	if !info.Legacy && info.SessionID != "" {
		_, _ = a.acct.DeleteSession(r.Context(), info.SessionID, info.User.ID)
	}
	a.audit(r, info.User, "logout", "auth", "", "ok")
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) handleMe(w http.ResponseWriter, r *http.Request, info authInfo) {
	a.writeJSON(w, r, http.StatusOK, map[string]any{"user": toUserDTO(info.User)})
}

func (a *api) handleChangePassword(w http.ResponseWriter, r *http.Request, info authInfo) {
	if info.Legacy {
		a.writeError(w, r, http.StatusForbidden, "forbidden", "服务令牌不支持修改密码")
		return
	}
	var body struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if !auth.VerifyPassword(info.User.PasswordHash, body.OldPassword) {
		a.writeError(w, r, http.StatusBadRequest, "invalid_credentials", "原密码错误")
		return
	}
	if err := auth.ValidatePassword(body.NewPassword); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	hash, err := auth.HashPassword(body.NewPassword)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "生成密码哈希失败")
		return
	}
	u := info.User
	u.PasswordHash = hash
	u.UpdatedAt = a.now().Unix()
	if err := a.acct.UpdateUser(r.Context(), u); err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "更新密码失败")
		return
	}
	if info.SessionID != "" {
		_ = a.acct.DeleteOtherSessions(r.Context(), u.ID, info.SessionID)
	}
	a.audit(r, u, "password_change", "self", "", "ok")
	w.WriteHeader(http.StatusNoContent)
}

// ---- 密码找回 ----

// handleForgotPassword 申请重置令牌。
// 无论账号是否存在都返回 204，避免用户名/邮箱枚举；邮件内容只发给账户绑定的邮箱。
func (a *api) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Identifier string `json:"identifier"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	ident := strings.TrimSpace(body.Identifier)

	cfg := a.loginLimitConfig(r.Context())
	ipKey := auth.KeyLimit{Key: "reset:" + clientIP(r), Max: resetRequestIPLimit}
	if retry, blocked := a.limiter.Blocked(cfg, []auth.KeyLimit{ipKey}); blocked {
		writeRetryAfter(w, retry)
		a.writeError(w, r, http.StatusTooManyRequests, "too_many_attempts",
			fmt.Sprintf("申请过于频繁，请 %s 后再试", humanDuration(retry)))
		return
	}
	_, _ = a.limiter.Failure(cfg, []auth.KeyLimit{ipKey})

	u, err := a.acct.UserByUsername(r.Context(), ident)
	if err != nil {
		u, err = a.acct.UserByEmail(r.Context(), ident)
	}
	if err != nil || u.Status != store.StatusActive || u.Email == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	plain, hash, err := auth.NewToken()
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "生成重置令牌失败")
		return
	}
	id, err := auth.NewID()
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "生成重置令牌失败")
		return
	}
	now := a.now()
	ttl := a.passwordResetTTL(r.Context())
	_ = a.acct.PurgePasswordResets(r.Context(), now.Add(-time.Duration(maxPasswordResetTTLMinutes)*time.Minute).Unix())
	_ = a.acct.DeleteUserPasswordResets(r.Context(), u.ID) // 同一账户只保留一个有效令牌
	if err := a.acct.CreatePasswordReset(r.Context(), store.PasswordReset{
		ID: id, UserID: u.ID, TokenHash: hash,
		CreatedAt: now.Unix(), ExpiresAt: now.Add(ttl).Unix(), RequestedIP: clientIP(r),
	}); err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "保存重置令牌失败")
		return
	}

	result := "ok"
	if a.mailer != nil {
		text := fmt.Sprintf("账户 %s 的密码重置令牌：%s\n有效期 %d 分钟，仅可使用一次。\n若非本人操作请忽略本邮件。",
			u.Username, plain, int(ttl.Minutes()))
		// Secret 让日志发送器知道正文里哪一段是凭据：默认打码，只有显式调试开关才输出原文。
		if err := a.mailer.Send(r.Context(), mail.Message{
			To: u.Email, Subject: "SD-WAN 密码重置", Text: text, Secret: plain,
		}); err != nil {
			result = "mail_failed"
			slog.Warn("password reset mail failed", "user", u.Username, "err", err)
		}
	}
	a.audit(r, u, "password_reset_request", "self", "ttl="+strconv.Itoa(int(ttl.Minutes()))+"m", result)
	w.WriteHeader(http.StatusNoContent)
}

// handleResetPassword 消费一次性令牌并重置密码；令牌过期、已用或不存在统一返回 invalid_token。
func (a *api) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token       string `json:"token"`
		NewPassword string `json:"newPassword"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(body.Token) == "" {
		a.writeError(w, r, http.StatusBadRequest, "invalid_token", "重置令牌无效或已过期")
		return
	}
	if err := auth.ValidatePassword(body.NewPassword); err != nil {
		a.writeError(w, r, http.StatusBadRequest, "weak_password", err.Error())
		return
	}
	rec, ok, err := a.acct.ConsumePasswordReset(r.Context(), auth.HashToken(body.Token), a.now().Unix())
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "校验重置令牌失败")
		return
	}
	if !ok {
		a.writeError(w, r, http.StatusBadRequest, "invalid_token", "重置令牌无效或已过期")
		return
	}
	u, err := a.acct.UserByID(r.Context(), rec.UserID)
	if err != nil || u.Status != store.StatusActive {
		a.writeError(w, r, http.StatusForbidden, "account_disabled", "账户不存在或已停用")
		return
	}
	hash, err := auth.HashPassword(body.NewPassword)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "生成密码哈希失败")
		return
	}
	u.PasswordHash = hash
	u.UpdatedAt = a.now().Unix()
	if err := a.acct.UpdateUser(r.Context(), u); err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "更新密码失败")
		return
	}
	_ = a.acct.DeleteUserSessions(r.Context(), u.ID)
	_ = a.acct.DeleteUserPasswordResets(r.Context(), u.ID)
	a.audit(r, u, "password_reset", "self", "", "ok")
	w.WriteHeader(http.StatusNoContent)
}

type sessionDTO struct {
	ID         string `json:"id"`
	CreatedAt  int64  `json:"createdAt"`
	ExpiresAt  int64  `json:"expiresAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
	UserAgent  string `json:"userAgent"`
	IP         string `json:"ip"`
	Current    bool   `json:"current"`
}

func (a *api) handleListSessions(w http.ResponseWriter, r *http.Request, info authInfo) {
	if info.Legacy {
		a.writeJSON(w, r, http.StatusOK, map[string]any{"items": []sessionDTO{}})
		return
	}
	list, err := a.acct.ListSessions(r.Context(), info.User.ID)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "读取会话失败")
		return
	}
	items := make([]sessionDTO, 0, len(list))
	now := a.now().Unix()
	for _, s := range list {
		if s.ExpiresAt <= now {
			continue
		}
		items = append(items, sessionDTO{
			ID: s.ID, CreatedAt: s.CreatedAt, ExpiresAt: s.ExpiresAt, LastSeenAt: s.LastSeenAt,
			UserAgent: s.UserAgent, IP: s.IP, Current: s.ID == info.SessionID,
		})
	}
	a.writeJSON(w, r, http.StatusOK, map[string]any{"items": items})
}

func (a *api) handleRevokeSession(w http.ResponseWriter, r *http.Request, info authInfo) {
	if info.Legacy {
		a.writeError(w, r, http.StatusForbidden, "forbidden", "服务令牌无会话")
		return
	}
	id := r.PathValue("id")
	ok, err := a.acct.DeleteSession(r.Context(), id, info.User.ID)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "吊销会话失败")
		return
	}
	if !ok {
		a.writeError(w, r, http.StatusNotFound, "not_found", "会话不存在")
		return
	}
	a.audit(r, info.User, "session_revoke", id, "", "ok")
	w.WriteHeader(http.StatusNoContent)
}

// ---- 用户管理 ----

func (a *api) handleListUsers(w http.ResponseWriter, r *http.Request, info authInfo) {
	page, err := parsePage(r)
	if err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	q := r.URL.Query()
	filter := store.UserFilter{Query: q.Get("q"), Status: q.Get("status"), Role: q.Get("role")}
	if filter.Status != "" && !validStatus(filter.Status) {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", "status 非法")
		return
	}
	if filter.Role != "" && !validRole(filter.Role) {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", "role 非法")
		return
	}
	list, total, err := a.acct.ListUsers(r.Context(), filter, page)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "读取用户失败")
		return
	}
	items := make([]userDTO, 0, len(list))
	for _, u := range list {
		items = append(items, toUserDTO(u))
	}
	a.writeJSON(w, r, http.StatusOK, pageBody{Items: items, Page: page.Page, PageSize: page.PageSize, Total: total})
}

func (a *api) handleCreateUser(w http.ResponseWriter, r *http.Request, info authInfo) {
	a.idempotent(w, r, info, func() (int, any) {
		var body struct {
			Username string `json:"username"`
			Email    string `json:"email"`
			Password string `json:"password"`
			Role     string `json:"role"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", err.Error()}}
		}
		if body.Role == "" {
			body.Role = store.RoleUser
		}
		if err := auth.ValidateUsername(body.Username); err != nil {
			return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_username", err.Error()}}
		}
		if !validRole(body.Role) {
			return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", "role 需为 admin 或 user"}}
		}
		if err := auth.ValidateEmail(body.Email); err != nil {
			return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_email", err.Error()}}
		}
		if err := auth.ValidatePassword(body.Password); err != nil {
			return http.StatusBadRequest, errorEnvelope{Error: apiError{"weak_password", err.Error()}}
		}
		hash, err := auth.HashPassword(body.Password)
		if err != nil {
			return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "生成密码哈希失败"}}
		}
		now := a.now().Unix()
		u, err := a.acct.CreateUser(r.Context(), store.User{
			Username: body.Username, Email: strings.TrimSpace(body.Email), PasswordHash: hash,
			Role: body.Role, Status: store.StatusActive, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return http.StatusConflict, errorEnvelope{Error: apiError{"username_taken", "用户名已存在"}}
		}
		a.audit(r, info.User, "user_create", u.Username, "role="+u.Role, "ok")
		return http.StatusCreated, toUserDTO(u)
	})
}

func (a *api) targetUser(r *http.Request) (store.User, error) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil || id == 0 {
		return store.User{}, store.ErrNotFound
	}
	return a.acct.UserByID(r.Context(), id)
}

func (a *api) handleGetUser(w http.ResponseWriter, r *http.Request, _ authInfo) {
	u, err := a.targetUser(r)
	if err != nil {
		a.writeError(w, r, http.StatusNotFound, "not_found", "用户不存在")
		return
	}
	a.writeJSON(w, r, http.StatusOK, toUserDTO(u))
}

func (a *api) handlePatchUser(w http.ResponseWriter, r *http.Request, info authInfo) {
	a.idempotent(w, r, info, func() (int, any) {
		u, err := a.targetUser(r)
		if err != nil {
			return http.StatusNotFound, errorEnvelope{Error: apiError{"not_found", "用户不存在"}}
		}
		var body struct {
			Email    *string `json:"email"`
			Role     *string `json:"role"`
			Status   *string `json:"status"`
			Password *string `json:"password"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", err.Error()}}
		}

		next := u
		if body.Email != nil {
			if err := auth.ValidateEmail(*body.Email); err != nil {
				return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_email", err.Error()}}
			}
			next.Email = strings.TrimSpace(*body.Email)
		}
		if body.Role != nil {
			if !validRole(*body.Role) {
				return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", "role 非法"}}
			}
			next.Role = *body.Role
		}
		if body.Status != nil {
			if !validStatus(*body.Status) {
				return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", "status 非法"}}
			}
			next.Status = *body.Status
		}
		if next.ID == info.User.ID {
			if next.Status == store.StatusDisabled {
				return http.StatusForbidden, errorEnvelope{Error: apiError{"self_operation", "不能停用当前账户"}}
			}
			if next.Role != store.RoleAdmin {
				return http.StatusForbidden, errorEnvelope{Error: apiError{"self_operation", "不能降级当前账户"}}
			}
		}
		demoting := u.Role == store.RoleAdmin && (next.Role != store.RoleAdmin || next.Status != store.StatusActive)
		if demoting {
			admins, err := a.acct.CountAdmins(r.Context())
			if err != nil {
				return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "读取管理员数量失败"}}
			}
			if admins <= 1 {
				return http.StatusConflict, errorEnvelope{Error: apiError{"last_admin", "至少保留一个启用的管理员"}}
			}
		}
		if body.Password != nil {
			if err := auth.ValidatePassword(*body.Password); err != nil {
				return http.StatusBadRequest, errorEnvelope{Error: apiError{"weak_password", err.Error()}}
			}
			hash, err := auth.HashPassword(*body.Password)
			if err != nil {
				return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "生成密码哈希失败"}}
			}
			next.PasswordHash = hash
		}
		next.UpdatedAt = a.now().Unix()
		if err := a.acct.UpdateUser(r.Context(), next); err != nil {
			return http.StatusConflict, errorEnvelope{Error: apiError{"conflict", "更新用户失败"}}
		}
		if body.Password != nil || next.Status == store.StatusDisabled {
			_ = a.acct.DeleteUserSessions(r.Context(), next.ID)
		}
		action := "user_update"
		if body.Status != nil && next.Status == store.StatusDisabled && u.Status != store.StatusDisabled {
			action = "user_disable"
		} else if body.Status != nil && next.Status == store.StatusActive && u.Status != store.StatusActive {
			action = "user_enable"
		}
		a.audit(r, info.User, action, next.Username, "", "ok")
		return http.StatusOK, toUserDTO(next)
	})
}

func (a *api) handleDeleteUser(w http.ResponseWriter, r *http.Request, info authInfo) {
	a.idempotent(w, r, info, func() (int, any) {
		u, err := a.targetUser(r)
		if err != nil {
			return http.StatusNotFound, errorEnvelope{Error: apiError{"not_found", "用户不存在"}}
		}
		if u.ID == info.User.ID {
			return http.StatusForbidden, errorEnvelope{Error: apiError{"self_operation", "不能删除当前账户"}}
		}
		if u.Role == store.RoleAdmin && u.Status == store.StatusActive {
			admins, err := a.acct.CountAdmins(r.Context())
			if err != nil {
				return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "读取管理员数量失败"}}
			}
			if admins <= 1 {
				return http.StatusConflict, errorEnvelope{Error: apiError{"last_admin", "至少保留一个启用的管理员"}}
			}
		}
		if err := a.acct.DeleteUser(r.Context(), u.ID); err != nil {
			return http.StatusNotFound, errorEnvelope{Error: apiError{"not_found", "用户不存在"}}
		}
		a.audit(r, info.User, "user_delete", u.Username, "", "ok")
		return http.StatusNoContent, nil
	})
}

func (a *api) handleRevokeUserSessions(w http.ResponseWriter, r *http.Request, info authInfo) {
	u, err := a.targetUser(r)
	if err != nil {
		a.writeError(w, r, http.StatusNotFound, "not_found", "用户不存在")
		return
	}
	if err := a.acct.DeleteUserSessions(r.Context(), u.ID); err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "吊销会话失败")
		return
	}
	a.audit(r, info.User, "sessions_revoke", u.Username, "", "ok")
	w.WriteHeader(http.StatusNoContent)
}

// ---- 设置 ----

type settingsDTO struct {
	SiteName                string `json:"siteName"`
	AllowRegistration       bool   `json:"allowRegistration"`
	SessionTTLHours         int    `json:"sessionTTLHours"`
	LoginMaxFailures        int    `json:"loginMaxFailures"`
	LoginIPMaxFailures      int    `json:"loginIPMaxFailures"`
	LoginWindowMinutes      int    `json:"loginWindowMinutes"`
	LoginLockMinutes        int    `json:"loginLockMinutes"`
	PasswordResetTTLMinutes int    `json:"passwordResetTTLMinutes"`
}

func (a *api) currentSettings(ctx context.Context) settingsDTO {
	ttl, err := strconv.Atoi(a.setting(ctx, settingSessionTTLHours, strconv.Itoa(defaultSessionTTLHours)))
	if err != nil || ttl < 1 || ttl > maxSessionTTLHours {
		ttl = defaultSessionTTLHours
	}
	return settingsDTO{
		SiteName:                a.setting(ctx, settingSiteName, defaultSiteName),
		AllowRegistration:       a.setting(ctx, settingAllowRegistration, "false") == "true",
		SessionTTLHours:         ttl,
		LoginMaxFailures:        a.intSetting(ctx, settingLoginMaxFailures, defaultLoginMaxFailures, 1, 100),
		LoginIPMaxFailures:      a.intSetting(ctx, settingLoginIPMaxFailures, defaultLoginIPMaxFailures, 1, 1000),
		LoginWindowMinutes:      a.intSetting(ctx, settingLoginWindowMinutes, defaultLoginWindowMinutes, 1, 1440),
		LoginLockMinutes:        a.intSetting(ctx, settingLoginLockMinutes, defaultLoginLockMinutes, 1, 1440),
		PasswordResetTTLMinutes: a.intSetting(ctx, settingPasswordResetTTLMinutes, defaultPasswordResetTTLMinutes, 5, maxPasswordResetTTLMinutes),
	}
}

func (a *api) handleGetSettings(w http.ResponseWriter, r *http.Request, _ authInfo) {
	a.writeJSON(w, r, http.StatusOK, a.currentSettings(r.Context()))
}

func (a *api) handlePutSettings(w http.ResponseWriter, r *http.Request, info authInfo) {
	a.idempotent(w, r, info, func() (int, any) {
		var body struct {
			SiteName                *string `json:"siteName"`
			AllowRegistration       *bool   `json:"allowRegistration"`
			SessionTTLHours         *int    `json:"sessionTTLHours"`
			LoginMaxFailures        *int    `json:"loginMaxFailures"`
			LoginIPMaxFailures      *int    `json:"loginIPMaxFailures"`
			LoginWindowMinutes      *int    `json:"loginWindowMinutes"`
			LoginLockMinutes        *int    `json:"loginLockMinutes"`
			PasswordResetTTLMinutes *int    `json:"passwordResetTTLMinutes"`
		}
		if err := decodeJSON(w, r, &body); err != nil {
			return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", err.Error()}}
		}
		if body.SiteName != nil {
			name := strings.TrimSpace(*body.SiteName)
			if name == "" || len(name) > 64 {
				return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", "站点名称需为 1-64 字符"}}
			}
			if err := a.acct.SetSetting(r.Context(), settingSiteName, name); err != nil {
				return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "保存设置失败"}}
			}
		}
		if body.AllowRegistration != nil {
			v := "false"
			if *body.AllowRegistration {
				v = "true"
			}
			if err := a.acct.SetSetting(r.Context(), settingAllowRegistration, v); err != nil {
				return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "保存设置失败"}}
			}
		}
		if body.SessionTTLHours != nil {
			if *body.SessionTTLHours < 1 || *body.SessionTTLHours > maxSessionTTLHours {
				return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request", fmt.Sprintf("会话时长需在 1-%d 小时", maxSessionTTLHours)}}
			}
			if err := a.acct.SetSetting(r.Context(), settingSessionTTLHours, strconv.Itoa(*body.SessionTTLHours)); err != nil {
				return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "保存设置失败"}}
			}
		}
		type intSetting struct {
			key   string
			value *int
			min   int
			max   int
			label string
		}
		for _, item := range []intSetting{
			{settingLoginMaxFailures, body.LoginMaxFailures, 1, 100, "登录失败阈值"},
			{settingLoginIPMaxFailures, body.LoginIPMaxFailures, 1, 1000, "IP 失败阈值"},
			{settingLoginWindowMinutes, body.LoginWindowMinutes, 1, 1440, "失败统计窗口"},
			{settingLoginLockMinutes, body.LoginLockMinutes, 1, 1440, "锁定时长"},
			{settingPasswordResetTTLMinutes, body.PasswordResetTTLMinutes, 5, maxPasswordResetTTLMinutes, "重置令牌有效期"},
		} {
			if item.value == nil {
				continue
			}
			if *item.value < item.min || *item.value > item.max {
				return http.StatusBadRequest, errorEnvelope{Error: apiError{"invalid_request",
					fmt.Sprintf("%s 需在 %d-%d 之间", item.label, item.min, item.max)}}
			}
			if err := a.acct.SetSetting(r.Context(), item.key, strconv.Itoa(*item.value)); err != nil {
				return http.StatusInternalServerError, errorEnvelope{Error: apiError{"internal", "保存设置失败"}}
			}
		}
		next := a.currentSettings(r.Context())
		a.audit(r, info.User, "settings_update", "system",
			fmt.Sprintf("registration=%v ttl=%d loginMax=%d ipMax=%d lock=%dm",
				next.AllowRegistration, next.SessionTTLHours, next.LoginMaxFailures,
				next.LoginIPMaxFailures, next.LoginLockMinutes), "ok")
		return http.StatusOK, next
	})
}

// ---- 审计与概览 ----

func (a *api) handleListAudit(w http.ResponseWriter, r *http.Request, _ authInfo) {
	page, err := parsePage(r)
	if err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	filter := store.AuditFilter{Action: r.URL.Query().Get("action")}
	if raw := r.URL.Query().Get("userId"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			a.writeError(w, r, http.StatusBadRequest, "invalid_request", "userId 非法")
			return
		}
		filter.UserID = id
	}
	list, total, err := a.acct.ListAudit(r.Context(), filter, page)
	if err != nil {
		a.writeError(w, r, http.StatusInternalServerError, "internal", "读取审计失败")
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, e := range list {
		items = append(items, map[string]any{
			"id": e.ID, "at": e.At, "userId": e.UserID, "username": e.Username,
			"action": e.Action, "target": e.Target, "detail": e.Detail,
			"ip": e.IP, "result": e.Result,
		})
	}
	a.writeJSON(w, r, http.StatusOK, pageBody{Items: items, Page: page.Page, PageSize: page.PageSize, Total: total})
}

func (a *api) handleOverview(w http.ResponseWriter, r *http.Request, _ authInfo) {
	netID, err := netQuery(r)
	if err != nil {
		a.writeError(w, r, http.StatusBadRequest, "invalid_request", "net 参数非法")
		return
	}
	out := map[string]any{"netId": netID}
	if devices, err := a.base.Devices(r.Context(), netID); err == nil {
		online := 0
		for _, d := range devices {
			if d.Online {
				online++
			}
		}
		out["devices"] = len(devices)
		out["online"] = online
	}
	if regions, err := a.base.RelayRegions(r.Context()); err == nil {
		out["relayRegions"] = len(regions)
	}
	rules, _ := a.policy.Rules(netID)
	out["aclRules"] = len(rules)
	out["dnsRecords"] = len(a.policy.DNSRecords(netID))
	if users, err := a.acct.CountUsers(r.Context()); err == nil {
		out["users"] = users
	}
	a.writeJSON(w, r, http.StatusOK, out)
}
