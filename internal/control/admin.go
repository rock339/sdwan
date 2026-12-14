package control

import (
	"encoding/json"
	"fmt"
	"net/http"

	"sdwan/internal/proto"
	"sdwan/internal/store"
)

// NewAdminHandler 暴露最小管理接口：中继区域表的读写（demo 与运维使用）。
// 生产部署应置于内网/TLS 之后并加认证。
func NewAdminHandler(st store.Store, policy *PolicyStore) http.Handler {
	mux := http.NewServeMux()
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
