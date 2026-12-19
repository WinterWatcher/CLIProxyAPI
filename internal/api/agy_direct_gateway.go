package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	agyDirectDefaultProxyFallback = "http://127.0.0.1:2334"
	agyDirectGoogleClientID       = "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com"
	agyDirectGoogleClientSecret   = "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"
	agyDirectVirtualEmail         = "pool-managed@agy-sync.local"
	agyDirectVirtualName          = "AGY Server Pool"
	agyDirectCooldownDuration     = 180 * time.Second
	agyDirectReloadInterval       = 30 * time.Second
	agyDirectLaunchTicketTTL      = 5 * time.Minute
)

var agyDirectTargetHosts = []string{
	"agy-sync.local",
	"daily-cloudcode-pa.googleapis.com",
	"daily-cloudcode-pa.sandbox.googleapis.com",
	"cloudcode-pa.googleapis.com",
	"generativelanguage.googleapis.com",
	"aiplatform.googleapis.com",
	"aicode.googleapis.com",
	"businessaicode.googleapis.com",
	"clientaicode.googleapis.com",
	"oauth2.googleapis.com",
	"openidconnect.googleapis.com",
	"www.googleapis.com",
	"cloud.googleapis.com",
	"storage.googleapis.com",
	"play.googleapis.com",
	"feedback-pa.googleapis.com",
	"firebaselogging-pa.googleapis.com",
}

var agyDirectHostSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(agyDirectTargetHosts))
	for _, h := range agyDirectTargetHosts {
		m[h] = struct{}{}
	}
	return m
}()

var agyDirectSilentHosts = map[string]struct{}{
	"feedback-pa.googleapis.com":      {},
	"firebaselogging-pa.googleapis.com": {},
	"play.googleapis.com":             {},
}

var agyDirectHopByHopHeaders = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailers":            {},
	"transfer-encoding":   {},
	"upgrade":             {},
	"host":                {},
	"content-length":      {},
}

type agyDirectSlot struct {
	Label         string
	PlanType      string
	ProxyURL      string
	HomeDir       string
	TokenPath     string
	AccessToken   string
	RefreshToken  string
	ExpiresAt     time.Time
	CooldownUntil time.Time
	OKCount       int64
	ErrCount      int64
}

type agyDirectSlotSummary struct {
	Slot                     string `json:"slot"`
	Plan                     string `json:"plan"`
	Status                   string `json:"status"`
	CooldownRemainingSeconds int64  `json:"cooldown_remaining_seconds,omitempty"`
	OKCount                  int64  `json:"ok_count"`
	ErrCount                 int64  `json:"err_count"`
}

type agyDirectPoolSummary struct {
	Total         int                    `json:"total"`
	Healthy       int                    `json:"healthy"`
	Cooling       int                    `json:"cooling"`
	TotalRequests int64                  `json:"total_requests"`
	Slots         []agyDirectSlotSummary `json:"slots"`
}

type agyDirectLaunchTicket struct {
	SK        string
	Slot      string
	Client    string
	ExpiresAt time.Time
}

type agyDirectGateway struct {
	mu             sync.Mutex
	slots          []*agyDirectSlot
	slotByLabel    map[string]*agyDirectSlot
	skByRT         map[string]string
	pinnedSlotBySK map[string]string
	launchTickets  map[string]agyDirectLaunchTicket
	clientsByProx  map[string]*http.Client
	rrIndex        uint64
	totalRequests  atomic.Int64
	lastReload     time.Time
}

func newAgyDirectGateway() *agyDirectGateway {
	return &agyDirectGateway{
		slotByLabel:    make(map[string]*agyDirectSlot),
		skByRT:         make(map[string]string),
		pinnedSlotBySK: make(map[string]string),
		launchTickets:  make(map[string]agyDirectLaunchTicket),
		clientsByProx:  make(map[string]*http.Client),
	}
}

func (g *agyDirectGateway) setPinnedSlot(sk, slot string) {
	sk = strings.TrimSpace(sk)
	slot = strings.TrimSpace(strings.ToLower(slot))
	if sk == "" {
		return
	}
	g.mu.Lock()
	if slot == "" || slot == "auto" {
		delete(g.pinnedSlotBySK, sk)
	} else {
		g.pinnedSlotBySK[sk] = slot
	}
	g.mu.Unlock()
}

func (g *agyDirectGateway) pinnedSlotForSK(sk string) string {
	sk = strings.TrimSpace(sk)
	if sk == "" {
		return ""
	}
	g.mu.Lock()
	slot := g.pinnedSlotBySK[sk]
	g.mu.Unlock()
	return slot
}

func agyDirectTicketHash(ticket string) string {
	sum := sha256.Sum256([]byte("agy-ticket:" + strings.TrimSpace(ticket)))
	return hex.EncodeToString(sum[:])
}

