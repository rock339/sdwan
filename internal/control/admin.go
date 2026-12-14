package control

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"

	"sdwan/internal/proto"
	"sdwan/internal/store"
)

// NewAdminHandler 暴露最小管理接口：中继区域表的读写（demo 与运维使用）。
// 生产部署应置于内网/TLS 之后并加认证。
func NewAdminHandler(st store.Store, policy *PolicyStore, webRoot string) http.Handler {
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
			ID     uint64   `json:"id"`
			Key    string   `json:"key"`
			Addrs  []string `json:"addrs"`
			Online bool     `json:"online"`
		}
		out := make([]item, 0, len(devices))
		for _, d := range devices {
			addrs := []string{}
			for _, a := range []string{d.Addr4, d.Addr6} {
				if a != "" {
					addrs = append(addrs, a)
				}
			}
			out = append(out, item{d.ID, hex.EncodeToString(d.Key[:4]), addrs, d.Online})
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

	// 静态托管控制台；webRoot 为空时关闭。
	if webRoot != "" {
		mux.Handle("/", http.FileServer(http.Dir(webRoot)))
	}
	return mux
}

// netQuery 从 ?net= 读取网络 ID，默认 1。
func netQuery(r *http.Request) (uint32, error) {
	raw := r.URL.Query().Get("net")
	if raw == "" {
		return 1, nil
	}
	var id uint32
	if _, err := fmt.Sscanf(raw, "%d", &id); err != nil {
		return 0, err
	}
	return id, nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
