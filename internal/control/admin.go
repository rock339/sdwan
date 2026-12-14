package control

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sdwan/internal/mail"
	"sdwan/internal/metrics"
	"sdwan/internal/proto"
	"sdwan/internal/store"
)

// AdminOptions 是管理面（REST + 控制台）的装配参数。
type AdminOptions struct {
	Store  store.Store
	Policy *PolicyStore
	// WebRoot 非空时优先使用磁盘目录（开发态）；否则回退到 Static 嵌入式资源。
	WebRoot string
	// Static 是编译进二进制的 Web 资源（见 web/embed.go）。
	Static fs.FS
	// LegacyToken 兼容旧部署的服务令牌（同时具备管理员权限）。
	LegacyToken string
	// SecureLegacy 为 true 时，旧版 REST 在系统初始化后要求登录；
	// 为 false 时保持历史行为（空令牌即放行），仅用于兼容既有调用方。
	SecureLegacy bool
	// Mailer 是密码找回的邮件发送器；为空时使用日志发送器。
	Mailer mail.Sender
	// Now 仅用于测试注入时钟；为空时使用 time.Now。
	Now func() time.Time
}

// NewAdminHandler 保持历史签名：不强制登录、不挂载 API v1。
// 新部署请使用 NewAdminHandlerWithOptions 并打开 SecureLegacy。
func NewAdminHandler(st store.Store, policy *PolicyStore, webRoot, token string) http.Handler {
	return NewAdminHandlerWithOptions(AdminOptions{
		Store:       st,
		Policy:      policy,
		WebRoot:     webRoot,
		LegacyToken: token,
	})
}

// NewAdminHandlerWithOptions 组装管理面：API v1 + 旧版 REST + Web 控制台。
func NewAdminHandlerWithOptions(o AdminOptions) http.Handler {
	if o.Policy == nil {
		o.Policy = NewPolicyStore()
	}
	legacy := newLegacyMux(o)

	root := http.NewServeMux()
	acct, _ := o.Store.(store.Accounts)
	var apiHandler *api
	if acct != nil {
		mailer := o.Mailer
		if mailer == nil {
			mailer = mail.LogSender{}
		}
		apiHandler = newAPI(acct, o.Store, o.Policy, o.LegacyToken, mailer, o.Now)
		// 更长的路径优先匹配，因此 /api/v1/* 不会落到控制台静态资源。
		root.Handle("/api/v1/", apiHandler.routes())
	}
	root.Handle("/", legacyGate(legacy, apiHandler, o))
	return root
}

// legacyUserKey 保存旧版 REST 已认证用户，供审计使用。
type legacyUserKey struct{}

func withLegacyUser(r *http.Request, u store.User) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), legacyUserKey{}, u))
}

func legacyUser(r *http.Request) store.User {
	if u, ok := r.Context().Value(legacyUserKey{}).(store.User); ok {
		return u
	}
	return store.User{}
}

// auditLegacy 记录旧版 REST 的写操作；acct 为空时跳过（单元测试的假存储）。
func auditLegacy(r *http.Request, acct store.Accounts, action, target, detail string) {
	if acct == nil {
		return
	}
	u := legacyUser(r)
	_ = acct.AppendAudit(r.Context(), store.AuditEntry{
		At: time.Now().Unix(), UserID: u.ID, Username: u.Username,
		Action: action, Target: target, Detail: detail, IP: clientIP(r), Result: "ok",
	})
}

// legacyGate 保护旧版 REST：
//   - SecureLegacy=false：沿用历史行为（仅当令牌非空时校验 4 个路径）；
//   - SecureLegacy=true：初始化完成后必须带会话令牌或服务令牌。
func legacyGate(next http.Handler, a *api, o AdminOptions) http.Handler {
	if !o.SecureLegacy {
		if o.LegacyToken == "" {
			return next
		}
		return tokenOnly(next, o.LegacyToken)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !protectedLegacyPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if o.LegacyToken != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(o.LegacyToken)) == 1 {
				next.ServeHTTP(w, withLegacyUser(r, store.User{Username: "admin-token", Role: store.RoleAdmin, Status: store.StatusActive}))
				return
			}
		}
		if a == nil {
			if o.LegacyToken == "" {
				next.ServeHTTP(w, r)
				return
			}
			writeAPIError(w, r, http.StatusUnauthorized, "unauthorized", "未登录或令牌无效")
			return
		}
		// 首次初始化前放行，供控制台完成引导（此时还没有任何账户）。
		if n, err := a.acct.CountUsers(r.Context()); err == nil && n == 0 {
			next.ServeHTTP(w, withLegacyUser(r, store.User{Username: "bootstrap", Role: store.RoleAdmin, Status: store.StatusActive}))
			return
		}
		info, err := a.authenticate(r)
		if err != nil {
			a.writeError(w, r, http.StatusUnauthorized, "unauthorized", "未登录或会话已失效")
			return
		}
		// 旧版写接口（ACL/DNS/区域）在初始化后仅管理员可调用。
		if r.Method != http.MethodGet && info.User.Role != store.RoleAdmin {
			a.writeError(w, r, http.StatusForbidden, "forbidden", "需要管理员权限")
			return
		}
		next.ServeHTTP(w, withLegacyUser(r, info.User))
	})
}

func protectedLegacyPath(p string) bool {
	switch p {
	case "/devices", "/acl", "/dns", "/relay-regions":
		return true
	}
	return false
}

