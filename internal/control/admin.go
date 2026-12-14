package control

import (
	"encoding/json"
	"net/http"

	"sdwan/internal/store"
)

// NewAdminHandler 暴露最小管理接口：中继区域表的读写（demo 与运维使用）。
// 生产部署应置于内网/TLS 之后并加认证。
func NewAdminHandler(st store.Store) http.Handler {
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
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
