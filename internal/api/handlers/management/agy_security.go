package management

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

const (
	defaultAgyProxyMapPath   = "/etc/agy-account-proxies.conf"
	defaultAgyProxyMuxConfig = "/etc/agy-proxy-mux/config.json"
	defaultAgyPluginID       = "cliproxy-antigravity"
	defaultAgyBinaryPath     = "/usr/local/bin/agy"
	agyProbeTimeout          = 45 * time.Second
	agyModelsTimeout         = 15 * time.Second
	agyPortDialTimeout       = 250 * time.Millisecond
)

// AgyProxyMapEntry represents one line in /etc/agy-account-proxies.conf.
type AgyProxyMapEntry struct {
	AccountKey string `json:"account_key"`
	ProxyURL   string `json:"proxy_url"`
	ExitIP     string `json:"exit_ip"`
	NodeTag    string `json:"node_tag"`
}

// AgyProxySlot represents one dedicated local HTTP/mixed proxy port from sing-box mux config.
type AgyProxySlot struct {
	ProxyURL   string   `json:"proxy_url"`
	Listen     string   `json:"listen"`
	Port       int      `json:"port"`
	NodeTag    string   `json:"node_tag"`
	ExitIP     string   `json:"exit_ip"`
	Reachable  bool     `json:"reachable"`
	AssignedTo []string `json:"assigned_to"`
}

// AgyAccountSecurityInfo describes an agy account's isolation and proxy binding state.
type AgyAccountSecurityInfo struct {
	Name           string `json:"name"`
	ID             string `json:"id"`
	AccountKey     string `json:"account_key"`
	Email          string `json:"email"`
	Label          string `json:"label"`
	Home           string `json:"home"`
	Disabled       bool   `json:"disabled"`
	Status         string `json:"status"`
	StatusMessage  string `json:"status_message"`
	ProxyURL       string `json:"proxy_url"`
	ExitIP         string `json:"exit_ip"`
	NodeTag        string `json:"node_tag"`
	ProxyReachable bool   `json:"proxy_reachable"`
	ProxyConflict  bool   `json:"proxy_conflict"`
	SandboxEnabled bool   `json:"sandbox_enabled"`
	AuthIndex      string `json:"auth_index,omitempty"`
}

// AgySecuritySettings captures hardening controls across core routing and cliproxy-antigravity.
type AgySecuritySettings struct {
	RoutingStrategy            string `json:"routing_strategy"`
	MaxRetryCredentials        int    `json:"max_retry_credentials"`
	PluginID                   string `json:"plugin_id"`
	Mode                       string `json:"mode"`
	ACPMaxWorkers              int    `json:"acp_max_workers"`
	LimitsRefreshInterval      string `json:"limits_refresh_interval"`
	AutoDisableToS             bool   `json:"auto_disable_tos"`
	EnforceLimits              bool   `json:"enforce_limits"`
	ModelAPIMaxRetries         int    `json:"model_api_max_retries"`
	Sandbox                    bool   `json:"sandbox"`
	DangerouslySkipPermissions bool   `json:"dangerously_skip_permissions"`
	BinaryPath                 string `json:"binary_path"`
	ProxyMapFile               string `json:"proxy_map_file"`
	ProxyMuxConfig             string `json:"proxy_mux_config"`
}

// AgySecuritySummary summarizes isolation health across all agy accounts.
type AgySecuritySummary struct {
	TotalAccounts        int `json:"total_accounts"`
	ActiveAccounts       int `json:"active_accounts"`
	DisabledAccounts     int `json:"disabled_accounts"`
	BoundAccounts        int `json:"bound_accounts"`
	UniqueActiveProxies  int `json:"unique_active_proxies"`
	ConflictCount        int `json:"conflict_count"`
	HealthySlotCount     int `json:"healthy_slot_count"`
	TotalSlotCount       int `json:"total_slot_count"`
	SandboxHardenedCount int `json:"sandbox_hardened_count"`
}

// AgySecurityOverviewResponse is returned by GET /v0/management/agy-security/overview.
type AgySecurityOverviewResponse struct {
	Settings   AgySecuritySettings      `json:"settings"`
	Summary    AgySecuritySummary       `json:"summary"`
	ProxySlots []AgyProxySlot           `json:"proxy_slots"`
	Accounts   []AgyAccountSecurityInfo `json:"accounts"`
	CheckedAt  string                   `json:"checked_at"`
}

// AgyProbeAccountResult describes one live inference probe execution.
type AgyProbeAccountResult struct {
	Name         string `json:"name"`
	AccountKey   string `json:"account_key"`
	Email        string `json:"email"`
	ProxyURL     string `json:"proxy_url"`
	ExitIP       string `json:"exit_ip"`
	Model        string `json:"model"`
	Status       string `json:"status"` // alive | tos_violation | quota_exhausted | model_error | error
	Healthy      bool   `json:"healthy"`
	AutoDisabled bool   `json:"auto_disabled"`
	LatencyMs    int64  `json:"latency_ms"`
	Message      string `json:"message"`
	CheckedAt    string `json:"checked_at"`
}

type agyBindingUpdateRequest struct {
	Name     string `json:"name"`
	ProxyURL string `json:"proxy_url"`
	ExitIP   string `json:"exit_ip"`
	NodeTag  string `json:"node_tag"`
}

type agyProbeRequest struct {
	Name            string `json:"name"`
	Model           string `json:"model"`
	AutoDisableToS  *bool  `json:"auto_disable_tos"`
	IncludeDisabled bool   `json:"include_disabled"`
}