// tokenOnly 是历史行为：只校验 4 个 API 路径的 Bearer 令牌。
func tokenOnly(next http.Handler, token string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if protectedLegacyPath(r.URL.Path) {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				writeAPIError(w, r, http.StatusUnauthorized, "unauthorized", "未登录或令牌无效")
				return
			}
			next.ServeHTTP(w, withLegacyUser(r, store.User{Username: "admin-token", Role: store.RoleAdmin, Status: store.StatusActive}))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// newLegacyMux 构建旧版 REST 与静态资源。
func newLegacyMux(o AdminOptions) *http.ServeMux {
	st, policy := o.Store, o.Policy
	acct, _ := o.Store.(store.Accounts)
	mux := http.NewServeMux()

	// 设备列表：控制台设备页使用。
	mux.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeAPIError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET")
			return
		}
		netID, err := netQuery(r)
		if err != nil {
			writeAPIError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		devices, err := st.Devices(r.Context(), netID)
		if err != nil {
			writeAPIError(w, r, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		type item struct {
			ID         uint64   `json:"id"`
			Key        string   `json:"key"`
			Addrs      []string `json:"addrs"`
			Online     bool     `json:"online"`
			PathKind   uint8    `json:"pathKind"`
			PathRTTms  uint32   `json:"pathRttMs"`
			PathReason string   `json:"pathReason"`
		}
		out := make([]item, 0, len(devices))
		for _, d := range devices {
			addrs := []string{}
			for _, a := range []string{d.Addr4, d.Addr6} {
				if a != "" {
					addrs = append(addrs, a)
				}
			}
			ps := policy.PathStatus(netID, d.Key)
			out = append(out, item{d.ID, hex.EncodeToString(d.Key[:4]), addrs, d.Online, ps.Kind, ps.RTTms, ps.Reason})
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("/relay-regions", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := st.RelayRegions(r.Context())
			if err != nil {
				writeAPIError(w, r, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			writeJSON(w, list)

		case http.MethodPut, http.MethodPost:
			var body store.RelayRegion
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
				writeAPIError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			if body.ID == 0 {
				writeAPIError(w, r, http.StatusBadRequest, "invalid_request", "id required")
				return
			}
			if err := st.UpsertRelayRegion(r.Context(), body); err != nil {
				writeAPIError(w, r, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			auditLegacy(r, acct, "relay_region_update", fmt.Sprintf("region:%d", body.ID),
				fmt.Sprintf("hosts=%d", len(body.Hosts)))
			w.WriteHeader(http.StatusNoContent)

		default:
			w.Header().Set("Allow", "GET, PUT")
			writeAPIError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET/PUT")
		}
	})

	mux.HandleFunc("/acl", func(w http.ResponseWriter, r *http.Request) {
		netID, err := netQuery(r)
		if err != nil {
			writeAPIError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		switch r.Method {
		case http.MethodGet:
			rules, version := policy.Rules(netID)
			writeJSON(w, map[string]any{"netId": netID, "version": version, "rules": rules})
		case http.MethodPut, http.MethodPost:
			var body struct {
				NetID uint32             `json:"netId"`
				Rules []proto.FilterRule `json:"rules"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
				writeAPIError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			policy.SetACL(body.NetID, body.Rules)
			auditLegacy(r, acct, "acl_update", fmt.Sprintf("net:%d", body.NetID),
				fmt.Sprintf("rules=%d", len(body.Rules)))
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT")
			writeAPIError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET/PUT")
		}
	})

	mux.HandleFunc("/dns", func(w http.ResponseWriter, r *http.Request) {
		netID, err := netQuery(r)
		if err != nil {
			writeAPIError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, map[string]any{"netId": netID, "records": policy.DNSRecords(netID)})
		case http.MethodPut, http.MethodPost:
			var body struct {
				NetID   uint32            `json:"netId"`
				Records []proto.DNSRecord `json:"records"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
				writeAPIError(w, r, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			policy.SetDNS(body.NetID, body.Records)
			auditLegacy(r, acct, "dns_update", fmt.Sprintf("net:%d", body.NetID),
				fmt.Sprintf("records=%d", len(body.Records)))
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT")
			writeAPIError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET/PUT")
		}
	})

	// Prometheus 指标（无鉴权，便于抓取；仅暴露聚合计数）。
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		netID, _ := netQuery(r)
		samples := map[string]float64{}
		if devices, err := st.Devices(r.Context(), netID); err == nil {
			online := 0
			for _, d := range devices {
				if d.Online {
					online++
				}
			}
			samples["sdwan_devices_total"] = float64(len(devices))
			samples["sdwan_devices_online"] = float64(online)
		}
		if regions, err := st.RelayRegions(r.Context()); err == nil {
			samples["sdwan_relay_regions"] = float64(len(regions))
		}
		rules, _ := policy.Rules(netID)
		samples["sdwan_acl_rules"] = float64(len(rules))
		samples["sdwan_dns_records"] = float64(len(policy.DNSRecords(netID)))
		for kind, n := range policy.PathKinds(netID) {
			samples[fmt.Sprintf("sdwan_paths_kind_%d", kind)] = float64(n)
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		metrics.Write(w, samples)
	})

	// 静态托管控制台：磁盘目录优先，其次嵌入式资源。
	if o.WebRoot != "" {
		mux.Handle("/", http.FileServer(http.Dir(o.WebRoot)))
	} else if o.Static != nil {
		mux.Handle("/", http.FileServerFS(o.Static))
	}
	return mux
}

// netQuery 从 ?net= 读取网络 ID，默认 1。
func netQuery(r *http.Request) (uint32, error) {
	raw := r.URL.Query().Get("net")
	if raw == "" {
		return 1, nil
	}
	id, err := strconv.ParseUint(raw, 10, 32)
	return uint32(id), err
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