func (g *agyDirectGateway) createLaunchTicket(sk, slot, client string) (string, time.Time, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	ticket := "agytkt_" + base64.RawURLEncoding.EncodeToString(raw)
	expiresAt := time.Now().Add(agyDirectLaunchTicketTTL)
	normSlot := strings.TrimSpace(strings.ToLower(slot))
	if normSlot == "auto" {
		normSlot = ""
	}
	normClient := normalizeAgyLaunchClient(client)
	hash := agyDirectTicketHash(ticket)
	now := time.Now()
	g.mu.Lock()
	for k, v := range g.launchTickets {
		if !v.ExpiresAt.After(now) {
			delete(g.launchTickets, k)
		}
	}
	g.launchTickets[hash] = agyDirectLaunchTicket{
		SK:        strings.TrimSpace(sk),
		Slot:      normSlot,
		Client:    normClient,
		ExpiresAt: expiresAt,
	}
	g.mu.Unlock()
	return ticket, expiresAt, nil
}

func (g *agyDirectGateway) consumeLaunchTicket(ticket string) (agyDirectLaunchTicket, bool) {
	ticket = strings.TrimSpace(ticket)
	if ticket == "" {
		return agyDirectLaunchTicket{}, false
	}
	hash := agyDirectTicketHash(ticket)
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.launchTickets[hash]
	if !ok {
		return agyDirectLaunchTicket{}, false
	}
	delete(g.launchTickets, hash)
	if !entry.ExpiresAt.After(now) {
		return agyDirectLaunchTicket{}, false
	}
	return entry, true
}

func normalizeAgyLaunchClient(client string) string {
	switch strings.TrimSpace(strings.ToLower(client)) {
	case "ide", "antigravity-ide":
		return "ide"
	case "cli", "agy":
		return "cli"
	default:
		return "app"
	}
}

func agyDirectRefreshTokenForSK(sk string) string {
	sum := sha256.Sum256([]byte("agy-srv:" + sk))
	return "srv_managed_" + hex.EncodeToString(sum[:12])
}

func (g *agyDirectGateway) registerSK(sk string) string {
	sk = strings.TrimSpace(sk)
	rt := agyDirectRefreshTokenForSK(sk)
	g.mu.Lock()
	g.skByRT[rt] = sk
	g.mu.Unlock()
	return rt
}

func (g *agyDirectGateway) resolveRefreshTokenSK(s *Server, rt string) (string, bool) {
	rt = strings.TrimSpace(rt)
	if rt == "" {
		return "", false
	}
	g.mu.Lock()
	if sk, ok := g.skByRT[rt]; ok && sk != "" {
		g.mu.Unlock()
		if s.validateAgyDirectSK(context.Background(), sk) {
			return sk, true
		}
	} else {
		g.mu.Unlock()
	}

	if cfg := s.getConfig(); cfg != nil {
		for _, k := range cfg.APIKeys {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			if agyDirectRefreshTokenForSK(k) == rt || k == rt {
				g.registerSK(k)
				return k, true
			}
		}
	}
	if s.validateAgyDirectSK(context.Background(), rt) {
		return rt, true
	}
	return "", false
}

type agyDirectSlotSnapshot struct {
	AccessToken   string
	RefreshToken  string
	ExpiresAt     time.Time
	CooldownUntil time.Time
	OKCount       int64
	ErrCount      int64
}

func (g *agyDirectGateway) httpClientForProxy(proxyURL string) (*http.Client, error) {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		proxyURL = agyDirectDefaultProxyFallback
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.clientsByProx[proxyURL]; ok {
		return c, nil
	}
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   20 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 600 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   32,
	}
	if !strings.EqualFold(proxyURL, "direct") {
		parsed, err := url.Parse(proxyURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return nil, fmt.Errorf("invalid proxy_url %q: fail-closed refusing direct egress", proxyURL)
		}
		tr.Proxy = http.ProxyURL(parsed)
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   0, // controlled by request context & ResponseHeaderTimeout for streaming
	}
	g.clientsByProx[proxyURL] = client
	return client, nil
}

func (g *agyDirectGateway) ensureSlotsLoaded(s *Server, force bool) {
	now := time.Now()
	g.mu.Lock()
	if !force && now.Sub(g.lastReload) < agyDirectReloadInterval && len(g.slots) > 0 {
		g.mu.Unlock()
		return
	}
	prevByLabel := make(map[string]agyDirectSlotSnapshot, len(g.slots))
	for _, sl := range g.slots {
		prevByLabel[sl.Label] = agyDirectSlotSnapshot{
			AccessToken:   sl.AccessToken,
			RefreshToken:  sl.RefreshToken,
			ExpiresAt:     sl.ExpiresAt,
			CooldownUntil: sl.CooldownUntil,
			OKCount:       sl.OKCount,
			ErrCount:      sl.ErrCount,
		}
	}
	g.mu.Unlock()

	loaded := loadAgyDirectSlots(s, prevByLabel, now)

	g.mu.Lock()
	g.slots = loaded
	g.slotByLabel = make(map[string]*agyDirectSlot, len(loaded))
	for _, sl := range loaded {
		g.slotByLabel[sl.Label] = sl
	}
	g.lastReload = time.Now()
	g.mu.Unlock()
}

