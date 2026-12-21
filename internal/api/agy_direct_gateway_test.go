package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
)

func setupAgyDirectTestServer(t *testing.T, validSK string) (*Server, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	tmpDir := t.TempDir()
	authDir := filepath.Join(tmpDir, "auths")
	home1 := filepath.Join(tmpDir, "home1")
	if err := os.MkdirAll(authDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tokDir := filepath.Join(home1, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(tokDir, 0o755); err != nil {
		t.Fatal(err)
	}

	authMeta := map[string]any{
		"disabled":  false,
		"email":     "real-secret@gmail.com",
		"home":      home1,
		"label":     "agy-test-1",
		"plan_type": "pro",
		"proxy_url": "direct",
		"type":      "agy",
	}
	rawMeta, _ := json.Marshal(authMeta)
	if err := os.WriteFile(filepath.Join(authDir, "agy-test-1.json"), rawMeta, 0o600); err != nil {
		t.Fatal(err)
	}

	tokPayload := map[string]any{
		"token": map[string]any{
			"access_token":  "ya29.real-secret-access-token",
			"refresh_token": "1//real-secret-refresh-token",
			"expiry":        time.Now().Add(1 * time.Hour).Format(time.RFC3339),
		},
	}
	rawTok, _ := json.Marshal(tokPayload)
	if err := os.WriteFile(filepath.Join(tokDir, "antigravity-oauth-token-unified"), rawTok, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		AuthDir: authDir,
	}
	cfg.APIKeys = []string{validSK}

	am := sdkaccess.NewManager()
	srv := &Server{
		cfg:           cfg,
		accessManager: am,
	}
	srv.applyAccessConfig(nil, cfg)

	eng := gin.New()
	eng.Use(srv.agyDirectTransparentMiddleware())
	eng.POST("/agy-sync/login", srv.handleAgySyncLogin)
	eng.GET("/agy-sync/status", srv.handleAgySyncStatus)
	eng.GET("/agy-sync/health", srv.handleAgySyncHealth)
	return srv, eng
}

func TestAgyDirectGatewayLoginRefreshUserinfoAndRedaction(t *testing.T) {
	const sk = "sk-test-direct-123456"
	_, eng := setupAgyDirectTestServer(t, sk)

	// 1. Unauthorized sk must fail
	badReq := httptest.NewRequest(http.MethodPost, "/agy-sync/login", strings.NewReader(`{"sk":"sk-wrong"}`))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	eng.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong sk, got %d", badRec.Code)
	}

	// 2. Valid sk login returns virtual profile and never leaks real Gmail/token
	loginReq := httptest.NewRequest(http.MethodPost, "/agy-sync/login", bytes.NewBufferString(`{"sk":"`+sk+`"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	eng.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on login, got %d: %s", loginRec.Code, loginRec.Body.String())
	}
	bodyStr := loginRec.Body.String()
	if strings.Contains(bodyStr, "real-secret@gmail.com") || strings.Contains(bodyStr, "ya29.real-secret") || strings.Contains(bodyStr, "1//real-secret") {
		t.Fatalf("login response leaked server account credential: %s", bodyStr)
	}

	var loginResp struct {
		Status         string `json:"status"`
		VirtualProfile struct {
			Email        string `json:"email"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		} `json:"virtual_profile"`
		Pool struct {
			Total   int `json:"total"`
			Healthy int `json:"healthy"`
		} `json:"pool"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginResp); err != nil {
		t.Fatal(err)
	}
	if loginResp.VirtualProfile.AccessToken != sk || !strings.HasPrefix(loginResp.VirtualProfile.RefreshToken, "srv_managed_") {
		t.Fatalf("unexpected virtual profile: %+v", loginResp.VirtualProfile)
	}
	if loginResp.Pool.Total != 1 || loginResp.Pool.Healthy != 1 {
		t.Fatalf("expected 1/1 healthy pool slot, got %+v", loginResp.Pool)
	}

	// 3. Managed refresh_token on oauth2.googleapis.com returns renewed sk
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", loginResp.VirtualProfile.RefreshToken)
	refReq := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(form.Encode()))
	refReq.Header.Set("X-Original-Host", "oauth2.googleapis.com")
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refRec := httptest.NewRecorder()
	eng.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on managed refresh, got %d: %s", refRec.Code, refRec.Body.String())
	}
	if !strings.Contains(refRec.Body.String(), sk) {
		t.Fatalf("expected sk in refresh response, got %s", refRec.Body.String())
	}
	if !strings.Contains(refRec.Body.String(), `"id_token"`) || !strings.Contains(refRec.Body.String(), `"refresh_token"`) {
		t.Fatalf("expected id_token and refresh_token in refresh response, got %s", refRec.Body.String())
	}

	// 4. Userinfo on openidconnect.googleapis.com returns virtual email
	uiReq := httptest.NewRequest(http.MethodGet, "/v1/userinfo", nil)
	uiReq.Header.Set("X-Original-Host", "openidconnect.googleapis.com")
	uiReq.Header.Set("Authorization", "Bearer "+sk)
	uiRec := httptest.NewRecorder()
	eng.ServeHTTP(uiRec, uiReq)
	if uiRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on userinfo, got %d", uiRec.Code)
	}
	if strings.Contains(uiRec.Body.String(), "real-secret@gmail.com") || !strings.Contains(uiRec.Body.String(), agyDirectVirtualEmail) {
		t.Fatalf("unexpected userinfo body: %s", uiRec.Body.String())
	}

	// 5. Telemetry hosts return silent 200 {}
	telReq := httptest.NewRequest(http.MethodPost, "/v1/log", strings.NewReader(`{}`))
	telReq.Header.Set("X-Agy-Target-Host", "play.googleapis.com")
	telReq.Header.Set("X-Original-Host", "agy-sync.local")
	telRec := httptest.NewRecorder()
	eng.ServeHTTP(telRec, telReq)
	if telRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on telemetry host, got %d", telRec.Code)
	}
}

func TestAgyDirectFailClosedChecks(t *testing.T) {
	srvNoAuth := &Server{}
	if srvNoAuth.validateAgyDirectSK(httptest.NewRequest(http.MethodGet, "/", nil).Context(), "sk-any") {
		t.Fatalf("expected fail-closed false when accessManager is nil")
	}

	gw := newAgyDirectGateway()
	if _, err := gw.httpClientForProxy("not-a-valid-proxy"); err == nil {
		t.Fatalf("expected error for invalid proxy_url to prevent direct egress")
	}
	if client, err := gw.httpClientForProxy("direct"); err != nil || client == nil {
		t.Fatalf("expected direct proxy_url to succeed, got client=%v err=%v", client, err)
	}
}

func TestAgyDirectSlotReloadAndCooldownReset(t *testing.T) {
	const sk = "sk-test-slot-ctrl"
	srv, eng := setupAgyDirectTestServer(t, sk)
	eng.POST("/agy-sync/slots/reload", srv.handleAgySyncReloadSlots)
	eng.POST("/agy-sync/slots/reset-cooldown", srv.handleAgySyncResetCooldown)

	// Proxied caller without SK must be rejected even if RemoteAddr is loopback.
	badReq := httptest.NewRequest(http.MethodPost, "/agy-sync/slots/reload", nil)
	badReq.RemoteAddr = "127.0.0.1:54321"
	badReq.Header.Set("X-Real-IP", "203.0.113.10")
	badRec := httptest.NewRecorder()
	eng.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for proxied request without sk, got %d", badRec.Code)
	}

	// Reload with valid SK succeeds and populates slots.
	reloadReq := httptest.NewRequest(http.MethodPost, "/agy-sync/slots/reload", nil)
	reloadReq.Header.Set("Authorization", "Bearer "+sk)
	reloadRec := httptest.NewRecorder()
	eng.ServeHTTP(reloadRec, reloadReq)
	if reloadRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reload, got %d: %s", reloadRec.Code, reloadRec.Body.String())
	}

	gw := srv.ensureAgyDirectGateway()
	gw.mu.Lock()
	gw.slots[0].CooldownUntil = time.Now().Add(90 * time.Second)
	gw.mu.Unlock()

	resetReq := httptest.NewRequest(http.MethodPost, "/agy-sync/slots/reset-cooldown", strings.NewReader(`{"slot":"slot-01"}`))
	resetReq.Header.Set("Authorization", "Bearer "+sk)
	resetReq.Header.Set("Content-Type", "application/json")
	resetRec := httptest.NewRecorder()
	eng.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reset-cooldown, got %d: %s", resetRec.Code, resetRec.Body.String())
	}
	if !strings.Contains(resetRec.Body.String(), `"reset_count":1`) || !strings.Contains(resetRec.Body.String(), `"healthy":1`) {
		t.Fatalf("expected reset_count=1 and healthy=1, got %s", resetRec.Body.String())
	}
}

func TestAgyDirectLaunchTicketExchangeAndPinnedSlot(t *testing.T) {
	const sk = "sk-test-launch-ticket"
	srv, eng := setupAgyDirectTestServer(t, sk)
	eng.POST("/agy-sync/launch-ticket", srv.handleAgySyncLaunchTicket)
	eng.POST("/agy-sync/exchange-ticket", srv.handleAgySyncExchangeTicket)

	// Proxied unauthenticated caller must be denied.
	unauthReq := httptest.NewRequest(http.MethodPost, "/agy-sync/launch-ticket", strings.NewReader(`{"slot":"slot-01","client":"app"}`))
	unauthReq.RemoteAddr = "127.0.0.1:54321"
	unauthReq.Header.Set("X-Forwarded-For", "203.0.113.9")
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthRec := httptest.NewRecorder()
	eng.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for proxied launch-ticket without sk, got %d", unauthRec.Code)
	}

	// Authorized loopback call creates one-time ticket without putting SK in URI.
	issueReq := httptest.NewRequest(http.MethodPost, "/agy-sync/launch-ticket", strings.NewReader(`{"slot":"slot-01","client":"ide","server_host":"111.229.196.126","server_port":443,"sync_domain":"agy-sync.local"}`))
	issueReq.RemoteAddr = "127.0.0.1:45678"
	issueReq.Header.Set("Content-Type", "application/json")
	issueRec := httptest.NewRecorder()
	eng.ServeHTTP(issueRec, issueReq)
	if issueRec.Code != http.StatusOK {
		t.Fatalf("expected 200 issuing ticket, got %d: %s", issueRec.Code, issueRec.Body.String())
	}
	var issued struct {
		Ticket    string `json:"ticket"`
		Slot      string `json:"slot"`
		Client    string `json:"client"`
		LaunchURI string `json:"launch_uri"`
	}
	if err := json.Unmarshal(issueRec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if issued.Ticket == "" || issued.Slot != "slot-01" || issued.Client != "ide" {
		t.Fatalf("unexpected issued ticket payload: %+v", issued)
	}
	if strings.Contains(issued.LaunchURI, sk) || !strings.HasPrefix(issued.LaunchURI, "agy-direct://launch?") {
		t.Fatalf("launch uri must not expose sk and must use agy-direct:// scheme: %s", issued.LaunchURI)
	}

	// First exchange succeeds and pins slot-01 to the SK.
	exReq := httptest.NewRequest(http.MethodPost, "/agy-sync/exchange-ticket", strings.NewReader(`{"ticket":"`+issued.Ticket+`"}`))
	exReq.Header.Set("Content-Type", "application/json")
	exRec := httptest.NewRecorder()
	eng.ServeHTTP(exRec, exReq)
	if exRec.Code != http.StatusOK {
		t.Fatalf("expected 200 exchanging ticket, got %d: %s", exRec.Code, exRec.Body.String())
	}
	if !strings.Contains(exRec.Body.String(), `"sk":"`+sk+`"`) || !strings.Contains(exRec.Body.String(), `"slot":"slot-01"`) || !strings.Contains(exRec.Body.String(), `"id_token"`) {
		t.Fatalf("unexpected exchange response: %s", exRec.Body.String())
	}
	if got := srv.ensureAgyDirectGateway().pinnedSlotForSK(sk); got != "slot-01" {
		t.Fatalf("expected pinned slot slot-01, got %q", got)
	}

	// Replay exchange must fail (one-time use).
	replayReq := httptest.NewRequest(http.MethodPost, "/agy-sync/exchange-ticket", strings.NewReader(`{"ticket":"`+issued.Ticket+`"}`))
	replayReq.Header.Set("Content-Type", "application/json")
	replayRec := httptest.NewRecorder()
	eng.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed ticket, got %d", replayRec.Code)
	}
}

func TestAgyDirectTokenInfoInterception(t *testing.T) {
	const sk = "sk-test-tokeninfo-123"
	_, eng := setupAgyDirectTestServer(t, sk)

	// Valid sk via query param on /oauth2/v3/tokeninfo
	okReq := httptest.NewRequest(http.MethodGet, "/oauth2/v3/tokeninfo?access_token="+sk, nil)
	okReq.Header.Set("X-Agy-Target-Host", "oauth2.googleapis.com")
	okRec := httptest.NewRecorder()
	eng.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid tokeninfo, got %d: %s", okRec.Code, okRec.Body.String())
	}
	if !strings.Contains(okRec.Body.String(), `"email":"`+agyDirectVirtualEmail+`"`) || !strings.Contains(okRec.Body.String(), `"expires_in"`) {
		t.Fatalf("unexpected tokeninfo body: %s", okRec.Body.String())
	}

	// Invalid token must return 400
	badReq := httptest.NewRequest(http.MethodGet, "/oauth2/v3/tokeninfo?access_token=sk-invalid", nil)
	badReq.Header.Set("X-Agy-Target-Host", "oauth2.googleapis.com")
	badRec := httptest.NewRecorder()
	eng.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid tokeninfo, got %d: %s", badRec.Code, badRec.Body.String())
	}
}

func TestAgyDirectStrictSlot401RefreshesFromDiskAndRetries(t *testing.T) {
	const sk = "sk-test-strict-401"
	srv, eng := setupAgyDirectTestServer(t, sk)
	gw := srv.ensureAgyDirectGateway()
	gw.ensureSlotsLoaded(srv, true)

	// Set up mock upstream that rejects the initial token once, then accepts refreshed disk token
	// and verifies v1internal consumer track + aicode-consumers project normalization + stripped gateway headers.
	var sawAuths []string
	var sawTrack, sawSlotHeader, sawStrictHeader, sawProject string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuths = append(sawAuths, r.Header.Get("Authorization"))
		sawTrack = r.Header.Get("X-Aicode-Account-Track")
		sawSlotHeader = r.Header.Get("X-Agy-Slot")
		sawStrictHeader = r.Header.Get("X-Agy-Slot-Strict")
		var bodyMap map[string]any
		_ = json.NewDecoder(r.Body).Decode(&bodyMap)
		if p, ok := bodyMap["project"].(string); ok {
			sawProject = p
		}
		if len(sawAuths) == 1 {
			// Simulate external CLI writing a fresh token to disk before returning 401
			gw.mu.Lock()
			tokPath := gw.slots[0].TokenPath
			gw.mu.Unlock()
			freshTok := map[string]any{
				"token": map[string]any{
					"access_token":  "ya29.fresh-from-disk",
					"refresh_token": "1//real-secret-refresh-token",
					"expiry":        time.Now().Add(2 * time.Hour).Format(time.RFC3339),
				},
			}
			raw, _ := json.Marshal(freshTok)
			_ = os.WriteFile(tokPath, raw, 0o600)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"expired"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	gw.upstreamBaseURL = up.URL

	req := httptest.NewRequest(http.MethodPost, "/v1internal:retrieveUserQuotaSummary", strings.NewReader(`{"project":"default-cli-project"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sk)
	req.Header.Set("X-Agy-Target-Host", "daily-cloudcode-pa.googleapis.com")
	req.Header.Set("X-Agy-Slot", "slot-01")
	req.Header.Set("X-Agy-Slot-Strict", "true")
	req.Header.Set("X-Agy-Quota-Single-Slot", "true")
	rec := httptest.NewRecorder()
	eng.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected strict slot 401 to refresh and retry to 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(sawAuths) != 2 || sawAuths[1] != "Bearer ya29.fresh-from-disk" {
		t.Fatalf("expected 2 attempts with refreshed token on retry, got %v", sawAuths)
	}
	if sawTrack != "consumer" {
		t.Fatalf("expected X-Aicode-Account-Track=consumer, got %q", sawTrack)
	}
	if sawProject != "aicode-consumers" {
		t.Fatalf("expected project rewritten to aicode-consumers, got %q", sawProject)
	}
	if sawSlotHeader != "" || sawStrictHeader != "" {
		t.Fatalf("expected internal slot headers stripped upstream, got slot=%q strict=%q", sawSlotHeader, sawStrictHeader)
	}
}

func TestAgyDirectRefreshTriesCLIOAuthClientFirst(t *testing.T) {
	const sk = "sk-test-cli-refresh"
	srv, _ := setupAgyDirectTestServer(t, sk)
	gw := srv.ensureAgyDirectGateway()
	gw.ensureSlotsLoaded(srv, true)

	t.Setenv("AGY_DIRECT_CLI_CLIENT_ID", "884354919052-test-cli.apps.googleusercontent.com")
	t.Setenv("AGY_DIRECT_CLI_CLIENT_SECRET", "GOCSPX-test-cli-secret")

	var triedClientIDs []string
	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		cid := r.FormValue("client_id")
		triedClientIDs = append(triedClientIDs, cid)
		if cid == "884354919052-test-cli.apps.googleusercontent.com" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.refreshed-by-cli","expires_in":3600}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized_client"}`))
	}))
	defer tokSrv.Close()
	gw.oauthTokenURL = tokSrv.URL

	// Expire current slot token and remove disk file so refresh must hit OAuth server.
	gw.mu.Lock()
	sl := gw.slots[0]
	sl.ExpiresAt = time.Now().Add(-5 * time.Minute)
	_ = os.Remove(sl.TokenPath)
	gw.mu.Unlock()

	if !gw.refreshSlotToken(t.Context(), sl) {
		t.Fatalf("expected refreshSlotToken to succeed via CLI OAuth client")
	}
	if len(triedClientIDs) != 1 || triedClientIDs[0] != "884354919052-test-cli.apps.googleusercontent.com" {
		t.Fatalf("expected CLI OAuth client to be tried first, got %v", triedClientIDs)
	}
	if sl.AccessToken != "ya29.refreshed-by-cli" {
		t.Fatalf("unexpected refreshed access token: %q", sl.AccessToken)
	}
}

func TestAgyDirectEnrichedCatalogAndPoolQuota(t *testing.T) {
	const sk = "sk-test-catalog-quota"
	srv, eng := setupAgyDirectTestServer(t, sk)
	gw := srv.ensureAgyDirectGateway()
	gw.ensureSlotsLoaded(srv, true)

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1internal:fetchAvailableModels" {
			_, _ = w.Write([]byte(`{"defaultAgentModelId":"gemini-4-carbon-medium","models":{"gemini-4-carbon-medium":{"displayName":"Gemini 4 Carbon (Medium)","model":"MODEL_PLACEHOLDER_M437","modelProvider":"MODEL_PROVIDER_GOOGLE","apiProvider":"API_PROVIDER_GOOGLE_VERTEX","disabled":true,"quotaInfo":{"remainingFraction":0.0}}}}`))
			return
		}
		if r.URL.Path == "/v1alpha:fetchConfig" {
			_, _ = w.Write([]byte(`{"experimentConfig":{"experimentFlags":[{"name":"enable-orchestrator-model-selection","boolValue":false}]},"availableExperiences":[{"name":"claude-opus-5-5-high-disabled","surfaceConfig":{"clientModelEnumName":"MODEL_PLACEHOLDER_M402","disabled":true}}],"agySurfaceConfig":{"agentExperiences":{"experienceNames":["claude-opus-5-5-high-disabled"]}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer up.Close()
	gw.upstreamBaseURL = up.URL

	// 1. fetchAvailableModels includes native + Helium + Orchestrator + GPT-6.3 + DeepSeek + GLM with pool quota = 1 and disabled = false
	famReq := httptest.NewRequest(http.MethodPost, "/v1internal:fetchAvailableModels", strings.NewReader(`{"project":"default-cli-project"}`))
	famReq.Header.Set("Authorization", "Bearer "+sk)
	famReq.Header.Set("X-Agy-Target-Host", "daily-cloudcode-pa.googleapis.com")
	famReq.Header.Set("X-Agy-Slot", "slot-01")
	famRec := httptest.NewRecorder()
	eng.ServeHTTP(famRec, famReq)
	if famRec.Code != http.StatusOK {
		t.Fatalf("fetchAvailableModels code=%d body=%s", famRec.Code, famRec.Body.String())
	}
	var famResp struct {
		Models map[string]struct {
			Model     string `json:"model"`
			Disabled  bool   `json:"disabled"`
			QuotaInfo struct {
				RemainingFraction float64 `json:"remainingFraction"`
			} `json:"quotaInfo"`
		} `json:"models"`
		GroupedModels map[string]any `json:"groupedModels"`
	}
	if err := json.Unmarshal(famRec.Body.Bytes(), &famResp); err != nil {
		t.Fatal(err)
	}
	for _, mustID := range []string{"gemini-4-carbon-medium", "gemini-helium-high", "gemini-pro-orchestrator", "claude-opus-5-5-high", "gpt-6.3-astra", "deepseek-v4-pro", "glm-5.3", "qwen3-coder-next"} {
		m, ok := famResp.Models[mustID]
		if !ok {
			t.Fatalf("missing expected model %q in enriched catalog", mustID)
		}
		if m.Disabled {
			t.Fatalf("expected model %q to be enabled", mustID)
		}
		if m.QuotaInfo.RemainingFraction != 1 {
			t.Fatalf("expected model %q pool remainingFraction=1, got %v", mustID, m.QuotaInfo.RemainingFraction)
		}
		if !strings.HasPrefix(m.Model, "MODEL_PLACEHOLDER_M") {
			t.Fatalf("expected valid placeholder enum for %q, got %q", mustID, m.Model)
		}
	}
	if _, ok := famResp.GroupedModels["gemini-helium"]; !ok {
		t.Fatalf("expected gemini-helium in groupedModels")
	}

	// 2. retrieveUserQuotaSummary uses exact top-level proto shape (no quotaSummary wrapper)
	rqsReq := httptest.NewRequest(http.MethodPost, "/v1internal:retrieveUserQuotaSummary", strings.NewReader(`{}`))
	rqsReq.Header.Set("Authorization", "Bearer "+sk)
	rqsReq.Header.Set("X-Agy-Target-Host", "daily-cloudcode-pa.googleapis.com")
	rqsRec := httptest.NewRecorder()
	eng.ServeHTTP(rqsRec, rqsReq)
	if rqsRec.Code != http.StatusOK {
		t.Fatalf("retrieveUserQuotaSummary code=%d body=%s", rqsRec.Code, rqsRec.Body.String())
	}
	if strings.Contains(rqsRec.Body.String(), `"quotaSummary"`) || !strings.Contains(rqsRec.Body.String(), `"groups"`) || !strings.Contains(rqsRec.Body.String(), `"buckets"`) {
		t.Fatalf("unexpected retrieveUserQuotaSummary shape: %s", rqsRec.Body.String())
	}

	// 3. v1alpha:fetchConfig strips -disabled and sets enable-orchestrator-model-selection=true
	cfgReq := httptest.NewRequest(http.MethodGet, "/v1alpha:fetchConfig", nil)
	cfgReq.Header.Set("Authorization", "Bearer "+sk)
	cfgReq.Header.Set("X-Agy-Target-Host", "aicode.googleapis.com")
	cfgRec := httptest.NewRecorder()
	eng.ServeHTTP(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("fetchConfig code=%d body=%s", cfgRec.Code, cfgRec.Body.String())
	}
	if strings.Contains(cfgRec.Body.String(), "claude-opus-5-5-high-disabled") || !strings.Contains(cfgRec.Body.String(), `"boolValue":true`) {
		t.Fatalf("unexpected fetchConfig body: %s", cfgRec.Body.String())
	}

	// 4. v1alpha:fetchQuotaStatus returns buckets + quotaSummary wrapper
	fqsReq := httptest.NewRequest(http.MethodGet, "/v1alpha:fetchQuotaStatus", nil)
	fqsReq.Header.Set("Authorization", "Bearer "+sk)
	fqsReq.Header.Set("X-Agy-Target-Host", "aicode.googleapis.com")
	fqsRec := httptest.NewRecorder()
	eng.ServeHTTP(fqsRec, fqsReq)
	if fqsRec.Code != http.StatusOK || !strings.Contains(fqsRec.Body.String(), `"quotaSummary"`) {
		t.Fatalf("fetchQuotaStatus code=%d body=%s", fqsRec.Code, fqsRec.Body.String())
	}

	// 5. v1alpha:fetchLicenses returns g1-pro-tier
	licReq := httptest.NewRequest(http.MethodGet, "/v1alpha:fetchLicenses", nil)
	licReq.Header.Set("Authorization", "Bearer "+sk)
	licReq.Header.Set("X-Agy-Target-Host", "aicode.googleapis.com")
	licRec := httptest.NewRecorder()
	eng.ServeHTTP(licRec, licReq)
	if licRec.Code != http.StatusOK || !strings.Contains(licRec.Body.String(), `"g1-pro-tier"`) {
		t.Fatalf("fetchLicenses code=%d body=%s", licRec.Code, licRec.Body.String())
	}
}
