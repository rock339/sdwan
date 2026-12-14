package control

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"sdwan/internal/metrics"
	"sdwan/internal/proto"
	"sdwan/internal/store"
)

// NewAdminHandler 暴露最小管理接口：中继区域表的读写（demo 与运维使用）。
// 生产部署应置于内网/TLS 之后并加认证。
func NewAdminHandler(st store.Store, policy *PolicyStore, webRoot, token string) http.Handler {
	mux := http.NewServeMux()

	// 设备列表：控制台设备页使用。
	mux.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		netID, err := netQuery(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		devices, err := st.Devices(r.Context(), netID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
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
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, list)

		case http.MethodPut, http.MethodPost:
			var body store.RelayRegion
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if body.ID == 0 {
				http.Error(w, "id required", http.StatusBadRequest)
				return
			}
			if err := st.UpsertRelayRegion(r.Context(), body); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)

		default:
			w.Header().Set("Allow", "GET, PUT")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/acl", func(w http.ResponseWriter, r *http.Request) {
		netID, err := netQuery(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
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
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			policy.SetACL(body.NetID, body.Rules)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/dns", func(w http.ResponseWriter, r *http.Request) {
		netID, err := netQuery(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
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
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			policy.SetDNS(body.NetID, body.Records)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT")
			w.WriteHeader(http.StatusMethodNotAllowed)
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

	// 静态托管控制台；webRoot 为空时关闭。
	if webRoot != "" {
		mux.Handle("/", http.FileServer(http.Dir(webRoot)))
	}
	if token == "" {
		return mux
	}
	// 只保护 API；静态资源放行，保证控制台可加载后再填令牌。
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/devices", "/acl", "/dns", "/relay-regions":
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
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