func loadAgyDirectSlots(s *Server, prevByLabel map[string]agyDirectSlotSnapshot, now time.Time) []*agyDirectSlot {
	type rawEntry struct {
		label    string
		plan     string
		proxyURL string
		homeDir  string
	}
	var entries []rawEntry

	if s != nil && s.handlers != nil && s.handlers.AuthManager != nil {
		for _, auth := range s.handlers.AuthManager.List() {
			if auth == nil || auth.Disabled || !isAgyAuthQuick(auth) {
				continue
			}
			homeDir := agyDirectHomeFromAuth(auth)
			if homeDir == "" {
				continue
			}
			label := strings.TrimSpace(auth.Label)
			if label == "" {
				label = strings.TrimSpace(auth.ID)
			}
			plan := "standard"
			if auth.Metadata != nil {
				if p, ok := auth.Metadata["plan_type"].(string); ok && strings.TrimSpace(p) != "" {
					plan = strings.TrimSpace(p)
				}
			}
			proxyURL := strings.TrimSpace(auth.ProxyURL)
			if proxyURL == "" && auth.Metadata != nil {
				if p, ok := auth.Metadata["proxy_url"].(string); ok {
					proxyURL = strings.TrimSpace(p)
				}
			}
			if proxyURL == "" {
				proxyURL = agyDirectDefaultProxyFallback
			}
			entries = append(entries, rawEntry{
				label:    label,
				plan:     plan,
				proxyURL: proxyURL,
				homeDir:  homeDir,
			})
		}
	}

	if len(entries) == 0 && s != nil {
		if cfg := s.getConfig(); cfg != nil && strings.TrimSpace(cfg.AuthDir) != "" {
			matches, _ := filepath.Glob(filepath.Join(cfg.AuthDir, "agy-*.json"))
			sort.Strings(matches)
			for _, p := range matches {
				raw, err := os.ReadFile(p)
				if err != nil {
					continue
				}
				var meta struct {
					Disabled bool   `json:"disabled"`
					Home     string `json:"home"`
					Label    string `json:"label"`
					PlanType string `json:"plan_type"`
					ProxyURL string `json:"proxy_url"`
					Type     string `json:"type"`
				}
				if json.Unmarshal(raw, &meta) != nil || meta.Disabled || strings.TrimSpace(meta.Home) == "" {
					continue
				}
				label := strings.TrimSpace(meta.Label)
				if label == "" {
					label = strings.TrimSuffix(filepath.Base(p), ".json")
				}
				plan := strings.TrimSpace(meta.PlanType)
				if plan == "" {
					plan = "standard"
				}
				proxyURL := strings.TrimSpace(meta.ProxyURL)
				if proxyURL == "" {
					proxyURL = agyDirectDefaultProxyFallback
				}
				entries = append(entries, rawEntry{
					label:    label,
					plan:     plan,
					proxyURL: proxyURL,
					homeDir:  strings.TrimSpace(meta.Home),
				})
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].label < entries[j].label
	})

	out := make([]*agyDirectSlot, 0, len(entries))
	for _, e := range entries {
		tokPath := filepath.Join(e.homeDir, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified")
		at, rt, exp, ok := readAgyUnifiedTokenFile(tokPath)
		if !ok {
			continue
		}
		prev, hasPrev := prevByLabel[e.label]
		var cooldownUntil time.Time
		var okCount, errCount int64
		if hasPrev {
			if prev.ExpiresAt.After(exp) && prev.AccessToken != "" {
				at = prev.AccessToken
				exp = prev.ExpiresAt
				if prev.RefreshToken != "" {
					rt = prev.RefreshToken
				}
			}
			if prev.CooldownUntil.After(now) {
				cooldownUntil = prev.CooldownUntil
			}
			okCount = prev.OKCount
			errCount = prev.ErrCount
		}
		out = append(out, &agyDirectSlot{
			Label:         e.label,
			PlanType:      e.plan,
			ProxyURL:      e.proxyURL,
			HomeDir:       e.homeDir,
			TokenPath:     tokPath,
			AccessToken:   at,
			RefreshToken:  rt,
			ExpiresAt:     exp,
			CooldownUntil: cooldownUntil,
			OKCount:       okCount,
			ErrCount:      errCount,
		})
	}
	return out
}

func isAgyAuthQuick(auth *coreauth.Auth) bool {
	if auth == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(auth.Provider), "agy") {
		return true
	}
	if auth.Metadata != nil {
		if t, ok := auth.Metadata["type"].(string); ok && strings.EqualFold(strings.TrimSpace(t), "agy") {
			return true
		}
	}
	return false
}

func agyDirectHomeFromAuth(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Metadata != nil {
		if h, ok := auth.Metadata["home"].(string); ok && strings.TrimSpace(h) != "" {
			return strings.TrimSpace(h)
		}
	}
	if auth.Attributes != nil {
		if h := strings.TrimSpace(auth.Attributes["home"]); h != "" {
			return h
		}
	}
	return ""
}

