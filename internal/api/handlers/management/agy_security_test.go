package management

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func setupAgyTestRouter(t *testing.T, h *Handler) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v0/management/agy-security/overview", h.GetAgySecurityOverview)
	r.PUT("/v0/management/agy-security/binding", h.PutAgySecurityBinding)
	r.POST("/v0/management/agy-security/auto-assign", h.PostAgySecurityAutoAssign)
	r.POST("/v0/management/agy-security/probe", h.PostAgySecurityProbe)
	r.PUT("/v0/management/agy-security/settings", h.PutAgySecuritySettings)
	return r
}

func writeAgyTestMuxAndMap(t *testing.T, dir string) (string, string) {
	t.Helper()
	muxPath := filepath.Join(dir, "mux.json")
	muxJSON := `{
  "inbounds": [
    {"type": "http", "tag": "in-2401", "listen": "127.0.0.1", "listen_port": 2401},
    {"type": "http", "tag": "in-2402", "listen": "127.0.0.1", "listen_port": 2402},
    {"type": "http", "tag": "in-2403", "listen": "127.0.0.1", "listen_port": 2403}
  ],
  "outbounds": [
    {"tag": "sg-1", "server": "52.74.1.10"},
    {"tag": "sg-2", "server": "52.74.2.20"},
    {"tag": "jp-1", "server": "54.238.3.30"}
  ],
  "route": {
    "rules": [
      {"inbound": "in-2401", "outbound": "sg-1"},
      {"inbound": "in-2402", "outbound": "sg-2"},
      {"inbound": "in-2403", "outbound": "jp-1"}
    ]
  }
}`
	if err := os.WriteFile(muxPath, []byte(muxJSON), 0o600); err != nil {
		t.Fatalf("write mux config: %v", err)
	}
	mapPath := filepath.Join(dir, "agy-account-proxies.conf")
	t.Setenv("AGY_PROXY_MUX_CONFIG", muxPath)
	t.Setenv("AGY_PROXY_MAP_FILE", mapPath)
	return muxPath, mapPath
}

