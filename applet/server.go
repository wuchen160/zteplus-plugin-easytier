package applet

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"
)

const maxRequestBody = 128 << 10

// SettingsView hides the stored secret and reports whether one is set.
type SettingsView struct {
	Settings
	NetworkSecretSet bool `json:"network_secret_set"`
}

func viewOf(s Settings) SettingsView {
	masked := cloneSettings(s)
	masked.NetworkSecret = ""
	return SettingsView{Settings: masked, NetworkSecretSet: s.NetworkSecret != ""}
}

// StatusResponse is returned by GET /api/status and printed by --status.
type StatusResponse struct {
	Running     bool         `json:"running"`
	PID         int          `json:"pid,omitempty"`
	Restarts    int          `json:"restarts"`
	LastError   string       `json:"last_error"`
	CorePresent bool         `json:"core_present"`
	CoreVersion string       `json:"core_version,omitempty"`
	TUNPresent  bool         `json:"tun_present"`
	ConfigReady bool         `json:"config_ready"`
	LANIP       string       `json:"lan_ip"`
	LANCIDR     string       `json:"lan_cidr"`
	LANBridge   string       `json:"lan_bridge"`
	DevName     string       `json:"dev_name"`
	Settings    SettingsView `json:"settings"`
}

type appServer struct {
	store     *Store
	sup       *Supervisor
	webFS     fs.FS
	lanIP     string
	lanBridge string
	mux       *http.ServeMux
}

func NewAppServer(store *Store, sup *Supervisor, webFS fs.FS, lanIP, lanBridge string) *appServer {
	s := &appServer{
		store:     store,
		sup:       sup,
		webFS:     webFS,
		lanIP:     lanIP,
		lanBridge: lanBridge,
		mux:       http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *appServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Same CSP as the host: no inline scripts or inline event handlers.
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'")
	s.mux.ServeHTTP(w, r)
}

func (s *appServer) routes() {
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("GET /api/settings", s.handleSettingsGet)
	s.mux.HandleFunc("PUT /api/settings", s.handleSettingsPut)
	s.mux.HandleFunc("POST /api/restart", s.handleRestart)
	s.mux.HandleFunc("GET /api/logs", s.handleLogs)
	s.mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	s.mux.HandleFunc("GET /", s.handleStatic("index.html", "text/html; charset=utf-8"))
	s.mux.HandleFunc("GET /index.html", s.handleStatic("index.html", "text/html; charset=utf-8"))
	s.mux.HandleFunc("GET /app.js", s.handleStatic("app.js", "application/javascript; charset=utf-8"))
	s.mux.HandleFunc("GET /style.css", s.handleStatic("style.css", "text/css; charset=utf-8"))
}

func (s *appServer) handleStatic(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if name == "index.html" && r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		data, err := fs.ReadFile(s.webFS, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return errors.New("请求 JSON 格式无效")
	}
	return nil
}

func (s *appServer) buildStatus() StatusResponse {
	cfg := s.store.Get()
	snap := s.sup.Snapshot()
	return StatusResponse{
		Running:     snap.Running,
		PID:         snap.PID,
		Restarts:    snap.Restarts,
		LastError:   redactSecret(snap.LastError, cfg.NetworkSecret),
		CorePresent: snap.CorePresent,
		CoreVersion: snap.CoreVersion,
		TUNPresent:  snap.TUNPresent,
		ConfigReady: snap.ConfigReady,
		LANIP:       s.lanIP,
		LANCIDR:     s.store.LANCIDR(),
		LANBridge:   s.lanBridge,
		DevName:     DefaultDevName,
		Settings:    viewOf(cfg),
	}
}

func (s *appServer) handleStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.buildStatus())
}

func (s *appServer) handleSettingsGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": viewOf(s.store.Get()),
		"lan_ip":   s.lanIP,
		"lan_cidr": s.store.LANCIDR(),
	})
}

func (s *appServer) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	var req Settings
	if err := readJSONBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	saved, err := s.store.Save(req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.sup.RequestRestart()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":          viewOf(saved),
		"restart_requested": true,
	})
}

func (s *appServer) handleRestart(w http.ResponseWriter, _ *http.Request) {
	s.sup.RequestRestart()
	writeJSON(w, http.StatusOK, s.buildStatus())
}

func (s *appServer) handleLogs(w http.ResponseWriter, _ *http.Request) {
	raw := redactSecret(s.sup.Logs(), s.store.Get().NetworkSecret)
	lines := []string{}
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": raw, "lines": lines})
}

func redactSecret(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "***")
}