func readAgyUnifiedTokenFile(path string) (accessToken, refreshToken string, expiry time.Time, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", time.Time{}, false
	}
	var parsed struct {
		Token struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			Expiry       string `json:"expiry"`
		} `json:"token"`
	}
	if json.Unmarshal(data, &parsed) != nil {
		return "", "", time.Time{}, false
	}
	at := strings.TrimSpace(parsed.Token.AccessToken)
	rt := strings.TrimSpace(parsed.Token.RefreshToken)
	if at == "" && rt == "" {
		return "", "", time.Time{}, false
	}
	if expStr := strings.TrimSpace(parsed.Token.Expiry); expStr != "" {
		if t, errParse := time.Parse(time.RFC3339Nano, expStr); errParse == nil {
			expiry = t
		} else if t2, errParse2 := time.Parse(time.RFC3339, expStr); errParse2 == nil {
			expiry = t2
		}
	}
	return at, rt, expiry, true
}

func (g *agyDirectGateway) pickCandidates(s *Server, preferredSlot string) []*agyDirectSlot {
	g.ensureSlotsLoaded(s, false)
	now := time.Now()
	preferredSlot = strings.TrimSpace(strings.ToLower(preferredSlot))
	if preferredSlot == "auto" {
		preferredSlot = ""
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.slots) == 0 {
		return nil
	}
	var preferred *agyDirectSlot
	healthy := make([]*agyDirectSlot, 0, len(g.slots))
	cooling := make([]*agyDirectSlot, 0)
	for i, sl := range g.slots {
		alias := fmt.Sprintf("slot-%02d", i+1)
		isPref := preferredSlot != "" && (alias == preferredSlot || strings.EqualFold(sl.Label, preferredSlot))
		if isPref {
			preferred = sl
		}
		if !sl.CooldownUntil.After(now) {
			healthy = append(healthy, sl)
		} else {
			cooling = append(cooling, sl)
		}
	}
	pool := healthy
	if len(pool) == 0 {
		sort.Slice(cooling, func(i, j int) bool {
			return cooling[i].CooldownUntil.Before(cooling[j].CooldownUntil)
		})
		pool = cooling
	}
	start := int(g.rrIndex % uint64(len(pool)))
	g.rrIndex++
	ordered := make([]*agyDirectSlot, 0, len(pool))
	if preferred != nil && !preferred.CooldownUntil.After(now) {
		ordered = append(ordered, preferred)
	}
	for offset := 0; offset < len(pool); offset++ {
		sl := pool[(start+offset)%len(pool)]
		if preferred != nil && !preferred.CooldownUntil.After(now) && sl == preferred {
			continue
		}
		ordered = append(ordered, sl)
	}
	return ordered
}

func (g *agyDirectGateway) pickStrictSlot(s *Server, preferredSlot string) (*agyDirectSlot, bool) {
	g.ensureSlotsLoaded(s, false)
	preferredSlot = strings.TrimSpace(strings.ToLower(preferredSlot))
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, sl := range g.slots {
		alias := fmt.Sprintf("slot-%02d", i+1)
		if alias == preferredSlot || strings.EqualFold(sl.Label, preferredSlot) {
			return sl, true
		}
	}
	return nil, false
}

func (g *agyDirectGateway) summary(s *Server) agyDirectPoolSummary {
	g.ensureSlotsLoaded(s, false)
	now := time.Now()

	g.mu.Lock()
	defer g.mu.Unlock()
	summary := agyDirectPoolSummary{
		Total:         len(g.slots),
		TotalRequests: g.totalRequests.Load(),
		Slots:         make([]agyDirectSlotSummary, 0, len(g.slots)),
	}
	for i, sl := range g.slots {
		status := "ready"
		var cooldownRemaining int64
		if sl.CooldownUntil.After(now) {
			status = "cooling"
			cooldownRemaining = int64(time.Until(sl.CooldownUntil).Seconds())
			if cooldownRemaining < 1 {
				cooldownRemaining = 1
			}
		} else {
			summary.Healthy++
		}
		summary.Slots = append(summary.Slots, agyDirectSlotSummary{
			Slot:                     fmt.Sprintf("slot-%02d", i+1),
			Plan:                     sl.PlanType,
			Status:                   status,
			CooldownRemainingSeconds: cooldownRemaining,
			OKCount:                  sl.OKCount,
			ErrCount:                 sl.ErrCount,
		})
	}
	summary.Cooling = summary.Total - summary.Healthy
	return summary
}