func TestAgySecurityOverviewAndConflictDetection(t *testing.T) {
	dir := t.TempDir()
	_, mapPath := writeAgyTestMuxAndMap(t, dir)

	home1 := filepath.Join(dir, "homes", "acc1")
	if err := syncAgyHomeSandboxSettings(home1, true); err != nil {
		t.Fatalf("sync sandbox: %v", err)
	}
	home2 := filepath.Join(dir, "homes", "acc2")
	_ = os.MkdirAll(home2, 0o700)

	if err := upsertAgyProxyMapEntry(mapPath, AgyProxyMapEntry{
		AccountKey: "acc1",
		ProxyURL:   "http://127.0.0.1:2401",
		ExitIP:     "52.74.1.10",
		NodeTag:    "sg-1",
	}); err != nil {
		t.Fatalf("upsert map: %v", err)
	}

	manager := coreauth.NewManager(nil, nil, nil)
	_, err := manager.Register(context.Background(), &coreauth.Auth{
		ID:       "agy-acc1.json",
		FileName: "agy-acc1.json",
		Provider: "agy",
		ProxyURL: "http://127.0.0.1:2401",
		Metadata: map[string]any{
			"type":  "agy",
			"email": "acc1@gmail.com",
			"home":  home1,
		},
	})
	if err != nil {
		t.Fatalf("register acc1: %v", err)
	}
	_, err = manager.Register(context.Background(), &coreauth.Auth{
		ID:       "agy-acc2.json",
		FileName: "agy-acc2.json",
		Provider: "agy",
		ProxyURL: "http://127.0.0.1:2401",
		Metadata: map[string]any{
			"type":  "agy",
			"email": "acc2@gmail.com",
			"home":  home2,
		},
	})
	if err != nil {
		t.Fatalf("register acc2: %v", err)
	}

	h := NewHandler(&config.Config{}, "", manager)
	r := setupAgyTestRouter(t, h)

	req := httptest.NewRequest(http.MethodGet, "/v0/management/agy-security/overview", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp AgySecurityOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if resp.Summary.TotalSlotCount != 3 {
		t.Fatalf("expected 3 proxy slots, got %d", resp.Summary.TotalSlotCount)
	}
	if resp.Summary.TotalAccounts != 2 || resp.Summary.ActiveAccounts != 2 {
		t.Fatalf("unexpected account summary: %+v", resp.Summary)
	}
	if resp.Summary.ConflictCount != 2 {
		t.Fatalf("expected ConflictCount=2 for shared proxy, got %d", resp.Summary.ConflictCount)
	}
	if resp.Summary.SandboxHardenedCount != 1 {
		t.Fatalf("expected SandboxHardenedCount=1, got %d", resp.Summary.SandboxHardenedCount)
	}
}

func TestAgySecurityBindingAndAutoAssign(t *testing.T) {
	dir := t.TempDir()
	_, mapPath := writeAgyTestMuxAndMap(t, dir)

	manager := coreauth.NewManager(nil, nil, nil)
	for _, item := range []struct {
		name     string
		home     string
		proxy    string
		disabled bool
	}{
		{"agy-acc1.json", filepath.Join(dir, "h", "acc1"), "http://127.0.0.1:2401", false},
		{"agy-acc2.json", filepath.Join(dir, "h", "acc2"), "http://127.0.0.1:2401", false},
		{"agy-ultra.json", filepath.Join(dir, "h", "ultra"), "", true},
	} {
		status := coreauth.StatusActive
		if item.disabled {
			status = coreauth.StatusDisabled
		}
		if _, err := manager.Register(context.Background(), &coreauth.Auth{
			ID:       item.name,
			FileName: item.name,
			Provider: "agy",
			Disabled: item.disabled,
			Status:   status,
			ProxyURL: item.proxy,
			Metadata: map[string]any{
				"type":     "agy",
				"email":    item.name + "@gmail.com",
				"home":     item.home,
				"disabled": item.disabled,
			},
		}); err != nil {
			t.Fatalf("register %s: %v", item.name, err)
		}
	}

	h := NewHandler(&config.Config{}, "", manager)
	r := setupAgyTestRouter(t, h)

	// Auto-assign should resolve acc2 conflict & assign ultra without enabling ultra.
	req := httptest.NewRequest(http.MethodPost, "/v0/management/agy-security/auto-assign", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("auto-assign failed %d: %s", w.Code, w.Body.String())
	}

	mapEntries, err := readAgyProxyMap(mapPath)
	if err != nil {
		t.Fatalf("read proxy map: %v", err)
	}
	if len(mapEntries) < 2 {
		t.Fatalf("expected map entries written, got %+v", mapEntries)
	}
	acc1, _ := manager.GetByID("agy-acc1.json")
	acc2, _ := manager.GetByID("agy-acc2.json")
	ultra, _ := manager.GetByID("agy-ultra.json")
	if acc1.ProxyURL == acc2.ProxyURL || acc2.ProxyURL == "" {
		t.Fatalf("expected unique proxies after auto-assign, got acc1=%q acc2=%q", acc1.ProxyURL, acc2.ProxyURL)
	}
	if !ultra.Disabled {
		t.Fatalf("ultra must remain disabled after auto-assign")
	}

	// Explicit binding update
	bindBody := `{"name":"agy-acc2.json","proxy_url":"http://127.0.0.1:2403"}`
	reqBind := httptest.NewRequest(http.MethodPut, "/v0/management/agy-security/binding", strings.NewReader(bindBody))
	reqBind.Header.Set("Content-Type", "application/json")
	wBind := httptest.NewRecorder()
	r.ServeHTTP(wBind, reqBind)
	if wBind.Code != http.StatusOK {
		t.Fatalf("binding failed %d: %s", wBind.Code, wBind.Body.String())
	}
	acc2Updated, _ := manager.GetByID("agy-acc2.json")
	if acc2Updated.ProxyURL != "http://127.0.0.1:2403" {
		t.Fatalf("expected acc2 proxy updated to 2403, got %q", acc2Updated.ProxyURL)
	}
	mapEntries, _ = readAgyProxyMap(mapPath)
	if mapEntries["acc2"].ExitIP != "54.238.3.30" || mapEntries["acc2"].NodeTag != "jp-1" {
		t.Fatalf("expected enriched map entry from mux config, got %+v", mapEntries["acc2"])
	}

	// Verify symlink preservation during atomic map write
	realTarget := filepath.Join(dir, "real-proxies.conf")
	linkPath := filepath.Join(dir, "link-proxies.conf")
	if err := os.WriteFile(realTarget, []byte("# initial\n"), 0o644); err != nil {
		t.Fatalf("write real target: %v", err)
	}
	if err := os.Symlink(realTarget, linkPath); err != nil {
		t.Fatalf("create symlink: %v", err)
	}
	if err := upsertAgyProxyMapEntry(linkPath, AgyProxyMapEntry{
		AccountKey: "acc-link",
		ProxyURL:   "http://127.0.0.1:2401",
		ExitIP:     "52.74.1.10",
		NodeTag:    "sg-1",
	}); err != nil {
		t.Fatalf("upsert via symlink: %v", err)
	}
	if fi, errStat := os.Lstat(linkPath); errStat != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected %s to remain a symlink, got err=%v mode=%v", linkPath, errStat, fi)
	}
}