type agySettingsUpdateRequest struct {
	RoutingStrategy            *string `json:"routing_strategy"`
	MaxRetryCredentials        *int    `json:"max_retry_credentials"`
	Mode                       *string `json:"mode"`
	ACPMaxWorkers              *int    `json:"acp_max_workers"`
	LimitsRefreshInterval      *string `json:"limits_refresh_interval"`
	AutoDisableToS             *bool   `json:"auto_disable_tos"`
	EnforceLimits              *bool   `json:"enforce_limits"`
	ModelAPIMaxRetries         *int    `json:"model_api_max_retries"`
	Sandbox                    *bool   `json:"sandbox"`
	DangerouslySkipPermissions *bool   `json:"dangerously_skip_permissions"`
	SyncHomeSandbox            bool    `json:"sync_home_sandbox"`
}

var (
	agyProxyMapMu  sync.Mutex
	agyModelIDLine = regexp.MustCompile(`\b(gemini-[a-z0-9][a-z0-9._-]*|claude-[a-z0-9][a-z0-9._-]*|gpt-[a-z0-9][a-z0-9._-]*)\b`)
	// agyProbeCommandRunner can be overridden in unit tests.
	agyProbeCommandRunner = defaultRunAgyCommand
)

func agyProxyMapPath() string {
	if env := strings.TrimSpace(os.Getenv("AGY_PROXY_MAP_FILE")); env != "" {
		return env
	}
	return defaultAgyProxyMapPath
}

func agyProxyMuxConfigPath() string {
	if env := strings.TrimSpace(os.Getenv("AGY_PROXY_MUX_CONFIG")); env != "" {
		return env
	}
	return defaultAgyProxyMuxConfig
}