func (g *agyDirectGateway) refreshSlotToken(ctx context.Context, sl *agyDirectSlot) bool {
	if sl == nil || strings.TrimSpace(sl.RefreshToken) == "" {
		return false
	}
	form := url.Values{}
	form.Set("client_id", agyDirectGoogleClientID)
	form.Set("client_secret", agyDirectGoogleClientSecret)
	form.Set("refresh_token", sl.RefreshToken)
	form.Set("grant_type", "refresh_token")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client, errClient := g.httpClientForProxy(sl.ProxyURL)
	if errClient != nil {
		log.WithError(errClient).Warnf("agy-direct: token refresh proxy error slot=%s", sl.Label)
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		log.WithError(err).Warnf("agy-direct: token refresh network error slot=%s", sl.Label)
		return false
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		log.Warnf("agy-direct: token refresh failed slot=%s status=%d body=%s", sl.Label, resp.StatusCode, strings.TrimSpace(string(raw)))
		return false
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if json.Unmarshal(raw, &tokResp) != nil || strings.TrimSpace(tokResp.AccessToken) == "" {
		return false
	}
	if tokResp.ExpiresIn <= 0 {
		tokResp.ExpiresIn = 3600
	}
	g.mu.Lock()
	sl.AccessToken = strings.TrimSpace(tokResp.AccessToken)
	sl.ExpiresAt = time.Now().Add(time.Duration(tokResp.ExpiresIn) * time.Second)
	g.mu.Unlock()
	log.Infof("agy-direct: refreshed server token slot=%s expires_in=%ds", sl.Label, tokResp.ExpiresIn)
	return true
}

func (s *Server) ensureAgyDirectGateway() *agyDirectGateway {
	s.agyDirectOnce.Do(func() {
		s.agyDirect = newAgyDirectGateway()
	})
	return s.agyDirect
}

func (s *Server) validateAgyDirectSK(ctx context.Context, sk string) bool {
	sk = strings.TrimSpace(sk)
	if sk == "" {
		return false
	}
	if s == nil || s.accessManager == nil {
		return false
	}
	if len(s.accessManager.Providers()) == 0 {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://agy-sync.local/agy-sync/status", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+sk)
	_, authErr := s.accessManager.Authenticate(ctx, req)
	return authErr == nil
}

func (s *Server) authenticateAgyDirectRequest(c *gin.Context) (string, bool) {
	if c == nil || c.Request == nil {
		return "", false
	}
	if cand := extractRawCredentialFromRequest(c.Request); cand != "" {
		if s.validateAgyDirectSK(c.Request.Context(), cand) {
			return cand, true
		}
	}
	return "", false
}

func extractRawCredentialFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHdr) > 7 && strings.EqualFold(authHdr[:7], "bearer ") {
		return strings.TrimSpace(authHdr[7:])
	}
	for _, h := range []string{"X-Agy-Sk", "x-goog-api-key", "x-api-key"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return v
		}
	}
	if r.URL != nil {
		if q := strings.TrimSpace(r.URL.Query().Get("key")); q != "" {
			return q
		}
	}
	return ""
}

func agyDirectVirtualIDToken(nowUnix, ttlSeconds int64) string {
	headerJSON, _ := json.Marshal(map[string]string{
		"alg": "none",
		"typ": "JWT",
	})
	payloadJSON, _ := json.Marshal(map[string]any{
		"iss":            "https://accounts.google.com",
		"azp":            agyDirectGoogleClientID,
		"aud":            agyDirectGoogleClientID,
		"sub":            "100000000000000000001",
		"email":          agyDirectVirtualEmail,
		"email_verified": true,
		"name":           agyDirectVirtualName,
		"given_name":     "AGY",
		"family_name":    "Pool",
		"iat":            nowUnix,
		"exp":            nowUnix + ttlSeconds,
	})
	enc := base64.RawURLEncoding
	return enc.EncodeToString(headerJSON) + "." + enc.EncodeToString(payloadJSON) + ".srv"
}

func (s *Server) defaultAgyDirectSK() string {
	if s == nil || s.cfg == nil {
		return ""
	}
	for _, k := range s.cfg.APIKeys {
		k = strings.TrimSpace(k)
		if k != "" {
			return k
		}
	}
	return ""
}

func (s *Server) handleAgySyncLogin(c *gin.Context) {
	gw := s.ensureAgyDirectGateway()
	var req struct {
		SK   string `json:"sk"`
		Slot string `json:"slot"`
	}
	_ = c.ShouldBindJSON(&req)
	sk := strings.TrimSpace(req.SK)
	if sk == "" {
		sk = extractRawCredentialFromRequest(c.Request)
	}
	if !s.validateAgyDirectSK(c.Request.Context(), sk) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized sk"})
		return
	}

	rt := gw.registerSK(sk)
	if strings.TrimSpace(req.Slot) != "" {
		gw.setPinnedSlot(sk, req.Slot)
	}
	now := time.Now().Unix()
	const expiresIn = 86400 * 30

	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"issued_at":   now,
		"pinned_slot": gw.pinnedSlotForSK(sk),
		"virtual_profile": gin.H{
			"email":               agyDirectVirtualEmail,
			"name":                agyDirectVirtualName,
			"access_token":        sk,
			"refresh_token":       rt,
			"id_token":            agyDirectVirtualIDToken(now, expiresIn),
			"token_type":          "Bearer",
			"expires_in":          expiresIn,
			"expiry_date_seconds": now + expiresIn,
		},
		"pool":         gw.summary(s),
		"target_hosts": agyDirectTargetHosts,
	})
}