func TestAgySecurityProbeSmartModelAndAutoDisableToS(t *testing.T) {
	dir := t.TempDir()
	writeAgyTestMuxAndMap(t, dir)

	manager := coreauth.NewManager(nil, nil, nil)
	_, err := manager.Register(context.Background(), &coreauth.Auth{
		ID:       "agy-trial.json",
		FileName: "agy-trial.json",
		Provider: "agy",
		ProxyURL: "http://127.0.0.1:2401",
		Metadata: map[string]any{
			"type":  "agy",
			"email": "trial@gmail.com",
			"home":  filepath.Join(dir, "h", "trial"),
		},
	})
	if err != nil {
		t.Fatalf("register trial: %v", err)
	}
	_, err = manager.Register(context.Background(), &coreauth.Auth{
		ID:       "agy-banned.json",
		FileName: "agy-banned.json",
		Provider: "agy",
		ProxyURL: "http://127.0.0.1:2402",
		Metadata: map[string]any{
			"type":  "agy",
			"email": "banned@gmail.com",
			"home":  filepath.Join(dir, "h", "banned"),
		},
	})
	if err != nil {
		t.Fatalf("register banned: %v", err)
	}

	origRunner := agyProbeCommandRunner
	t.Cleanup(func() { agyProbeCommandRunner = origRunner })
	agyProbeCommandRunner = func(ctx context.Context, binaryPath string, args []string, env []string) (string, error) {
		isTrial := false
		for _, kv := range env {
			if strings.Contains(kv, "trial") {
				isTrial = true
			}
		}
		if len(args) > 0 && args[0] == "models" {
			if isTrial {
				return "gemini-4-hydrogen-low\ngemini-4-hydrogen-xhigh\n", nil
			}
			return "gemini-4-carbon-low\n", nil
		}
		if isTrial {
			return `{"response":"OK"}`, nil
		}
		return "This service has been disabled in this account for violation of Terms of Service", errors.New("exit status 1")
	}

	h := NewHandler(&config.Config{}, "", manager)
	r := setupAgyTestRouter(t, h)

	body := `{"auto_disable_tos":true}`
	req := httptest.NewRequest(http.MethodPost, "/v0/management/agy-security/probe", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("probe failed %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Total      int                     `json:"total"`
		AliveCount int                     `json:"alive_count"`
		ToSCount   int                     `json:"tos_count"`
		Results    []AgyProbeAccountResult `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode probe: %v", err)
	}
	if resp.Total != 2 || resp.AliveCount != 1 || resp.ToSCount != 1 {
		t.Fatalf("unexpected probe summary: %+v", resp)
	}

	var trialModel string
	for _, res := range resp.Results {
		if res.AccountKey == "trial" {
			trialModel = res.Model
		}
	}
	if trialModel != "gemini-4-hydrogen-low" {
		t.Fatalf("expected trial smart model gemini-4-hydrogen-low, got %q", trialModel)
	}
	banned, _ := manager.GetByID("agy-banned.json")
	if !banned.Disabled {
		t.Fatalf("expected banned account to be auto-disabled")
	}
}

func TestAgySecuritySettingsUpdateAndSandboxSync(t *testing.T) {
	dir := t.TempDir()
	writeAgyTestMuxAndMap(t, dir)

	cfgPath := filepath.Join(dir, "config.yaml")
	initialYAML := "routing:\n  strategy: fill-first\n"
	if err := os.WriteFile(cfgPath, []byte(initialYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	home1 := filepath.Join(dir, "h", "acc1")
	_ = os.MkdirAll(home1, 0o700)
	manager := coreauth.NewManager(nil, nil, nil)
	_, err = manager.Register(context.Background(), &coreauth.Auth{
		ID:       "agy-acc1.json",
		FileName: "agy-acc1.json",
		Provider: "agy",
		Metadata: map[string]any{
			"type": "agy",
			"home": home1,
		},
	})
	if err != nil {
		t.Fatalf("register acc1: %v", err)
	}

	h := NewHandler(cfg, cfgPath, manager)
	r := setupAgyTestRouter(t, h)

	payload := `{
  "routing_strategy": "round-robin",
  "max_retry_credentials": 3,
  "mode": "acp",
  "acp_max_workers": 4,
  "limits_refresh_interval": "15m",
  "auto_disable_tos": true,
  "enforce_limits": true,
  "model_api_max_retries": 0,
  "sandbox": true,
  "dangerously_skip_permissions": false,
  "sync_home_sandbox": true
}`
	req := httptest.NewRequest(http.MethodPut, "/v0/management/agy-security/settings", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("settings update failed %d: %s", w.Code, w.Body.String())
	}
	if !readAgyHomeSandboxEnabled(home1) {
		t.Fatalf("expected home1 sandbox settings.json to be enabled")
	}

	reloaded, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if reloaded.Routing.Strategy != "round-robin" || reloaded.MaxRetryCredentials != 3 {
		t.Fatalf("expected updated routing/retries, got strategy=%q retries=%d", reloaded.Routing.Strategy, reloaded.MaxRetryCredentials)
	}
}