func isAgyAuth(auth *coreauth.Auth) bool {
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

func agyAccountKeyFromAuth(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	home := agyHomeFromAuth(auth)
	if home != "" {
		base := strings.TrimSpace(filepath.Base(filepath.Clean(home)))
		if base != "" && base != "." && base != "/" && base != `\` {
			return base
		}
	}
	email := agyEmailFromAuth(auth)
	if idx := strings.Index(email, "@"); idx > 0 {
		return strings.TrimSpace(email[:idx])
	}
	name := strings.TrimSpace(auth.FileName)
	if name == "" {
		name = strings.TrimSpace(auth.ID)
	}
	name = strings.TrimSuffix(filepath.Base(name), ".json")
	name = strings.TrimPrefix(name, "agy-")
	return strings.TrimSpace(name)
}

func agyEmailFromAuth(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Metadata != nil {
		if email, ok := auth.Metadata["email"].(string); ok && strings.TrimSpace(email) != "" {
			return strings.TrimSpace(email)
		}
	}
	if auth.Attributes != nil {
		if email := strings.TrimSpace(auth.Attributes["email"]); email != "" {
			return email
		}
	}
	return strings.TrimSpace(auth.Label)
}

func agyHomeFromAuth(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if auth.Metadata != nil {
		if home, ok := auth.Metadata["home"].(string); ok && strings.TrimSpace(home) != "" {
			return strings.TrimSpace(home)
		}
	}
	if auth.Attributes != nil {
		if home := strings.TrimSpace(auth.Attributes["home"]); home != "" {
			return home
		}
	}
	return ""
}

func agyProxyURLFromAuth(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if p := strings.TrimSpace(auth.ProxyURL); p != "" {
		return p
	}
	if auth.Metadata != nil {
		if p, ok := auth.Metadata["proxy_url"].(string); ok && strings.TrimSpace(p) != "" {
			return strings.TrimSpace(p)
		}
	}
	return ""
}

func readAgyProxyMap(path string) (map[string]AgyProxyMapEntry, error) {
	entries := make(map[string]AgyProxyMapEntry)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return entries, nil
		}
		return nil, err
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		entry := AgyProxyMapEntry{
			AccountKey: fields[0],
			ProxyURL:   fields[1],
		}
		if len(fields) >= 3 {
			entry.ExitIP = fields[2]
		}
		if len(fields) >= 4 {
			entry.NodeTag = strings.Join(fields[3:], " ")
		}
		entries[entry.AccountKey] = entry
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func upsertAgyProxyMapEntry(path string, entry AgyProxyMapEntry) error {
	agyProxyMapMu.Lock()
	defer agyProxyMapMu.Unlock()

	key := strings.TrimSpace(entry.AccountKey)
	if key == "" {
		return fmt.Errorf("account key is required")
	}
	entries, err := readAgyProxyMap(path)
	if err != nil {
		return err
	}
	proxyURL := strings.TrimSpace(entry.ProxyURL)
	if proxyURL == "" {
		delete(entries, key)
	} else {
		entry.AccountKey = key
		entry.ProxyURL = proxyURL
		entry.ExitIP = strings.TrimSpace(entry.ExitIP)
		entry.NodeTag = strings.TrimSpace(entry.NodeTag)
		entries[key] = entry
	}
	return writeAgyProxyMapLocked(path, entries)
}

func writeAgyProxyMapLocked(path string, entries map[string]AgyProxyMapEntry) error {
	if target, errLink := os.Readlink(path); errLink == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = filepath.Clean(target)
	} else if resolved, errEval := filepath.EvalSymlinks(path); errEval == nil {
		path = resolved
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	buf.WriteString("# Managed by CLIProxyAPI agy-security control plane\n")
	buf.WriteString("# Format: <account_local> <proxy_url> <exit_ip> <node_tag>\n")
	for _, k := range keys {
		e := entries[k]
		if strings.TrimSpace(e.ProxyURL) == "" {
			continue
		}
		parts := []string{e.AccountKey, e.ProxyURL}
		if e.ExitIP != "" {
			parts = append(parts, e.ExitIP)
			if e.NodeTag != "" {
				parts = append(parts, e.NodeTag)
			}
		} else if e.NodeTag != "" {
			parts = append(parts, "-", e.NodeTag)
		}
		buf.WriteString(strings.Join(parts, " "))
		buf.WriteByte('\n')
	}

	tmp, err := os.CreateTemp(dir, ".agy-account-proxies-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

type singBoxMuxConfig struct {
	Inbounds []struct {
		Type       string `json:"type"`
		Tag        string `json:"tag"`
		Listen     string `json:"listen"`
		ListenPort int    `json:"listen_port"`
	} `json:"inbounds"`
	Outbounds []struct {
		Tag    string `json:"tag"`
		Server string `json:"server"`
	} `json:"outbounds"`
	Route struct {
		Rules []struct {
			Inbound  any    `json:"inbound"`
			Outbound string `json:"outbound"`
		} `json:"rules"`
	} `json:"route"`
}

func loadAgyProxySlots(muxConfigPath string, mapEntries map[string]AgyProxyMapEntry) []AgyProxySlot {
	byProxyURL := make(map[string]*AgyProxySlot)
	outboundServer := make(map[string]string)
	inboundToOutbound := make(map[string]string)

	if data, err := os.ReadFile(muxConfigPath); err == nil {
		var parsed singBoxMuxConfig
		if errUnmarshal := json.Unmarshal(data, &parsed); errUnmarshal == nil {
			for _, ob := range parsed.Outbounds {
				if strings.TrimSpace(ob.Tag) != "" {
					outboundServer[strings.TrimSpace(ob.Tag)] = strings.TrimSpace(ob.Server)
				}
			}
			for _, rule := range parsed.Route.Rules {
				ob := strings.TrimSpace(rule.Outbound)
				if ob == "" {
					continue
				}
				switch v := rule.Inbound.(type) {
				case string:
					inboundToOutbound[strings.TrimSpace(v)] = ob
				case []any:
					for _, item := range v {
						if s, ok := item.(string); ok {
							inboundToOutbound[strings.TrimSpace(s)] = ob
						}
					}
				}
			}
			for _, inb := range parsed.Inbounds {
				if inb.ListenPort <= 0 {
					continue
				}
				listen := strings.TrimSpace(inb.Listen)
				if listen == "" || listen == "0.0.0.0" {
					listen = "127.0.0.1"
				}
				scheme := "http"
				if strings.EqualFold(strings.TrimSpace(inb.Type), "socks") {
					scheme = "socks5"
				}
				proxyURL := fmt.Sprintf("%s://%s:%d", scheme, listen, inb.ListenPort)
				nodeTag := inboundToOutbound[strings.TrimSpace(inb.Tag)]
				if nodeTag == "" {
					nodeTag = strings.TrimSpace(inb.Tag)
				}
				byProxyURL[proxyURL] = &AgyProxySlot{
					ProxyURL:   proxyURL,
					Listen:     listen,
					Port:       inb.ListenPort,
					NodeTag:    nodeTag,
					ExitIP:     outboundServer[nodeTag],
					AssignedTo: []string{},
				}
			}
		}
	}

	for _, entry := range mapEntries {
		proxyURL := strings.TrimSpace(entry.ProxyURL)
		if proxyURL == "" {
			continue
		}
		slot, exists := byProxyURL[proxyURL]
		if !exists {
			listen, port := extractHostPort(proxyURL)
			slot = &AgyProxySlot{
				ProxyURL:   proxyURL,
				Listen:     listen,
				Port:       port,
				NodeTag:    entry.NodeTag,
				ExitIP:     entry.ExitIP,
				AssignedTo: []string{},
			}
			byProxyURL[proxyURL] = slot
		} else {
			if entry.ExitIP != "" && entry.ExitIP != "-" {
				slot.ExitIP = entry.ExitIP
			}
			if entry.NodeTag != "" {
				slot.NodeTag = entry.NodeTag
			}
		}
	}

	slots := make([]AgyProxySlot, 0, len(byProxyURL))
	for _, slot := range byProxyURL {
		slots = append(slots, *slot)
	}
	sort.Slice(slots, func(i, j int) bool {
		if slots[i].Port != slots[j].Port {
			return slots[i].Port < slots[j].Port
		}
		return slots[i].ProxyURL < slots[j].ProxyURL
	})

	var wg sync.WaitGroup
	for idx := range slots {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slots[i].Reachable = checkProxyReachable(slots[i].ProxyURL)
		}(idx)
	}
	wg.Wait()

	return slots
}

func extractHostPort(rawProxy string) (string, int) {
	u, err := url.Parse(strings.TrimSpace(rawProxy))
	if err != nil || u.Host == "" {
		return "", 0
	}
	host, portStr, errSplit := net.SplitHostPort(u.Host)
	if errSplit != nil {
		return u.Host, 0
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func checkProxyReachable(rawProxy string) bool {
	host, port := extractHostPort(rawProxy)
	if host == "" || port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), agyPortDialTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func readAgyHomeSandboxEnabled(home string) bool {
	home = strings.TrimSpace(home)
	if home == "" {
		return false
	}
	settingsPath := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return false
	}
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return false
	}
	v, ok := obj["enableTerminalSandbox"].(bool)
	return ok && v
}

func syncAgyHomeSandboxSettings(home string, enableSandbox bool) error {
	home = strings.TrimSpace(home)
	if home == "" {
		return nil
	}
	settingsDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(settingsDir, 0o700); err != nil {
		return err
	}
	settingsPath := filepath.Join(settingsDir, "settings.json")
	obj := make(map[string]any)
	if data, err := os.ReadFile(settingsPath); err == nil && len(bytes.TrimSpace(data)) > 0 {
		_ = json.Unmarshal(data, &obj)
	}
	obj["enableTerminalSandbox"] = enableSandbox
	if enableSandbox {
		obj["toolPermission"] = "proceed-in-sandbox"
	}
	obj["notifications"] = false
	raw, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(settingsPath, raw, 0o600)
}

func (h *Handler) readAgySecuritySettings() AgySecuritySettings {
	cfg := h.configSnapshot()
	settings := AgySecuritySettings{
		RoutingStrategy:       "round-robin",
		PluginID:              defaultAgyPluginID,
		Mode:                  "acp",
		ACPMaxWorkers:         4,
		LimitsRefreshInterval: "15m",
		BinaryPath:            defaultAgyBinaryPath,
		ProxyMapFile:          agyProxyMapPath(),
		ProxyMuxConfig:        agyProxyMuxConfigPath(),
	}
	if cfg == nil {
		return settings
	}
	if s, ok := normalizeRoutingStrategy(cfg.Routing.Strategy); ok {
		settings.RoutingStrategy = s
	} else if strings.TrimSpace(cfg.Routing.Strategy) != "" {
		settings.RoutingStrategy = strings.TrimSpace(cfg.Routing.Strategy)
	}
	settings.MaxRetryCredentials = cfg.MaxRetryCredentials

	if item, exists := cfg.Plugins.Configs[defaultAgyPluginID]; exists {
		if obj, err := pluginConfigJSONObject(item); err == nil && obj != nil {
			if v, ok := obj["mode"].(string); ok && strings.TrimSpace(v) != "" {
				settings.Mode = strings.TrimSpace(v)
			}
			if v, ok := asInt(obj["acp_max_workers"]); ok {
				settings.ACPMaxWorkers = v
			}
			if v, ok := obj["limits_refresh_interval"].(string); ok && strings.TrimSpace(v) != "" {
				settings.LimitsRefreshInterval = strings.TrimSpace(v)
			}
			if v, ok := obj["auto_disable_tos"].(bool); ok {
				settings.AutoDisableToS = v
			}
			if v, ok := obj["enforce_limits"].(bool); ok {
				settings.EnforceLimits = v
			}
			if v, ok := asInt(obj["model_api_max_retries"]); ok {
				settings.ModelAPIMaxRetries = v
			}
			if v, ok := obj["sandbox"].(bool); ok {
				settings.Sandbox = v
			}
			if v, ok := obj["dangerously_skip_permissions"].(bool); ok {
				settings.DangerouslySkipPermissions = v
			}
			if v, ok := obj["binary_path"].(string); ok && strings.TrimSpace(v) != "" {
				settings.BinaryPath = strings.TrimSpace(v)
			}
		}
	}
	return settings
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		parsed, err := n.Int64()
		if err == nil {
			return int(parsed), true
		}
	}
	return 0, false
}

func (h *Handler) listAgyAuths() []*coreauth.Auth {
	if h == nil || h.authManager == nil {
		return nil
	}
	all := h.authManager.List()
	out := make([]*coreauth.Auth, 0)
	for _, a := range all {
		if isAgyAuth(a) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.Compare(out[i].FileName, out[j].FileName) < 0
	})
	return out
}

// GetAgySecurityOverview handles GET /v0/management/agy-security/overview.
func (h *Handler) GetAgySecurityOverview(c *gin.Context) {
	mapPath := agyProxyMapPath()
	muxPath := agyProxyMuxConfigPath()

	mapEntries, errMap := readAgyProxyMap(mapPath)
	if errMap != nil {
		log.Warnf("agy-security: failed reading proxy map %s: %v", mapPath, errMap)
		mapEntries = map[string]AgyProxyMapEntry{}
	}

	slots := loadAgyProxySlots(muxPath, mapEntries)
	slotByURL := make(map[string]*AgyProxySlot, len(slots))
	for i := range slots {
		slotByURL[slots[i].ProxyURL] = &slots[i]
	}

	auths := h.listAgyAuths()
	accounts := make([]AgyAccountSecurityInfo, 0, len(auths))
	activeProxyUsage := make(map[string]int)

	for _, auth := range auths {
		name := strings.TrimSpace(auth.FileName)
		if name == "" {
			name = strings.TrimSpace(auth.ID)
		}
		accountKey := agyAccountKeyFromAuth(auth)
		email := agyEmailFromAuth(auth)
		home := agyHomeFromAuth(auth)
		proxyURL := agyProxyURLFromAuth(auth)

		exitIP := ""
		nodeTag := ""
		if entry, ok := mapEntries[accountKey]; ok {
			if proxyURL == "" {
				proxyURL = entry.ProxyURL
			}
			exitIP = entry.ExitIP
			nodeTag = entry.NodeTag
		}
		reachable := false
		if slot, ok := slotByURL[proxyURL]; ok {
			reachable = slot.Reachable
			if exitIP == "" || exitIP == "-" {
				exitIP = slot.ExitIP
			}
			if nodeTag == "" {
				nodeTag = slot.NodeTag
			}
			slot.AssignedTo = append(slot.AssignedTo, accountKey)
		} else if proxyURL != "" {
			reachable = checkProxyReachable(proxyURL)
		}

		disabled := auth.Disabled || auth.Status == coreauth.StatusDisabled
		if !disabled && proxyURL != "" {
			activeProxyUsage[proxyURL]++
		}

		info := AgyAccountSecurityInfo{
			Name:           name,
			ID:             auth.ID,
			AccountKey:     accountKey,
			Email:          email,
			Label:          strings.TrimSpace(auth.Label),
			Home:           home,
			Disabled:       disabled,
			Status:         string(auth.Status),
			StatusMessage:  strings.TrimSpace(auth.StatusMessage),
			ProxyURL:       proxyURL,
			ExitIP:         exitIP,
			NodeTag:        nodeTag,
			ProxyReachable: reachable,
			SandboxEnabled: readAgyHomeSandboxEnabled(home),
			AuthIndex:      auth.EnsureIndex(),
		}
		accounts = append(accounts, info)
	}

	summary := AgySecuritySummary{
		TotalAccounts:  len(accounts),
		TotalSlotCount: len(slots),
	}
	for _, slot := range slots {
		if slot.Reachable {
			summary.HealthySlotCount++
		}
	}
	for i := range accounts {
		acc := &accounts[i]
		if acc.Disabled {
			summary.DisabledAccounts++
		} else {
			summary.ActiveAccounts++
			if acc.ProxyURL != "" && activeProxyUsage[acc.ProxyURL] > 1 {
				acc.ProxyConflict = true
				summary.ConflictCount++
			}
		}
		if acc.ProxyURL != "" {
			summary.BoundAccounts++
		}
		if acc.SandboxEnabled {
			summary.SandboxHardenedCount++
		}
	}
	summary.UniqueActiveProxies = len(activeProxyUsage)

	c.JSON(http.StatusOK, AgySecurityOverviewResponse{
		Settings:   h.readAgySecuritySettings(),
		Summary:    summary,
		ProxySlots: slots,
		Accounts:   accounts,
		CheckedAt:  time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *Handler) findAgyAuthByNameOrKey(name string) *coreauth.Auth {
	target := strings.TrimSpace(name)
	if target == "" {
		return nil
	}
	for _, auth := range h.listAgyAuths() {
		if auth.ID == target || auth.FileName == target || agyAccountKeyFromAuth(auth) == target || agyEmailFromAuth(auth) == target {
			return auth
		}
	}
	return nil
}

func (h *Handler) applyAgyProxyBinding(ctx context.Context, auth *coreauth.Auth, proxyURL, exitIP, nodeTag string) (*coreauth.Auth, error) {
	if h.authManager == nil {
		return nil, fmt.Errorf("core auth manager unavailable")
	}
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL != "" {
		u, errParse := url.Parse(proxyURL)
		if errParse != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("invalid proxy_url: %q", proxyURL)
		}
	}

	updated, committed, errModify := h.authManager.Modify(ctx, auth.ID, auth.RegistrationEpoch, func(current *coreauth.Auth) error {
		if current.Metadata == nil {
			current.Metadata = make(map[string]any)
		}
		if proxyURL == "" {
			delete(current.Metadata, "proxy_url")
			current.ProxyURL = ""
		} else {
			current.Metadata["proxy_url"] = proxyURL
			current.ProxyURL = proxyURL
		}
		current.UpdatedAt = time.Now()
		return nil
	})
	if errModify != nil {
		return nil, errModify
	}
	if !committed || updated == nil {
		return nil, fmt.Errorf("auth file not found")
	}
	if h.postAuthPersistHook != nil {
		if errHook := h.postAuthPersistHook(ctx, updated); errHook != nil {
			return nil, fmt.Errorf("post-auth persist hook failed: %w", errHook)
		}
	}

	if proxyURL != "" && (strings.TrimSpace(exitIP) == "" || strings.TrimSpace(nodeTag) == "") {
		mapEntries, _ := readAgyProxyMap(agyProxyMapPath())
		for _, slot := range loadAgyProxySlots(agyProxyMuxConfigPath(), mapEntries) {
			if slot.ProxyURL == proxyURL {
				if strings.TrimSpace(exitIP) == "" {
					exitIP = slot.ExitIP
				}
				if strings.TrimSpace(nodeTag) == "" {
					nodeTag = slot.NodeTag
				}
				break
			}
		}
	}

	accountKey := agyAccountKeyFromAuth(updated)
	if errSync := upsertAgyProxyMapEntry(agyProxyMapPath(), AgyProxyMapEntry{
		AccountKey: accountKey,
		ProxyURL:   proxyURL,
		ExitIP:     exitIP,
		NodeTag:    nodeTag,
	}); errSync != nil {
		return updated, fmt.Errorf("failed to update agy proxy map file: %w", errSync)
	}
	return updated, nil
}

// syncAgyProxyMapFromAuth keeps /etc/agy-account-proxies.conf aligned when proxy_url
// is edited through the generic PATCH /v0/management/auth-files/fields endpoint.
func syncAgyProxyMapFromAuth(auth *coreauth.Auth) {
	if !isAgyAuth(auth) {
		return
	}
	accountKey := agyAccountKeyFromAuth(auth)
	if accountKey == "" {
		return
	}
	proxyURL := agyProxyURLFromAuth(auth)
	mapPath := agyProxyMapPath()
	mapEntries, _ := readAgyProxyMap(mapPath)
	exitIP := ""
	nodeTag := ""
	if existing, ok := mapEntries[accountKey]; ok && existing.ProxyURL == proxyURL {
		exitIP = existing.ExitIP
		nodeTag = existing.NodeTag
	}
	if proxyURL != "" && (exitIP == "" || nodeTag == "") {
		for _, slot := range loadAgyProxySlots(agyProxyMuxConfigPath(), mapEntries) {
			if slot.ProxyURL == proxyURL {
				if exitIP == "" {
					exitIP = slot.ExitIP
				}
				if nodeTag == "" {
					nodeTag = slot.NodeTag
				}
				break
			}
		}
	}
	if err := upsertAgyProxyMapEntry(mapPath, AgyProxyMapEntry{
		AccountKey: accountKey,
		ProxyURL:   proxyURL,
		ExitIP:     exitIP,
		NodeTag:    nodeTag,
	}); err != nil {
		log.Warnf("agy-security: failed syncing proxy map for %s: %v", accountKey, err)
	}
}

// PutAgySecurityBinding handles PUT /v0/management/agy-security/binding.
func (h *Handler) PutAgySecurityBinding(c *gin.Context) {
	if h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	var req agyBindingUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	auth := h.findAgyAuthByNameOrKey(req.Name)
	if auth == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "agy auth account not found"})
		return
	}

	updated, err := h.applyAgyProxyBinding(c.Request.Context(), auth, req.ProxyURL, req.ExitIP, req.NodeTag)
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "invalid proxy_url") {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}

	name := strings.TrimSpace(updated.FileName)
	if name == "" {
		name = updated.ID
	}
	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"name":        name,
		"account_key": agyAccountKeyFromAuth(updated),
		"proxy_url":   agyProxyURLFromAuth(updated),
	})
}

// PostAgySecurityAutoAssign handles POST /v0/management/agy-security/auto-assign.
// Assigns unique available proxy slots to any agy account lacking a unique proxy URL.
func (h *Handler) PostAgySecurityAutoAssign(c *gin.Context) {
	if h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	mapEntries, _ := readAgyProxyMap(agyProxyMapPath())
	slots := loadAgyProxySlots(agyProxyMuxConfigPath(), mapEntries)
	if len(slots) == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "no proxy mux slots available in " + agyProxyMuxConfigPath()})
		return
	}

	auths := h.listAgyAuths()
	usedProxy := make(map[string]string)
	needsAssign := make([]*coreauth.Auth, 0)

	ordered := make([]*coreauth.Auth, 0, len(auths))
	for _, a := range auths {
		if !a.Disabled && a.Status != coreauth.StatusDisabled {
			ordered = append(ordered, a)
		}
	}
	for _, a := range auths {
		if a.Disabled || a.Status == coreauth.StatusDisabled {
			ordered = append(ordered, a)
		}
	}

	slotMap := make(map[string]AgyProxySlot, len(slots))
	for _, s := range slots {
		slotMap[s.ProxyURL] = s
	}

	for _, auth := range ordered {
		key := agyAccountKeyFromAuth(auth)
		currentProxy := agyProxyURLFromAuth(auth)
		if currentProxy == "" {
			if entry, ok := mapEntries[key]; ok {
				currentProxy = entry.ProxyURL
			}
		}
		if currentProxy != "" {
			if _, taken := usedProxy[currentProxy]; !taken {
				usedProxy[currentProxy] = key
				if agyProxyURLFromAuth(auth) == "" {
					s := slotMap[currentProxy]
					_, _ = h.applyAgyProxyBinding(c.Request.Context(), auth, currentProxy, s.ExitIP, s.NodeTag)
				}
				continue
			}
		}
		needsAssign = append(needsAssign, auth)
	}

	freeSlots := make([]AgyProxySlot, 0, len(slots))
	for _, s := range slots {
		if _, taken := usedProxy[s.ProxyURL]; !taken && s.Reachable {
			freeSlots = append(freeSlots, s)
		}
	}
	for _, s := range slots {
		if _, taken := usedProxy[s.ProxyURL]; !taken && !s.Reachable {
			freeSlots = append(freeSlots, s)
		}
	}

	type assignmentRecord struct {
		Name       string `json:"name"`
		AccountKey string `json:"account_key"`
		ProxyURL   string `json:"proxy_url"`
		ExitIP     string `json:"exit_ip"`
		NodeTag    string `json:"node_tag"`
	}
	assigned := make([]assignmentRecord, 0)
	unassigned := make([]string, 0)

	slotIdx := 0
	for _, auth := range needsAssign {
		if slotIdx >= len(freeSlots) {
			unassigned = append(unassigned, agyAccountKeyFromAuth(auth))
			continue
		}
		slot := freeSlots[slotIdx]
		slotIdx++
		if _, err := h.applyAgyProxyBinding(c.Request.Context(), auth, slot.ProxyURL, slot.ExitIP, slot.NodeTag); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("assign %s failed: %v", auth.FileName, err)})
			return
		}
		usedProxy[slot.ProxyURL] = agyAccountKeyFromAuth(auth)
		name := strings.TrimSpace(auth.FileName)
		if name == "" {
			name = auth.ID
		}
		assigned = append(assigned, assignmentRecord{
			Name:       name,
			AccountKey: agyAccountKeyFromAuth(auth),
			ProxyURL:   slot.ProxyURL,
			ExitIP:     slot.ExitIP,
			NodeTag:    slot.NodeTag,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"status":     "ok",
		"assigned":   assigned,
		"unassigned": unassigned,
	})
}

// PutAgySecuritySettings handles PUT /v0/management/agy-security/settings.
func (h *Handler) PutAgySecuritySettings(c *gin.Context) {
	var req agySettingsUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}

	if req.RoutingStrategy != nil {
		if _, ok := normalizeRoutingStrategy(*req.RoutingStrategy); !ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid routing_strategy"})
			return
		}
	}
	if req.LimitsRefreshInterval != nil && strings.TrimSpace(*req.LimitsRefreshInterval) != "" {
		if _, err := time.ParseDuration(strings.TrimSpace(*req.LimitsRefreshInterval)); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid limits_refresh_interval duration"})
			return
		}
	}
	if req.ACPMaxWorkers != nil && (*req.ACPMaxWorkers < 1 || *req.ACPMaxWorkers > 32) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "acp_max_workers must be between 1 and 32"})
		return
	}
	if req.MaxRetryCredentials != nil && (*req.MaxRetryCredentials < 0 || *req.MaxRetryCredentials > 16) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "max_retry_credentials must be between 0 and 16"})
		return
	}
	if req.ModelAPIMaxRetries != nil && (*req.ModelAPIMaxRetries < 0 || *req.ModelAPIMaxRetries > 5) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "model_api_max_retries must be between 0 and 5"})
		return
	}

	h.mu.Lock()
	if h.cfg == nil {
		h.mu.Unlock()
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "config unavailable"})
		return
	}

	if req.RoutingStrategy != nil {
		normalized, _ := normalizeRoutingStrategy(*req.RoutingStrategy)
		h.cfg.Routing.Strategy = normalized
	}
	if req.MaxRetryCredentials != nil {
		h.cfg.MaxRetryCredentials = *req.MaxRetryCredentials
	}

	ensurePluginConfigMap(h.cfg)
	item := h.cfg.Plugins.Configs[defaultAgyPluginID]
	node := pluginConfigNode(item)

	if req.Mode != nil && strings.TrimSpace(*req.Mode) != "" {
		setYAMLMappingValue(node, "mode", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: strings.TrimSpace(*req.Mode)})
	}
	if req.ACPMaxWorkers != nil {
		setYAMLMappingValue(node, "acp_max_workers", intYAMLNode(*req.ACPMaxWorkers))
	}
	if req.LimitsRefreshInterval != nil && strings.TrimSpace(*req.LimitsRefreshInterval) != "" {
		setYAMLMappingValue(node, "limits_refresh_interval", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: strings.TrimSpace(*req.LimitsRefreshInterval)})
	}
	if req.AutoDisableToS != nil {
		setYAMLMappingValue(node, "auto_disable_tos", boolYAMLNode(*req.AutoDisableToS))
	}
	if req.EnforceLimits != nil {
		setYAMLMappingValue(node, "enforce_limits", boolYAMLNode(*req.EnforceLimits))
	}
	if req.ModelAPIMaxRetries != nil {
		setYAMLMappingValue(node, "model_api_max_retries", intYAMLNode(*req.ModelAPIMaxRetries))
	}
	if req.Sandbox != nil {
		setYAMLMappingValue(node, "sandbox", boolYAMLNode(*req.Sandbox))
	}
	if req.DangerouslySkipPermissions != nil {
		setYAMLMappingValue(node, "dangerously_skip_permissions", boolYAMLNode(*req.DangerouslySkipPermissions))
	}

	updatedPluginCfg, errPlugin := pluginInstanceConfigFromNode(node)
	if errPlugin != nil {
		h.mu.Unlock()
		c.JSON(http.StatusBadRequest, gin.H{"error": errPlugin.Error()})
		return
	}
	h.cfg.Plugins.Configs[defaultAgyPluginID] = updatedPluginCfg

	cfgSnapshot, okSnapshot := h.saveConfigAndSnapshotLocked(c)
	h.mu.Unlock()
	if !okSnapshot {
		return
	}
	h.reloadConfigAfterManagementSaveAsync(c.Request.Context(), cfgSnapshot)

	syncedHomes := 0
	if req.SyncHomeSandbox {
		enableSandbox := true
		if req.Sandbox != nil {
			enableSandbox = *req.Sandbox
		}
		for _, auth := range h.listAgyAuths() {
			home := agyHomeFromAuth(auth)
			if home == "" {
				continue
			}
			if errSync := syncAgyHomeSandboxSettings(home, enableSandbox); errSync == nil {
				syncedHomes++
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"status":       "ok",
		"synced_homes": syncedHomes,
		"settings":     h.readAgySecuritySettings(),
	})
}

// PostAgySecurityProbe handles POST /v0/management/agy-security/probe.
func (h *Handler) PostAgySecurityProbe(c *gin.Context) {
	if h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	var req agyProbeRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
	}

	settings := h.readAgySecuritySettings()
	autoDisableToS := settings.AutoDisableToS
	if req.AutoDisableToS != nil {
		autoDisableToS = *req.AutoDisableToS
	}
	binaryPath := strings.TrimSpace(settings.BinaryPath)
	if binaryPath == "" {
		binaryPath = defaultAgyBinaryPath
	}

	targets := make([]*coreauth.Auth, 0)
	if strings.TrimSpace(req.Name) != "" {
		found := h.findAgyAuthByNameOrKey(req.Name)
		if found == nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "agy auth account not found"})
			return
		}
		targets = append(targets, found)
	} else {
		for _, auth := range h.listAgyAuths() {
			disabled := auth.Disabled || auth.Status == coreauth.StatusDisabled
			if disabled && !req.IncludeDisabled {
				continue
			}
			targets = append(targets, auth)
		}
	}

	mapEntries, _ := readAgyProxyMap(agyProxyMapPath())
	results := make([]AgyProbeAccountResult, len(targets))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup

	for idx, auth := range targets {
		wg.Add(1)
		go func(i int, target *coreauth.Auth) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			results[i] = h.probeSingleAgyAccount(c.Request.Context(), binaryPath, target, req.Model, autoDisableToS, mapEntries)
		}(idx, auth)
	}
	wg.Wait()

	aliveCount := 0
	tosCount := 0
	for _, r := range results {
		if r.Healthy {
			aliveCount++
		}
		if r.Status == "tos_violation" {
			tosCount++
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"status":      "ok",
		"total":       len(results),
		"alive_count": aliveCount,
		"tos_count":   tosCount,
		"results":     results,
	})
}

func (h *Handler) probeSingleAgyAccount(
	ctx context.Context,
	binaryPath string,
	auth *coreauth.Auth,
	requestedModel string,
	autoDisableToS bool,
	mapEntries map[string]AgyProxyMapEntry,
) AgyProbeAccountResult {
	start := time.Now()
	accountKey := agyAccountKeyFromAuth(auth)
	proxyURL := agyProxyURLFromAuth(auth)
	exitIP := ""
	if entry, ok := mapEntries[accountKey]; ok {
		if proxyURL == "" {
			proxyURL = entry.ProxyURL
		}
		exitIP = entry.ExitIP
	}

	name := strings.TrimSpace(auth.FileName)
	if name == "" {
		name = auth.ID
	}
	res := AgyProbeAccountResult{
		Name:       name,
		AccountKey: accountKey,
		Email:      agyEmailFromAuth(auth),
		ProxyURL:   proxyURL,
		ExitIP:     exitIP,
		CheckedAt:  time.Now().UTC().Format(time.RFC3339),
	}

	home := agyHomeFromAuth(auth)
	env := buildAgyProbeEnv(home, proxyURL)

	selectedModel := strings.TrimSpace(requestedModel)
	if selectedModel == "" {
		modelsCtx, cancelModels := context.WithTimeout(ctx, agyModelsTimeout)
		modelsOut, _ := agyProbeCommandRunner(modelsCtx, binaryPath, []string{"models"}, env)
		cancelModels()
		selectedModel = pickAgyProbeModel(modelsOut)
	}
	res.Model = selectedModel

	probeCtx, cancelProbe := context.WithTimeout(ctx, agyProbeTimeout)
	defer cancelProbe()
	out, errRun := agyProbeCommandRunner(probeCtx, binaryPath, []string{
		"-p", "Reply OK",
		"--model", selectedModel,
		"--output-format", "json",
		"--disable-telemetry",
	}, env)
	res.LatencyMs = time.Since(start).Milliseconds()

	status, msg := classifyAgyProbeOutput(out, errRun)
	res.Status = status
	res.Healthy = status == "alive"
	res.Message = msg

	if status == "tos_violation" && autoDisableToS && !auth.Disabled {
		updated, committed, errMod := h.authManager.Modify(ctx, auth.ID, auth.RegistrationEpoch, func(current *coreauth.Auth) error {
			applyAuthDisabledState(current, true)
			current.StatusMessage = "ToS violation detected by agy-security probe"
			if current.Metadata != nil {
				current.Metadata["disabled_reason"] = "tos_violation"
			}
			return nil
		})
		if errMod == nil && committed && updated != nil {
			res.AutoDisabled = true
			if h.postAuthPersistHook != nil {
				_ = h.postAuthPersistHook(ctx, updated)
			}
		}
	}

	return res
}

func buildAgyProbeEnv(home, proxyURL string) []string {
	env := make([]string, 0, len(os.Environ())+6)
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "HOME=") ||
			strings.HasPrefix(upper, "HTTP_PROXY=") ||
			strings.HasPrefix(upper, "HTTPS_PROXY=") ||
			strings.HasPrefix(upper, "ALL_PROXY=") {
			continue
		}
		env = append(env, kv)
	}
	if strings.TrimSpace(home) != "" {
		env = append(env, "HOME="+strings.TrimSpace(home))
	}
	if strings.TrimSpace(proxyURL) != "" {
		p := strings.TrimSpace(proxyURL)
		env = append(env,
			"HTTP_PROXY="+p,
			"HTTPS_PROXY="+p,
			"http_proxy="+p,
			"https_proxy="+p,
		)
	}
	return env
}

func pickAgyProbeModel(modelsOutput string) string {
	preferred := []string{
		"gemini-4-carbon-low",
		"gemini-4-hydrogen-low",
		"gemini-4-hydrogen-medium",
		"gemini-4-hydrogen-xhigh",
		"gemini-3.5-flash",
		"gemini-3-flash",
	}
	lower := strings.ToLower(modelsOutput)
	for _, candidate := range preferred {
		if strings.Contains(lower, candidate) {
			return candidate
		}
	}
	if match := agyModelIDLine.FindString(lower); match != "" {
		return match
	}
	return "gemini-4-carbon-low"
}

func classifyAgyProbeOutput(output string, runErr error) (string, string) {
	trimmed := strings.TrimSpace(output)
	lower := strings.ToLower(trimmed)

	if strings.Contains(lower, "violation of terms of service") ||
		strings.Contains(lower, "service has been disabled in this account") ||
		strings.Contains(lower, "account has been disabled") {
		return "tos_violation", truncateProbeMessage(trimmed, "Terms of Service violation")
	}
	if strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "quota exceeded") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "429") {
		return "quota_exhausted", truncateProbeMessage(trimmed, "Quota exhausted")
	}
	if strings.Contains(lower, "not found") && strings.Contains(lower, "model") {
		return "model_error", truncateProbeMessage(trimmed, "Model unavailable for account tier")
	}

	if runErr == nil {
		if trimmed == "" {
			return "alive", "OK"
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			if errVal, ok := parsed["error"]; ok && errVal != nil {
				errStr := fmt.Sprintf("%v", errVal)
				if strings.Contains(strings.ToLower(errStr), "terms of service") {
					return "tos_violation", truncateProbeMessage(errStr, "Terms of Service violation")
				}
				return "error", truncateProbeMessage(errStr, "Probe returned error")
			}
			for _, key := range []string{"response", "text", "result", "content"} {
				if val, ok := parsed[key].(string); ok && strings.TrimSpace(val) != "" {
					return "alive", truncateProbeMessage(val, "OK")
				}
			}
		}
		return "alive", truncateProbeMessage(trimmed, "OK")
	}

	msg := trimmed
	if msg == "" {
		msg = runErr.Error()
	}
	return "error", truncateProbeMessage(msg, runErr.Error())
}

func truncateProbeMessage(msg, fallback string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(msg, "\r\n", " "))
	clean = strings.ReplaceAll(clean, "\n", " ")
	if clean == "" {
		clean = fallback
	}
	if len(clean) > 220 {
		return clean[:220] + "..."
	}
	return clean
}

func defaultRunAgyCommand(ctx context.Context, binaryPath string, args []string, env []string) (string, error) {
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Env = env
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	err := cmd.Run()
	return combined.String(), err
}