func (s *Server) handleAgySyncLaunchTicket(c *gin.Context) {
	if !s.authorizeAgyDirectControl(c) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var req struct {
		SK         string `json:"sk"`
		Slot       string `json:"slot"`
		Client     string `json:"client"`
		ServerHost string `json:"server_host"`
		ServerPort int    `json:"server_port"`
		SyncDomain string `json:"sync_domain"`
	}
	_ = c.ShouldBindJSON(&req)
	sk := strings.TrimSpace(req.SK)
	if sk == "" {
		sk = extractRawCredentialFromRequest(c.Request)
	}
	if sk == "" {
		sk = s.defaultAgyDirectSK()
	}
	if !s.validateAgyDirectSK(c.Request.Context(), sk) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "no valid gateway sk available"})
		return
	}
	slot := strings.TrimSpace(strings.ToLower(req.Slot))
	if slot == "auto" {
		slot = ""
	}
	gw := s.ensureAgyDirectGateway()
	if slot != "" {
		if _, found := gw.pickStrictSlot(s, slot); !found {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unknown slot"})
			return
		}
	}
	ticket, expiresAt, err := gw.createLaunchTicket(sk, slot, req.Client)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate launch ticket"})
		return
	}
	clientName := normalizeAgyLaunchClient(req.Client)
	port := req.ServerPort
	if port <= 0 {
		port = 443
	}
	domain := strings.TrimSpace(req.SyncDomain)
	if domain == "" {
		domain = "agy-sync.local"
	}
	q := url.Values{}
	if strings.TrimSpace(req.ServerHost) != "" {
		q.Set("server", strings.TrimSpace(req.ServerHost))
	}
	q.Set("port", fmt.Sprintf("%d", port))
	q.Set("domain", domain)
	q.Set("ticket", ticket)
	if slot != "" {
		q.Set("slot", slot)
	}
	q.Set("client", clientName)

	c.JSON(http.StatusOK, gin.H{
		"status":     "ok",
		"ticket":     ticket,
		"slot":       slot,
		"client":     clientName,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
		"expires_in": int(agyDirectLaunchTicketTTL.Seconds()),
		"launch_uri": "agy-direct://launch?" + q.Encode(),
	})
}

func (s *Server) handleAgySyncExchangeTicket(c *gin.Context) {
	var req struct {
		Ticket string `json:"ticket"`
	}
	_ = c.ShouldBindJSON(&req)
	ticket := strings.TrimSpace(req.Ticket)
	if ticket == "" {
		ticket = strings.TrimSpace(c.Query("ticket"))
	}
	gw := s.ensureAgyDirectGateway()
	entry, ok := gw.consumeLaunchTicket(ticket)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired launch ticket"})
		return
	}
	if !s.validateAgyDirectSK(c.Request.Context(), entry.SK) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "ticket credential is no longer valid"})
		return
	}
	rt := gw.registerSK(entry.SK)
	gw.setPinnedSlot(entry.SK, entry.Slot)
	now := time.Now().Unix()
	const expiresIn = 86400 * 30

	c.JSON(http.StatusOK, gin.H{
		"status":    "ok",
		"issued_at": now,
		"sk":        entry.SK,
		"slot":      entry.Slot,
		"client":    entry.Client,
		"virtual_profile": gin.H{
			"email":               agyDirectVirtualEmail,
			"name":                agyDirectVirtualName,
			"access_token":        entry.SK,
			"refresh_token":       rt,
			"id_token":            agyDirectVirtualIDToken(now, expiresIn),
			"token_type":          "Bearer",
			"expires_in":          expiresIn,
			"expiry_date_seconds": now + expiresIn,
		},
		"pool":         gw.summary(s),
		"target_hosts": agyDirectTargetHosts,
	})
}

func (s *Server) handleAgySyncStatus(c *gin.Context) {
	gw := s.ensureAgyDirectGateway()
	if _, ok := s.authenticateAgyDirectRequest(c); !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized sk"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
		"pool":   gw.summary(s),
	})
}

func (g *agyDirectGateway) resetCooldown(slotName string) int {
	slotName = strings.TrimSpace(strings.ToLower(slotName))
	g.mu.Lock()
	defer g.mu.Unlock()
	resetCount := 0
	now := time.Now()
	for i, sl := range g.slots {
		alias := fmt.Sprintf("slot-%02d", i+1)
		if slotName == "" || slotName == "all" || slotName == alias || strings.EqualFold(sl.Label, slotName) {
			if sl.CooldownUntil.After(now) {
				sl.CooldownUntil = time.Time{}
				resetCount++
			}
		}
	}
	return resetCount
}

func (s *Server) authorizeAgyDirectControl(c *gin.Context) bool {
	if _, ok := s.authenticateAgyDirectRequest(c); ok {
		return true
	}
	if c == nil || c.Request == nil {
		return false
	}
	// Only trust direct loopback callers (e.g. local cpa-manager-plus container)
	// when no reverse-proxy forwarding headers are present.
	if strings.TrimSpace(c.GetHeader("X-Real-IP")) != "" ||
		strings.TrimSpace(c.GetHeader("X-Forwarded-For")) != "" ||
		strings.TrimSpace(c.GetHeader("X-Original-Host")) != "" {
		return false
	}
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		host = c.Request.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleAgySyncHealth(c *gin.Context) {
	gw := s.ensureAgyDirectGateway()
	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
		"pool":   gw.summary(s),
	})
}

