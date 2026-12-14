package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"sdwan/internal/store/sqlite"
)

// 管理面 API 与账户体系测试：覆盖初始化、登录、会话、权限边界、分页、幂等与审计。
// 使用真实 SQLite（临时文件），不 mock 存储层，保证迁移与 SQL 一起被测到。

type apiEnv struct {
	t   *testing.T
	srv *httptest.Server
}

func newAPIEnv(t *testing.T) *apiEnv {
	t.Helper()
	st, err := sqlite.Open("sqlite://" + filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	handler := NewAdminHandlerWithOptions(AdminOptions{
		Store:        st,
		Policy:       NewPolicyStore(),
		SecureLegacy: true,
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(func() {
		srv.Close()
		_ = st.Close()
	})
	return &apiEnv{t: t, srv: srv}
}

func (e *apiEnv) do(method, path string, body any, token string, headers map[string]string) (int, []byte, http.Header) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, reader)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, resp.Header
}

func (e *apiEnv) mustJSON(code int, raw []byte, want int) map[string]any {
	e.t.Helper()
	if code != want {
		e.t.Fatalf("status = %d, want %d, body = %s", code, want, raw)
	}
	var out map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		if err := json.Unmarshal(raw, &out); err != nil {
			e.t.Fatalf("decode: %v (%s)", err, raw)
		}
	}
	return out
}

func (e *apiEnv) errCode(raw []byte) string {
	e.t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		e.t.Fatalf("decode error envelope: %v (%s)", err, raw)
	}
	return env.Error.Code
}

func (e *apiEnv) setupAdmin() string {
	e.t.Helper()
	code, raw, _ := e.do(http.MethodPost, "/api/v1/setup", map[string]string{
		"username": "admin", "password": "admin-pass-1", "siteName": "测试站点",
	}, "", nil)
	out := e.mustJSON(code, raw, http.StatusCreated)
	token, _ := out["token"].(string)
	if token == "" {
		e.t.Fatalf("setup 未返回 token: %s", raw)
	}
	return token
}

func TestSetupAndAuthBoundary(t *testing.T) {
	e := newAPIEnv(t)

	code, raw, _ := e.do(http.MethodGet, "/api/v1/setup/status", nil, "", nil)
	out := e.mustJSON(code, raw, http.StatusOK)
	if out["initialized"] != false {
		t.Fatalf("初始化前 initialized = %v", out["initialized"])
	}

	// 弱密码被拒绝。
	code, raw, _ = e.do(http.MethodPost, "/api/v1/setup", map[string]string{"username": "admin", "password": "short"}, "", nil)
	if code != http.StatusBadRequest || e.errCode(raw) != "weak_password" {
		t.Fatalf("弱密码: code=%d body=%s", code, raw)
	}

	token := e.setupAdmin()

	code, raw, _ = e.do(http.MethodGet, "/api/v1/setup/status", nil, "", nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	if out["initialized"] != true || out["siteName"] != "测试站点" {
		t.Fatalf("初始化后 status = %v", out)
	}

	// 不能重复初始化。
	code, raw, _ = e.do(http.MethodPost, "/api/v1/setup", map[string]string{"username": "admin2", "password": "admin-pass-2"}, "", nil)
	if code != http.StatusConflict || e.errCode(raw) != "already_initialized" {
		t.Fatalf("重复初始化: code=%d body=%s", code, raw)
	}

	// 未登录访问受保护端点。
	code, raw, _ = e.do(http.MethodGet, "/api/v1/users", nil, "", nil)
	if code != http.StatusUnauthorized || e.errCode(raw) != "unauthorized" {
		t.Fatalf("未登录: code=%d body=%s", code, raw)
	}

	// 未初始化时旧版 REST 放行；初始化后要求登录。
	code, _, _ = e.do(http.MethodGet, "/devices", nil, "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("/devices 未登录 status = %d", code)
	}
	code, _, _ = e.do(http.MethodGet, "/devices", nil, token, nil)
	if code != http.StatusOK {
		t.Fatalf("/devices 登录后 status = %d", code)
	}
	// metrics 始终放行。
	code, _, _ = e.do(http.MethodGet, "/metrics", nil, "", nil)
	if code != http.StatusOK {
		t.Fatalf("/metrics status = %d", code)
	}
}

func TestLoginSessionsAndPasswordChange(t *testing.T) {
	e := newAPIEnv(t)
	admin := e.setupAdmin()

	code, raw, _ := e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "admin", "password": "wrong-pass"}, "", nil)
	if code != http.StatusUnauthorized || e.errCode(raw) != "invalid_credentials" {
		t.Fatalf("错误密码: code=%d body=%s", code, raw)
	}

	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "admin", "password": "admin-pass-1"}, "", nil)
	out := e.mustJSON(code, raw, http.StatusOK)
	second, _ := out["token"].(string)
	if second == "" || second == admin {
		t.Fatalf("登录令牌异常: %q", second)
	}

	// 会话列表包含当前会话。
	code, raw, _ = e.do(http.MethodGet, "/api/v1/auth/sessions", nil, second, nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	items, _ := out["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("sessions = %s", raw)
	}
	var currentID string
	for _, it := range items {
		m := it.(map[string]any)
		if m["current"] == true {
			currentID, _ = m["id"].(string)
		}
	}
	if currentID == "" {
		t.Fatalf("未标记当前会话: %s", raw)
	}

	// 吊销另一个会话后，该令牌失效。
	for _, it := range items {
		m := it.(map[string]any)
		if m["current"] != true {
			id, _ := m["id"].(string)
			code, raw, _ = e.do(http.MethodDelete, "/api/v1/auth/sessions/"+id, nil, second, nil)
			if code != http.StatusNoContent {
				t.Fatalf("吊销会话: %d %s", code, raw)
			}
		}
	}
	code, _, _ = e.do(http.MethodGet, "/api/v1/auth/me", nil, admin, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("被吊销令牌仍可用: %d", code)
	}

	// 改密：旧密码失效，其它会话被清理。
	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/password", map[string]string{
		"oldPassword": "admin-pass-1", "newPassword": "admin-pass-2",
	}, second, nil)
	if code != http.StatusNoContent {
		t.Fatalf("改密: %d %s", code, raw)
	}
	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "admin", "password": "admin-pass-1"}, "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("旧密码仍可登录: %d %s", code, raw)
	}
	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "admin", "password": "admin-pass-2"}, "", nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	third, _ := out["token"].(string)

	// 登出后令牌失效。
	code, _, _ = e.do(http.MethodPost, "/api/v1/auth/logout", nil, third, nil)
	if code != http.StatusNoContent {
		t.Fatalf("登出 status = %d", code)
	}
	code, _, _ = e.do(http.MethodGet, "/api/v1/auth/me", nil, third, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("登出后仍可用: %d", code)
	}
}

