package applet

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) (*appServer, *Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := NewStore(dir, "192.168.5.1")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := fs.Sub(embeddedWeb, "web")
	if err != nil {
		t.Fatal(err)
	}
	sup := NewSupervisor(filepath.Join(dir, "missing-core"), filepath.Join(dir, "run"), store)
	// Supervisor is intentionally not started: status must still work and report core_present=false.
	return NewAppServer(store, sup, sub, "192.168.5.1", "br0"), store
}

func TestStatusAndStaticEndpoints(t *testing.T) {
	app, _ := newTestServer(t)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "script-src 'self'") {
		t.Fatalf("missing strict CSP header: %q", got)
	}
	var st StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("invalid status JSON: %v", err)
	}
	if st.Running || st.CorePresent {
		t.Fatalf("unexpected running/core state: %+v", st)
	}
	if st.LANCIDR != "192.168.5.0/24" || st.DevName != DefaultDevName {
		t.Fatalf("unexpected lan/dev fields: %+v", st)
	}
	if st.Settings.NetworkSecretSet || st.Settings.NetworkSecret != "" {
		t.Fatalf("secret must not be exposed: %+v", st.Settings)
	}

	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "EasyTier") {
		t.Fatalf("GET / unexpected: code=%d", rec.Code)
	}
	for _, path := range []string{"/app.js", "/style.css"} {
		rec = httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("GET %s = %d len=%d", path, rec.Code, rec.Body.Len())
		}
	}
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path should be 404, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("GET /api/health = %d", rec.Code)
	}
}

func TestSettingsPutValidationAndSecretHandling(t *testing.T) {
	app, store := newTestServer(t)

	valid := map[string]any{
		"instance_name":    "default",
		"hostname":         "zteplus-easytier",
		"network_name":     "home",
		"network_secret":   "topsecret",
		"ipv4":             "10.126.126.10/24",
		"mtu":              1380,
		"listeners":        []string{"udp://0.0.0.0:11010"},
		"peers":            []string{"udp://public.easytier.top:11010"},
		"proxy_cidrs":      []string{"192.168.5.0/24"},
		"exit_nodes":       []string{},
		"enable_exit_node": false,
		"private_mode":     true,
		"latency_first":    false,
		"disable_p2p":      false,
	}
	body, _ := json.Marshal(valid)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT valid settings = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"restart_requested":true`) {
		t.Fatalf("expected restart_requested: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "topsecret") {
		t.Fatalf("PUT response leaked secret: %s", rec.Body.String())
	}
	if got := store.Get(); got.NetworkSecret != "topsecret" || !got.PrivateMode {
		t.Fatalf("settings not stored: %+v", got)
	}

	// Blank secret on a later save must keep the stored secret.
	valid["network_secret"] = ""
	valid["hostname"] = "renamed"
	body, _ = json.Marshal(valid)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewReader(body))
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT blank secret = %d: %s", rec.Code, rec.Body.String())
	}
	if got := store.Get(); got.NetworkSecret != "topsecret" || got.Hostname != "renamed" {
		t.Fatalf("blank secret handling wrong: %+v", got)
	}

	// Invalid IPv4 must be rejected with a readable error and leave state untouched.
	valid["ipv4"] = "not-a-cidr"
	body, _ = json.Marshal(valid)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewReader(body))
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "error") {
		t.Fatalf("PUT invalid settings = %d: %s", rec.Code, rec.Body.String())
	}
	if got := store.Get(); got.IPv4 != "10.126.126.10/24" {
		t.Fatalf("invalid save must not change stored settings: %+v", got)
	}
}

func TestLogsRedactSecret(t *testing.T) {
	app, store := newTestServer(t)
	in := DefaultSettings()
	in.NetworkName = "home"
	in.NetworkSecret = "topsecret"
	in.IPv4 = "10.126.126.10/24"
	if _, err := store.Save(in); err != nil {
		t.Fatal(err)
	}
	sup := app.sup
	_, _ = sup.logs.Write([]byte("connecting with topsecret to network\n"))
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/logs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/logs = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "topsecret") || !strings.Contains(rec.Body.String(), "***") {
		t.Fatalf("logs were not redacted: %s", rec.Body.String())
	}
}