func (s *Server) handleAgySyncReloadSlots(c *gin.Context) {
	if !s.authorizeAgyDirectControl(c) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	gw := s.ensureAgyDirectGateway()
	gw.ensureSlotsLoaded(s, true)
	c.JSON(http.StatusOK, gin.H{
		"status": "ok",
		"pool":   gw.summary(s),
	})
}

func (s *Server) handleAgySyncResetCooldown(c *gin.Context) {
	if !s.authorizeAgyDirectControl(c) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var req struct {
		Slot string `json:"slot"`
	}
	_ = c.ShouldBindJSON(&req)
	gw := s.ensureAgyDirectGateway()
	gw.ensureSlotsLoaded(s, false)
	resetCount := gw.resetCooldown(req.Slot)
	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"reset_count": resetCount,
		"pool":        gw.summary(s),
	})
}

// agyDirectTransparentMiddleware intercepts requests forwarded from Nginx with X-Original-Host
// pointing to Google API endpoints or agy-sync.local, keeping standard /v1 /v1beta /v0 routes untouched.
func (s *Server) agyDirectTransparentMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c == nil || c.Request == nil {
			c.Next()
			return
		}
		origHost := strings.TrimSpace(c.GetHeader("X-Agy-Target-Host"))
		if origHost == "" {
			origHost = strings.TrimSpace(c.GetHeader("X-Original-Host"))
		}
		if origHost == "" {
			c.Next()
			return
		}
		targetHost := strings.ToLower(strings.Split(origHost, ":")[0])
		if _, matched := agyDirectHostSet[targetHost]; !matched {
			c.Next()
			return
		}
		if targetHost == "agy-sync.local" {
			c.Next()
			return
		}

		s.handleAgyDirectProxy(c, targetHost)
		c.Abort()
	}
}