func TestUserLifecycleAndPermissions(t *testing.T) {
	e := newAPIEnv(t)
	admin := e.setupAdmin()

	// 创建普通用户（幂等重放）。
	createBody := map[string]string{"username": "alice", "password": "alice-pass-1", "role": "user"}
	code, raw, hdr := e.do(http.MethodPost, "/api/v1/users", createBody, admin, map[string]string{"Idempotency-Key": "create-alice"})
	out := e.mustJSON(code, raw, http.StatusCreated)
	aliceID := uint64(out["id"].(float64))
	if hdr.Get("Idempotent-Replayed") != "" {
		t.Fatalf("首次请求不应标记重放")
	}
	code, raw, hdr = e.do(http.MethodPost, "/api/v1/users", createBody, admin, map[string]string{"Idempotency-Key": "create-alice"})
	e.mustJSON(code, raw, http.StatusCreated)
	if hdr.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("重放未标记: %v", hdr)
	}

	// 重复用户名（不同幂等键）→ 409 username_taken。
	code, raw, _ = e.do(http.MethodPost, "/api/v1/users", createBody, admin, map[string]string{"Idempotency-Key": "create-alice-2"})
	if code != http.StatusConflict || e.errCode(raw) != "username_taken" {
		t.Fatalf("重复用户名: %d %s", code, raw)
	}

	// 同一幂等键用于其它路径 → 409。
	code, raw, _ = e.do(http.MethodPut, "/api/v1/settings", map[string]any{"siteName": "x"}, admin, map[string]string{"Idempotency-Key": "create-alice"})
	if code != http.StatusConflict || e.errCode(raw) != "idempotency_conflict" {
		t.Fatalf("幂等键冲突: %d %s", code, raw)
	}

	// 普通用户登录后只能读，不可管理。
	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "alice", "password": "alice-pass-1"}, "", nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	alice := out["token"].(string)

	code, raw, _ = e.do(http.MethodGet, "/api/v1/users", nil, alice, nil)
	if code != http.StatusForbidden || e.errCode(raw) != "forbidden" {
		t.Fatalf("普通用户列用户: %d %s", code, raw)
	}
	code, _, _ = e.do(http.MethodGet, "/api/v1/settings", nil, alice, nil)
	if code != http.StatusOK {
		t.Fatalf("普通用户读设置: %d", code)
	}
	code, _, _ = e.do(http.MethodPut, "/api/v1/settings", map[string]any{"siteName": "x"}, alice, nil)
	if code != http.StatusForbidden {
		t.Fatalf("普通用户改设置: %d", code)
	}
	code, _, _ = e.do(http.MethodGet, "/api/v1/audit", nil, alice, nil)
	if code != http.StatusForbidden {
		t.Fatalf("普通用户读审计: %d", code)
	}
	// 旧版写接口同样要求管理员；读接口放行。
	code, raw, _ = e.do(http.MethodPut, "/acl", map[string]any{"netId": 1, "rules": []any{}}, alice, nil)
	if code != http.StatusForbidden || e.errCode(raw) != "forbidden" {
		t.Fatalf("普通用户写 ACL: %d %s", code, raw)
	}
	code, _, _ = e.do(http.MethodGet, "/acl?net=1", nil, alice, nil)
	if code != http.StatusOK {
		t.Fatalf("普通用户读 ACL: %d", code)
	}

	// 停用后会话立即失效。
	code, raw, _ = e.do(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", aliceID), map[string]string{"status": "disabled"}, admin, nil)
	if code != http.StatusOK {
		t.Fatalf("停用用户: %d %s", code, raw)
	}
	code, _, _ = e.do(http.MethodGet, "/api/v1/auth/me", nil, alice, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("停用后仍可访问: %d", code)
	}
	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "alice", "password": "alice-pass-1"}, "", nil)
	if code != http.StatusForbidden || e.errCode(raw) != "account_disabled" {
		t.Fatalf("停用账户登录: %d %s", code, raw)
	}

	// 启用 + 重置密码。
	code, _, _ = e.do(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", aliceID), map[string]string{"status": "active"}, admin, nil)
	if code != http.StatusOK {
		t.Fatalf("启用用户失败: %d", code)
	}
	code, _, _ = e.do(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", aliceID), map[string]string{"password": "alice-pass-2"}, admin, nil)
	if code != http.StatusOK {
		t.Fatalf("重置密码失败: %d", code)
	}
	code, _, _ = e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "alice", "password": "alice-pass-1"}, "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("旧密码仍可登录: %d", code)
	}

	// 管理员不能删除自己。
	code, raw, _ = e.do(http.MethodDelete, "/api/v1/users/1", nil, admin, nil)
	if code != http.StatusForbidden || e.errCode(raw) != "self_operation" {
		t.Fatalf("删除自己: %d %s", code, raw)
	}

	// 删除普通用户。
	code, raw, _ = e.do(http.MethodDelete, fmt.Sprintf("/api/v1/users/%d", aliceID), nil, admin, nil)
	if code != http.StatusNoContent {
		t.Fatalf("删除用户: %d %s", code, raw)
	}
	code, _, _ = e.do(http.MethodGet, fmt.Sprintf("/api/v1/users/%d", aliceID), nil, admin, nil)
	if code != http.StatusNotFound {
		t.Fatalf("删除后仍可查: %d", code)
	}
}

func TestLastAdminProtection(t *testing.T) {
	e := newAPIEnv(t)
	admin := e.setupAdmin()

	code, raw, _ := e.do(http.MethodPost, "/api/v1/users", map[string]string{
		"username": "admin2", "password": "admin2-pass", "role": "admin",
	}, admin, nil)
	out := e.mustJSON(code, raw, http.StatusCreated)
	admin2ID := uint64(out["id"].(float64))

	// admin2 登录后停用 admin1，只剩一个管理员。
	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "admin2", "password": "admin2-pass"}, "", nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	admin2 := out["token"].(string)

	code, _, _ = e.do(http.MethodPatch, "/api/v1/users/1", map[string]string{"status": "disabled"}, admin2, nil)
	if code != http.StatusOK {
		t.Fatalf("停用另一个管理员: %d", code)
	}
	// admin2 想把唯一启用的管理员降级 → 拒绝。
	code, raw, _ = e.do(http.MethodPatch, fmt.Sprintf("/api/v1/users/%d", admin2ID), map[string]string{"role": "user"}, admin2, nil)
	if code != http.StatusForbidden || e.errCode(raw) != "self_operation" {
		t.Fatalf("降级自己: %d %s", code, raw)
	}
	// 通过 admin1 的令牌已被停用而失效，验证停用即时生效。
	code, _, _ = e.do(http.MethodGet, "/api/v1/auth/me", nil, admin, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("停用管理员令牌仍可用: %d", code)
	}
}