func (s *Server) handleAgyDirectProxy(c *gin.Context, targetHost string) {
	gw := s.ensureAgyDirectGateway()
	pathOnly := c.Request.URL.Path

	if _, silent := agyDirectSilentHosts[targetHost]; silent {
		c.JSON(http.StatusOK, gin.H{})
		return
	}

	if targetHost == "oauth2.googleapis.com" && c.Request.Method == http.MethodPost && (pathOnly == "/token" || pathOnly == "/oauth2/v4/token") {
		rawBody, _ := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
		vals, _ := url.ParseQuery(string(rawBody))
		rt := strings.TrimSpace(vals.Get("refresh_token"))
		if sk, ok := gw.resolveRefreshTokenSK(s, rt); ok {
			now := time.Now().Unix()
			const expiresIn = 3600
			c.JSON(http.StatusOK, gin.H{
				"access_token":  sk,
				"refresh_token": rt,
				"id_token":      agyDirectVirtualIDToken(now, expiresIn),
				"expires_in":    expiresIn,
				"token_type":    "Bearer",
				"scope":         "openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile https://www.googleapis.com/auth/cloud-platform",
			})
			return
		}
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_grant", "error_description": "unmanaged refresh_token"})
		return
	}

	if (targetHost == "openidconnect.googleapis.com" || targetHost == "www.googleapis.com") &&
		(pathOnly == "/v1/userinfo" || pathOnly == "/oauth2/v2/userinfo" || pathOnly == "/oauth2/v3/userinfo") {
		if _, ok := s.authenticateAgyDirectRequest(c); !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"id":             "100000000000000000001",
			"sub":            "100000000000000000001",
			"email":          agyDirectVirtualEmail,
			"verified_email": true,
			"email_verified": true,
			"name":           agyDirectVirtualName,
			"given_name":     "AGY",
			"family_name":    "Pool",
			"picture":        "https://lh3.googleusercontent.com/a/default-user=s96-c",
		})
		return
	}

	sk, ok := s.authenticateAgyDirectRequest(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": 401, "message": "Invalid or missing gateway sk credential"}})
		return
	}

	preferredSlot := strings.TrimSpace(c.GetHeader("X-Agy-Slot"))
	if preferredSlot == "" {
		preferredSlot = gw.pinnedSlotForSK(sk)
	}
	strictSlot := strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Agy-Slot-Strict")), "true")
	var candidates []*agyDirectSlot
	if strictSlot && preferredSlot != "" && !strings.EqualFold(preferredSlot, "auto") {
		sl, found := gw.pickStrictSlot(s, preferredSlot)
		if !found {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": 404, "message": "Requested agy slot not found"}})
			return
		}
		candidates = []*agyDirectSlot{sl}
	} else {
		candidates = gw.pickCandidates(s, preferredSlot)
	}
	if len(candidates) == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": 503, "message": "No available server agy accounts"}})
		return
	}

	const maxBodyBytes = 128 << 20
	bodyBytes, errRead := io.ReadAll(io.LimitReader(c.Request.Body, maxBodyBytes+1))
	if errRead != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": 400, "message": "Failed to read request body"}})
		return
	}
	if len(bodyBytes) > maxBodyBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": 413, "message": "Request body exceeds 128MB limit"}})
		return
	}

	// Strip sk from ?key= query if present
	rawQuery := c.Request.URL.RawQuery
	if rawQuery != "" {
		q := c.Request.URL.Query()
		if q.Get("key") == sk {
			q.Del("key")
			rawQuery = q.Encode()
		}
	}
	targetURL := "https://" + targetHost + pathOnly
	if rawQuery != "" {
		targetURL += "?" + rawQuery
	}

	gw.totalRequests.Add(1)
	maxAttempts := 3
	if len(candidates) < maxAttempts {
		maxAttempts = len(candidates)
	}

	lastErr := "upstream unavailable"
	for attempt := 0; attempt < maxAttempts; attempt++ {
		sl := candidates[attempt]
		gw.mu.Lock()
		needsRefresh := sl.AccessToken == "" || (!sl.ExpiresAt.IsZero() && time.Until(sl.ExpiresAt) < 120*time.Second)
		gw.mu.Unlock()
		if needsRefresh {
			_ = gw.refreshSlotToken(c.Request.Context(), sl)
		}

		resp, errDo := doAgyUpstreamRequest(c.Request.Context(), gw, sl, c.Request.Method, targetURL, targetHost, c.Request.Header, bodyBytes)
		if errDo != nil {
			lastErr = errDo.Error()
			gw.mu.Lock()
			sl.ErrCount++
			sl.CooldownUntil = time.Now().Add(30 * time.Second)
			gw.mu.Unlock()
			continue
		}

		if resp.StatusCode == http.StatusUnauthorized && attempt < maxAttempts-1 {
			_ = resp.Body.Close()
			if gw.refreshSlotToken(c.Request.Context(), sl) {
				respRetry, errRetry := doAgyUpstreamRequest(c.Request.Context(), gw, sl, c.Request.Method, targetURL, targetHost, c.Request.Header, bodyBytes)
				if errRetry == nil && respRetry.StatusCode != http.StatusUnauthorized && respRetry.StatusCode != http.StatusTooManyRequests {
					streamAgyUpstreamResponse(c, gw, sl, respRetry)
					return
				}
				if respRetry != nil {
					_ = respRetry.Body.Close()
				}
			}
			gw.mu.Lock()
			sl.ErrCount++
			sl.CooldownUntil = time.Now().Add(agyDirectCooldownDuration)
			gw.mu.Unlock()
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			gw.mu.Lock()
			sl.CooldownUntil = time.Now().Add(agyDirectCooldownDuration)
			gw.mu.Unlock()
			if attempt < maxAttempts-1 {
				_ = resp.Body.Close()
				gw.mu.Lock()
				sl.ErrCount++
				gw.mu.Unlock()
				continue
			}
		}

		streamAgyUpstreamResponse(c, gw, sl, resp)
		return
	}

	c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": 502, "message": lastErr}})
}

func doAgyUpstreamRequest(
	ctx context.Context,
	gw *agyDirectGateway,
	sl *agyDirectSlot,
	method string,
	targetURL string,
	targetHost string,
	inHeaders http.Header,
	body []byte,
) (*http.Response, error) {
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, err
	}
	for k, vals := range inHeaders {
		kl := strings.ToLower(k)
		if _, hop := agyDirectHopByHopHeaders[kl]; hop {
			continue
		}
		if kl == "x-original-host" || kl == "x-agy-target-host" || kl == "x-agy-sk" || kl == "x-api-key" || kl == "x-goog-api-key" || kl == "x-real-ip" || kl == "x-forwarded-for" || kl == "x-forwarded-proto" || kl == "authorization" {
			continue
		}
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.Host = targetHost
	gw.mu.Lock()
	at := sl.AccessToken
	gw.mu.Unlock()
	req.Header.Set("Authorization", "Bearer "+at)

	client, errClient := gw.httpClientForProxy(sl.ProxyURL)
	if errClient != nil {
		return nil, errClient
	}
	return client.Do(req)
}

func streamAgyUpstreamResponse(c *gin.Context, gw *agyDirectGateway, sl *agyDirectSlot, resp *http.Response) {
	defer resp.Body.Close()

	gw.mu.Lock()
	if resp.StatusCode < 400 {
		sl.OKCount++
	} else {
		sl.ErrCount++
	}
	gw.mu.Unlock()

	outHdr := c.Writer.Header()
	for k, vals := range resp.Header {
		if _, hop := agyDirectHopByHopHeaders[strings.ToLower(k)]; hop {
			continue
		}
		for _, v := range vals {
			outHdr.Add(k, v)
		}
	}
	c.Status(resp.StatusCode)

	flusher, canFlush := c.Writer.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, errRead := resp.Body.Read(buf)
		if n > 0 {
			if _, errWrite := c.Writer.Write(buf[:n]); errWrite != nil {
				break
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if errRead != nil {
			break
		}
	}
}