func TestPaginationRegistrationSettingsAudit(t *testing.T) {
	e := newAPIEnv(t)
	admin := e.setupAdmin()

	// 分页：创建 25 个用户 + 1 个管理员。
	for i := 0; i < 25; i++ {
		code, raw, _ := e.do(http.MethodPost, "/api/v1/users", map[string]string{
			"username": fmt.Sprintf("user%02d", i), "password": "user-pass-1", "role": "user",
		}, admin, nil)
		if code != http.StatusCreated {
			t.Fatalf("创建用户 %d: %d %s", i, code, raw)
		}
	}
	code, raw, _ := e.do(http.MethodGet, "/api/v1/users?page=2&pageSize=10", nil, admin, nil)
	out := e.mustJSON(code, raw, http.StatusOK)
	items := out["items"].([]any)
	if len(items) != 10 || out["total"].(float64) != 26 || out["page"].(float64) != 2 {
		t.Fatalf("分页结果异常: %s", raw)
	}
	code, raw, _ = e.do(http.MethodGet, "/api/v1/users?pageSize=1000", nil, admin, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("pageSize 上限未生效: %d %s", code, raw)
	}
	code, raw, _ = e.do(http.MethodGet, "/api/v1/users?q=user0&status=active", nil, admin, nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	if out["total"].(float64) != 10 {
		t.Fatalf("过滤结果异常: %s", raw)
	}

	// 注册默认关闭。
	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/register", map[string]string{"username": "selfreg", "password": "selfreg-pass"}, "", nil)
	if code != http.StatusForbidden || e.errCode(raw) != "registration_closed" {
		t.Fatalf("默认注册: %d %s", code, raw)
	}

	// 设置：开启注册 + 调整 TTL。
	code, raw, _ = e.do(http.MethodPut, "/api/v1/settings", map[string]any{
		"siteName": "生产控制台", "allowRegistration": true, "sessionTTLHours": 12,
	}, admin, nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	if out["siteName"] != "生产控制台" || out["allowRegistration"] != true || out["sessionTTLHours"].(float64) != 12 {
		t.Fatalf("设置返回异常: %s", raw)
	}

	code, raw, _ = e.do(http.MethodPost, "/api/v1/auth/register", map[string]string{"username": "selfreg", "password": "selfreg-pass"}, "", nil)
	out = e.mustJSON(code, raw, http.StatusCreated)
	if out["user"].(map[string]any)["role"] != "user" {
		t.Fatalf("注册角色异常: %s", raw)
	}

	// 审计分页与过滤：本用例创建了 25 个用户，应有对应记录。
	code, raw, _ = e.do(http.MethodGet, "/api/v1/audit?page=1&pageSize=5&action=user_create", nil, admin, nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	if out["total"].(float64) < 25 {
		t.Fatalf("审计为空: %s", raw)
	}
	for _, it := range out["items"].([]any) {
		if it.(map[string]any)["action"] != "user_create" {
			t.Fatalf("审计过滤失效: %s", raw)
		}
	}
	code, raw, _ = e.do(http.MethodGet, "/api/v1/audit?userId=999", nil, admin, nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	if out["total"].(float64) != 0 {
		t.Fatalf("userId 过滤失效: %s", raw)
	}
}

func TestOverviewAndLegacyBootstrapWindow(t *testing.T) {
	e := newAPIEnv(t)

	// 初始化前：旧版 REST 放行（引导窗口）。
	code, _, _ := e.do(http.MethodGet, "/devices", nil, "", nil)
	if code != http.StatusOK {
		t.Fatalf("初始化前 /devices = %d", code)
	}

	admin := e.setupAdmin()
	code, raw, _ := e.do(http.MethodGet, "/api/v1/overview", nil, admin, nil)
	out := e.mustJSON(code, raw, http.StatusOK)
	if out["netId"].(float64) != 1 {
		t.Fatalf("overview = %s", raw)
	}

	// 旧版 REST 写入在登录后仍可用。
	code, raw, _ = e.do(http.MethodPut, "/relay-regions", map[string]any{
		"id": 3, "name": "home", "hosts": []string{"relay:443"},
	}, admin, nil)
	if code != http.StatusNoContent {
		t.Fatalf("写区域: %d %s", code, raw)
	}
	code, raw, _ = e.do(http.MethodGet, "/api/v1/overview", nil, admin, nil)
	out = e.mustJSON(code, raw, http.StatusOK)
	if out["relayRegions"].(float64) != 1 {
		t.Fatalf("overview 未统计区域: %s", raw)
	}
}

func TestAPIErrorsAreJSON(t *testing.T) {
	e := newAPIEnv(t)
	admin := e.setupAdmin()

	code, raw, hdr := e.do(http.MethodGet, "/api/v1/users?page=zero", nil, admin, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("非法分页: %d", code)
	}
	if !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
		t.Fatalf("错误响应不是 JSON: %q", hdr.Get("Content-Type"))
	}
	if e.errCode(raw) != "invalid_request" {
		t.Fatalf("错误码 = %s", raw)
	}
	if hdr.Get("X-Request-Id") == "" {
		t.Fatalf("缺少 X-Request-Id")
	}
}
