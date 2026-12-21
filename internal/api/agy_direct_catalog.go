package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	log "github.com/sirupsen/logrus"
)

const (
	agyDirectCatalogCacheTTL = 60 * time.Second
	agyDirectEnumRangeStart  = 900
	agyDirectEnumRangeEnd    = 1550
)

type agyCatalogModelSpec struct {
	ID              string
	DisplayName     string
	Description     string
	ModelEnum       string
	ModelProvider   string
	APIProvider     string
	ConfigProvider  string
	TagTitle        string
	MaxTokens       int
	MaxOutputTokens int
	ThinkingLevel   int
	SupportsThink   bool
	SupportsImages  bool
	GroupKey        string
	GroupDisplay    string
	SortGroup       string
}

// agyCuratedServerModels lists new and multi-provider models hosted on CLIProxyAPI
// that are not returned by upstream Google Hub fetchAvailableModels.
var agyCuratedServerModels = []agyCatalogModelSpec{
	// Antigravity Helium & Orchestrators
	{ID: "gemini-helium-xhigh", DisplayName: "Gemini Helium (XHigh)", ModelEnum: "MODEL_PLACEHOLDER_M901", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 7, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-helium", GroupDisplay: "Gemini Helium", SortGroup: "Recommended"},
	{ID: "gemini-helium-high", DisplayName: "Gemini Helium (High)", ModelEnum: "MODEL_PLACEHOLDER_M902", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-helium", GroupDisplay: "Gemini Helium", SortGroup: "Recommended"},
	{ID: "gemini-helium-medium", DisplayName: "Gemini Helium (Medium)", ModelEnum: "MODEL_PLACEHOLDER_M903", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 2, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-helium", GroupDisplay: "Gemini Helium", SortGroup: "Recommended"},
	{ID: "gemini-helium-low", DisplayName: "Gemini Helium (Low)", ModelEnum: "MODEL_PLACEHOLDER_M904", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 1, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-helium", GroupDisplay: "Gemini Helium", SortGroup: "Recommended"},
	{ID: "gemini-pro-orchestrator", DisplayName: "Orchestrator (Carbon)", ModelEnum: "MODEL_PLACEHOLDER_M667", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, SortGroup: "Recommended"},
	{ID: "gemini-pro-orchestrator-neon", DisplayName: "Orchestrator (Neon)", ModelEnum: "MODEL_PLACEHOLDER_M905", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, SortGroup: "Recommended"},

	// Gemini 4 / 3.x fallback entries when upstream cache is empty
	{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", ModelEnum: "MODEL_PLACEHOLDER_M427", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-carbon", GroupDisplay: "Gemini 4 Carbon", SortGroup: "Recommended"},
	{ID: "gemini-4-carbon-medium", DisplayName: "Gemini 4 Carbon (Medium)", ModelEnum: "MODEL_PLACEHOLDER_M437", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 2, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-carbon", GroupDisplay: "Gemini 4 Carbon", SortGroup: "Recommended"},
	{ID: "gemini-4-carbon-low", DisplayName: "Gemini 4 Carbon (Low)", ModelEnum: "MODEL_PLACEHOLDER_M438", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 1, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-carbon", GroupDisplay: "Gemini 4 Carbon", SortGroup: "Recommended"},
	{ID: "gemini-4-neon-xhigh", DisplayName: "Gemini 4 Neon (XHigh)", ModelEnum: "MODEL_PLACEHOLDER_M468", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 7, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-neon", GroupDisplay: "Gemini 4 Neon", SortGroup: "Recommended"},
	{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", ModelEnum: "MODEL_PLACEHOLDER_M467", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-neon", GroupDisplay: "Gemini 4 Neon", SortGroup: "Recommended"},
	{ID: "gemini-4-neon-medium", DisplayName: "Gemini 4 Neon (Medium)", ModelEnum: "MODEL_PLACEHOLDER_M466", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 2, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-neon", GroupDisplay: "Gemini 4 Neon", SortGroup: "Recommended"},
	{ID: "gemini-4-neon-low", DisplayName: "Gemini 4 Neon (Low)", ModelEnum: "MODEL_PLACEHOLDER_M465", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 1, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-neon", GroupDisplay: "Gemini 4 Neon", SortGroup: "Recommended"},
	{ID: "gemini-4-hydrogen-xhigh", DisplayName: "Gemini 4 Hydrogen (XHigh)", ModelEnum: "MODEL_PLACEHOLDER_M906", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 7, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-hydrogen", GroupDisplay: "Gemini 4 Hydrogen", SortGroup: "Recommended"},
	{ID: "gemini-4-hydrogen-high", DisplayName: "Gemini 4 Hydrogen (High)", ModelEnum: "MODEL_PLACEHOLDER_M461", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-hydrogen", GroupDisplay: "Gemini 4 Hydrogen", SortGroup: "Recommended"},
	{ID: "gemini-4-hydrogen-medium", DisplayName: "Gemini 4 Hydrogen (Medium)", ModelEnum: "MODEL_PLACEHOLDER_M462", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 2, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-hydrogen", GroupDisplay: "Gemini 4 Hydrogen", SortGroup: "Recommended"},
	{ID: "gemini-4-hydrogen-low", DisplayName: "Gemini 4 Hydrogen (Low)", ModelEnum: "MODEL_PLACEHOLDER_M463", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", TagTitle: "New", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 1, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-hydrogen", GroupDisplay: "Gemini 4 Hydrogen", SortGroup: "Recommended"},
	{ID: "gemini-4-argon-high", DisplayName: "Gemini 4 Argon (High)", ModelEnum: "MODEL_PLACEHOLDER_M417", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-argon", GroupDisplay: "Gemini 4 Argon", SortGroup: "Recommended"},
	{ID: "gemini-4-argon-medium", DisplayName: "Gemini 4 Argon (Medium)", ModelEnum: "MODEL_PLACEHOLDER_M418", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 2, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-argon", GroupDisplay: "Gemini 4 Argon", SortGroup: "Recommended"},
	{ID: "gemini-4-argon-low", DisplayName: "Gemini 4 Argon (Low)", ModelEnum: "MODEL_PLACEHOLDER_M419", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", MaxTokens: 1048576, MaxOutputTokens: 65536, ThinkingLevel: 1, SupportsThink: true, SupportsImages: true, GroupKey: "gemini-4-argon", GroupDisplay: "Gemini 4 Argon", SortGroup: "Recommended"},
	{ID: "gemini-3.5-flash", DisplayName: "Gemini 3.5 Flash", ModelEnum: "MODEL_PLACEHOLDER_M907", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", MaxTokens: 1048576, MaxOutputTokens: 65536, SupportsThink: true, SupportsImages: true, SortGroup: "Recommended"},
	{ID: "gemini-3.1-pro-preview", DisplayName: "Gemini 3.1 Pro Preview", ModelEnum: "MODEL_PLACEHOLDER_M908", ModelProvider: "MODEL_PROVIDER_GOOGLE", APIProvider: "API_PROVIDER_GOOGLE_VERTEX", ConfigProvider: "GOOGLE", MaxTokens: 1048576, MaxOutputTokens: 65536, SupportsThink: true, SupportsImages: true, SortGroup: "Recommended"},

	// Claude 5.5
	{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", ModelEnum: "MODEL_PLACEHOLDER_M402", ModelProvider: "MODEL_PROVIDER_ANTHROPIC", APIProvider: "API_PROVIDER_ANTHROPIC_VERTEX", ConfigProvider: "ANTHROPIC", MaxTokens: 250000, MaxOutputTokens: 64000, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, GroupKey: "claude-opus-5-5", GroupDisplay: "Claude Opus 5.5", SortGroup: "Claude"},
	{ID: "claude-opus-5-5-medium", DisplayName: "Claude Opus 5.5 (Medium)", ModelEnum: "MODEL_PLACEHOLDER_M401", ModelProvider: "MODEL_PROVIDER_ANTHROPIC", APIProvider: "API_PROVIDER_ANTHROPIC_VERTEX", ConfigProvider: "ANTHROPIC", MaxTokens: 250000, MaxOutputTokens: 64000, ThinkingLevel: 2, SupportsThink: true, SupportsImages: true, GroupKey: "claude-opus-5-5", GroupDisplay: "Claude Opus 5.5", SortGroup: "Claude"},
	{ID: "claude-opus-5-5-low", DisplayName: "Claude Opus 5.5 (Low)", ModelEnum: "MODEL_PLACEHOLDER_M400", ModelProvider: "MODEL_PROVIDER_ANTHROPIC", APIProvider: "API_PROVIDER_ANTHROPIC_VERTEX", ConfigProvider: "ANTHROPIC", MaxTokens: 250000, MaxOutputTokens: 64000, ThinkingLevel: 1, SupportsThink: true, SupportsImages: true, GroupKey: "claude-opus-5-5", GroupDisplay: "Claude Opus 5.5", SortGroup: "Claude"},
	{ID: "claude-sonnet-5-5-high", DisplayName: "Claude Sonnet 5.5 (High)", ModelEnum: "MODEL_PLACEHOLDER_M405", ModelProvider: "MODEL_PROVIDER_ANTHROPIC", APIProvider: "API_PROVIDER_ANTHROPIC_VERTEX", ConfigProvider: "ANTHROPIC", MaxTokens: 250000, MaxOutputTokens: 64000, ThinkingLevel: 3, SupportsThink: true, SupportsImages: true, GroupKey: "claude-sonnet-5-5", GroupDisplay: "Claude Sonnet 5.5", SortGroup: "Claude"},
	{ID: "claude-sonnet-5-5-medium", DisplayName: "Claude Sonnet 5.5 (Medium)", ModelEnum: "MODEL_PLACEHOLDER_M404", ModelProvider: "MODEL_PROVIDER_ANTHROPIC", APIProvider: "API_PROVIDER_ANTHROPIC_VERTEX", ConfigProvider: "ANTHROPIC", MaxTokens: 250000, MaxOutputTokens: 64000, ThinkingLevel: 2, SupportsThink: true, SupportsImages: true, GroupKey: "claude-sonnet-5-5", GroupDisplay: "Claude Sonnet 5.5", SortGroup: "Claude"},
	{ID: "claude-sonnet-5-5-low", DisplayName: "Claude Sonnet 5.5 (Low)", ModelEnum: "MODEL_PLACEHOLDER_M403", ModelProvider: "MODEL_PROVIDER_ANTHROPIC", APIProvider: "API_PROVIDER_ANTHROPIC_VERTEX", ConfigProvider: "ANTHROPIC", MaxTokens: 250000, MaxOutputTokens: 64000, ThinkingLevel: 1, SupportsThink: true, SupportsImages: true, GroupKey: "claude-sonnet-5-5", GroupDisplay: "Claude Sonnet 5.5", SortGroup: "Claude"},

	// OpenAI GPT-6 / GPT-5.6 / Codex
	{ID: "gpt-6.3-astra", DisplayName: "GPT 6.3 Astra", ModelEnum: "MODEL_PLACEHOLDER_M920", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", TagTitle: "New", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6.2-astra", DisplayName: "GPT 6.2 Astra", ModelEnum: "MODEL_PLACEHOLDER_M921", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6.2-sol", DisplayName: "GPT 6.2 Sol", ModelEnum: "MODEL_PLACEHOLDER_M922", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6.1-sol", DisplayName: "GPT 6.1 Sol", ModelEnum: "MODEL_PLACEHOLDER_M923", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6.1-terra", DisplayName: "GPT 6.1 Terra", ModelEnum: "MODEL_PLACEHOLDER_M924", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6-astra", DisplayName: "GPT 6 Astra", ModelEnum: "MODEL_PLACEHOLDER_M925", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6-chat-thinking", DisplayName: "GPT 6 Chat Thinking", ModelEnum: "MODEL_PLACEHOLDER_M926", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6-luna", DisplayName: "GPT 6 Luna", ModelEnum: "MODEL_PLACEHOLDER_M927", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-6-sol", DisplayName: "GPT 6 Sol", ModelEnum: "MODEL_PLACEHOLDER_M928", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-5.6-sol", DisplayName: "GPT 5.6 Sol", ModelEnum: "MODEL_PLACEHOLDER_M929", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-5.6-luna", DisplayName: "GPT 5.6 Luna", ModelEnum: "MODEL_PLACEHOLDER_M930", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "gpt-5.6-terra", DisplayName: "GPT 5.6 Terra", ModelEnum: "MODEL_PLACEHOLDER_M931", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},
	{ID: "codex-auto-review", DisplayName: "Codex Auto Review", ModelEnum: "MODEL_PLACEHOLDER_M932", ModelProvider: "MODEL_PROVIDER_OPENAI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OPENAI", MaxTokens: 400000, MaxOutputTokens: 64000, SupportsThink: true, SupportsImages: true, SortGroup: "OpenAI GPT / Codex"},

	// DeepSeek, Coding & Domestic Flagships
	{ID: "deepseek-v4-pro", DisplayName: "DeepSeek V4 Pro", ModelEnum: "MODEL_PLACEHOLDER_M940", ModelProvider: "MODEL_PROVIDER_DEEPSEEK", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", TagTitle: "New", MaxTokens: 131072, MaxOutputTokens: 32768, SupportsThink: true, SortGroup: "Server Pool"},
	{ID: "deepseek-flash", DisplayName: "DeepSeek Flash", ModelEnum: "MODEL_PLACEHOLDER_M941", ModelProvider: "MODEL_PROVIDER_DEEPSEEK", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SupportsThink: true, SortGroup: "Server Pool"},
	{ID: "deepseek-3.2", DisplayName: "DeepSeek V3.2", ModelEnum: "MODEL_PLACEHOLDER_M942", ModelProvider: "MODEL_PROVIDER_DEEPSEEK", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SupportsThink: true, SortGroup: "Server Pool"},
	{ID: "qwen3-coder-next", DisplayName: "Qwen3 Coder Next", ModelEnum: "MODEL_PLACEHOLDER_M943", ModelProvider: "MODEL_PROVIDER_ANTIGRAVITY", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SortGroup: "Server Pool"},
	{ID: "glm-5.3", DisplayName: "GLM 5.3", ModelEnum: "MODEL_PLACEHOLDER_M944", ModelProvider: "MODEL_PROVIDER_GLM", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", TagTitle: "New", MaxTokens: 131072, MaxOutputTokens: 32768, SupportsThink: true, SortGroup: "Server Pool"},
	{ID: "glm-5", DisplayName: "GLM 5", ModelEnum: "MODEL_PLACEHOLDER_M945", ModelProvider: "MODEL_PROVIDER_GLM", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SortGroup: "Server Pool"},
	{ID: "minimax-m2.5", DisplayName: "MiniMax M2.5", ModelEnum: "MODEL_PLACEHOLDER_M946", ModelProvider: "MODEL_PROVIDER_ANTIGRAVITY", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SortGroup: "Server Pool"},
	{ID: "minimax-m2.1", DisplayName: "MiniMax M2.1", ModelEnum: "MODEL_PLACEHOLDER_M947", ModelProvider: "MODEL_PROVIDER_ANTIGRAVITY", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SortGroup: "Server Pool"},
	{ID: "kimi-k3", DisplayName: "Kimi K3", ModelEnum: "MODEL_PLACEHOLDER_M948", ModelProvider: "MODEL_PROVIDER_KIMI", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", TagTitle: "New", MaxTokens: 131072, MaxOutputTokens: 32768, SupportsThink: true, SortGroup: "Server Pool"},
	{ID: "sensenova-6.9-flash", DisplayName: "SenseNova 6.9 Flash", ModelEnum: "MODEL_PLACEHOLDER_M949", ModelProvider: "MODEL_PROVIDER_ANTIGRAVITY", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SortGroup: "Server Pool"},
	{ID: "sensenova-6.8-flash", DisplayName: "SenseNova 6.8 Flash", ModelEnum: "MODEL_PLACEHOLDER_M950", ModelProvider: "MODEL_PROVIDER_ANTIGRAVITY", APIProvider: "API_PROVIDER_OPENAI_VERTEX", ConfigProvider: "OTHER", MaxTokens: 131072, MaxOutputTokens: 32768, SortGroup: "Server Pool"},
}

func isAgyExcludedSpecialistModel(id string) bool {
	lower := strings.ToLower(strings.TrimSpace(id))
	if lower == "" || lower == "agy/default" || strings.HasPrefix(lower, "gapp/") {
		return true
	}
	for _, prefix := range []string{"bge-", "nodaroo-", "qwen3-asr", "qwen3-embedding", "qwen3-reranker", "sensevoice", "tts-", "kolors", "wan2.", "gpt-image-"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, sub := range []string{"embedding", "reranker", "whisper", "-tts", "edge-tts"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func agyTierRank(tier string) int {
	t := strings.ToLower(strings.TrimSpace(tier))
	switch {
	case strings.Contains(t, "ultra"):
		return 4
	case strings.Contains(t, "pro"):
		return 3
	case strings.Contains(t, "standard"):
		return 2
	case strings.Contains(t, "free"):
		return 1
	default:
		return 0
	}
}

func (g *agyDirectGateway) pickPaidCandidates(s *Server) []*agyDirectSlot {
	all := g.pickCandidates(s, "")
	if len(all) <= 1 {
		return all
	}
	sorted := make([]*agyDirectSlot, len(all))
	copy(sorted, all)
	now := time.Now()
	g.mu.Lock()
	sort.SliceStable(sorted, func(i, j int) bool {
		hi := !sorted[i].CooldownUntil.After(now)
		hj := !sorted[j].CooldownUntil.After(now)
		if hi != hj {
			return hi
		}
		ti := agyTierRank(sorted[i].DiscoveredTier)
		if ti == 0 {
			ti = agyTierRank(sorted[i].PlanType)
		}
		tj := agyTierRank(sorted[j].DiscoveredTier)
		if tj == 0 {
			tj = agyTierRank(sorted[j].PlanType)
		}
		if ti != tj {
			return ti > tj
		}
		return sorted[i].OKCount > sorted[j].OKCount
	})
	g.mu.Unlock()
	return sorted
}

func (g *agyDirectGateway) fetchUpstreamJSONCached(
	ctx context.Context,
	s *Server,
	cacheKind string,
	method string,
	targetHost string,
	path string,
	body []byte,
) map[string]any {
	g.mu.Lock()
	now := time.Now()
	if cacheKind == "fam" && g.cachedHubCatalog != nil && now.Sub(g.cachedHubCatalogAt) < agyDirectCatalogCacheTTL {
		out := cloneAnyMap(g.cachedHubCatalog)
		g.mu.Unlock()
		return out
	}
	if cacheKind == "fcfg" && g.cachedFetchConfig != nil && now.Sub(g.cachedFetchConfigAt) < agyDirectCatalogCacheTTL {
		out := cloneAnyMap(g.cachedFetchConfig)
		g.mu.Unlock()
		return out
	}
	g.mu.Unlock()

	candidates := g.pickPaidCandidates(s)
	if len(candidates) == 0 {
		return nil
	}
	targetURL := "https://" + targetHost + path
	if base := strings.TrimSpace(g.upstreamBaseURL); base != "" {
		targetURL = strings.TrimRight(base, "/") + path
	}
	hdr := make(http.Header)
	hdr.Set("User-Agent", misc.AntigravityUserAgent())
	hdr.Set("Accept", "application/json")
	if method == http.MethodPost {
		hdr.Set("Content-Type", "application/json")
	}
	if isAgyCloudCodeHost(targetHost) {
		hdr.Set("X-Aicode-Account-Track", "consumer")
	}

	maxTries := 4
	if len(candidates) < maxTries {
		maxTries = len(candidates)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	for i := 0; i < maxTries; i++ {
		sl := candidates[i]
		g.mu.Lock()
		needsRefresh := sl.AccessToken == "" || (!sl.ExpiresAt.IsZero() && time.Until(sl.ExpiresAt) < 120*time.Second)
		g.mu.Unlock()
		if needsRefresh {
			_ = g.refreshSlotToken(fetchCtx, sl)
		}
		resp, err := doAgyUpstreamRequest(fetchCtx, g, sl, method, targetURL, targetHost, hdr, body)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized {
			_ = resp.Body.Close()
			if g.refreshSlotToken(fetchCtx, sl) {
				resp, err = doAgyUpstreamRequest(fetchCtx, g, sl, method, targetURL, targetHost, hdr, body)
				if err != nil {
					continue
				}
			} else {
				continue
			}
		}
		raw, errRead := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		_ = resp.Body.Close()
		if errRead != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		var parsed map[string]any
		if json.Unmarshal(raw, &parsed) != nil || parsed == nil {
			continue
		}
		g.mu.Lock()
		if cacheKind == "fam" {
			g.cachedHubCatalog = cloneAnyMap(parsed)
			g.cachedHubCatalogAt = time.Now()
		} else if cacheKind == "fcfg" {
			g.cachedFetchConfig = cloneAnyMap(parsed)
			g.cachedFetchConfigAt = time.Now()
		}
		g.mu.Unlock()
		return parsed
	}
	return nil
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

type agyPoolQuotaSnapshot struct {
	AGYHealthy      int
	AGYTotal        int
	AGYFraction     float64
	ServerHealthy   int
	ServerTotal     int
	ServerFraction  float64
	ProviderFracs   map[string]float64
	ResetTimeRFC333 string
	SummaryDesc     string
}

func (s *Server) computeAgyPoolQuota() agyPoolQuotaSnapshot {
	gw := s.ensureAgyDirectGateway()
	pool := gw.summary(s)
	agyFrac := 1.0
	if pool.Total > 0 {
		agyFrac = float64(pool.Healthy) / float64(pool.Total)
	}
	provHealthy := make(map[string]int)
	provTotal := make(map[string]int)
	srvHealthy := 0
	srvTotal := 0
	if s != nil && s.handlers != nil && s.handlers.AuthManager != nil {
		for _, a := range s.handlers.AuthManager.List() {
			if a == nil {
				continue
			}
			prov := strings.ToLower(strings.TrimSpace(a.Provider))
			if prov == "" {
				prov = "other"
			}
			provTotal[prov]++
			srvTotal++
			if !a.Disabled && !a.Unavailable {
				provHealthy[prov]++
				srvHealthy++
			}
		}
	}
	if srvTotal == 0 {
		srvTotal = pool.Total
		srvHealthy = pool.Healthy
	}
	srvFrac := 1.0
	if srvTotal > 0 {
		srvFrac = float64(srvHealthy) / float64(srvTotal)
	}
	provFracs := make(map[string]float64, len(provTotal))
	for p, tot := range provTotal {
		if tot > 0 {
			provFracs[p] = float64(provHealthy[p]) / float64(tot)
		}
	}
	resetTime := time.Now().UTC().Add(5 * time.Hour).Format(time.RFC3339)
	desc := fmt.Sprintf("Server pool active: AGY %d/%d slots healthy, Total %d/%d credentials ready", pool.Healthy, pool.Total, srvHealthy, srvTotal)
	return agyPoolQuotaSnapshot{
		AGYHealthy:      pool.Healthy,
		AGYTotal:        pool.Total,
		AGYFraction:     agyFrac,
		ServerHealthy:   srvHealthy,
		ServerTotal:     srvTotal,
		ServerFraction:  srvFrac,
		ProviderFracs:   provFracs,
		ResetTimeRFC333: resetTime,
		SummaryDesc:     desc,
	}
}

func quotaFractionForModel(snap agyPoolQuotaSnapshot, modelID string) float64 {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case strings.HasPrefix(lower, "gemini-") || strings.HasPrefix(lower, "claude-") || strings.HasPrefix(lower, "agy/"):
		return snap.AGYFraction
	case strings.HasPrefix(lower, "gpt-") || strings.HasPrefix(lower, "codex-"):
		if f, ok := snap.ProviderFracs["codex"]; ok {
			return f
		}
		if f, ok := snap.ProviderFracs["openai"]; ok {
			return f
		}
		return snap.ServerFraction
	case strings.HasPrefix(lower, "deepseek-"):
		if f, ok := snap.ProviderFracs["deepseek"]; ok {
			return f
		}
		return snap.ServerFraction
	default:
		return snap.ServerFraction
	}
}

func defaultMimeTypesMap(supportsImages bool) map[string]bool {
	m := map[string]bool{
		"text/plain":       true,
		"text/markdown":    true,
		"text/csv":         true,
		"text/html":        true,
		"text/css":         true,
		"text/javascript":  true,
		"text/x-typescript": true,
		"text/x-python":    true,
		"text/xml":         true,
		"application/pdf":  true,
	}
	if supportsImages {
		m["image/png"] = true
		m["image/jpeg"] = true
		m["image/webp"] = true
		m["image/gif"] = true
	}
	return m
}

func inferModelProviderAndAPI(id string) (modelProv, apiProv, cfgProv, sortGroup string) {
	lower := strings.ToLower(id)
	switch {
	case strings.HasPrefix(lower, "claude-"):
		return "MODEL_PROVIDER_ANTHROPIC", "API_PROVIDER_ANTHROPIC_VERTEX", "ANTHROPIC", "Claude"
	case strings.HasPrefix(lower, "gemini-"):
		return "MODEL_PROVIDER_GOOGLE", "API_PROVIDER_GOOGLE_VERTEX", "GOOGLE", "Recommended"
	case strings.HasPrefix(lower, "gpt-") || strings.HasPrefix(lower, "codex-"):
		return "MODEL_PROVIDER_OPENAI", "API_PROVIDER_OPENAI_VERTEX", "OPENAI", "OpenAI GPT / Codex"
	case strings.HasPrefix(lower, "deepseek-"):
		return "MODEL_PROVIDER_DEEPSEEK", "API_PROVIDER_OPENAI_VERTEX", "OTHER", "Server Pool"
	case strings.HasPrefix(lower, "glm-"):
		return "MODEL_PROVIDER_GLM", "API_PROVIDER_OPENAI_VERTEX", "OTHER", "Server Pool"
	case strings.HasPrefix(lower, "kimi-"):
		return "MODEL_PROVIDER_KIMI", "API_PROVIDER_OPENAI_VERTEX", "OTHER", "Server Pool"
	default:
		return "MODEL_PROVIDER_ANTIGRAVITY", "API_PROVIDER_OPENAI_VERTEX", "OTHER", "Server Pool"
	}
}

func buildDynamicDisplayName(id string) string {
	parts := strings.Split(id, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		if strings.EqualFold(p, "gpt") || strings.EqualFold(p, "glm") || strings.EqualFold(p, "api") {
			parts[i] = strings.ToUpper(p)
		} else {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func (s *Server) collectEnrichedModelMap(ctx context.Context, snap agyPoolQuotaSnapshot) (map[string]any, map[string]any, []map[string]any, map[string]any) {
	gw := s.ensureAgyDirectGateway()
	base := gw.fetchUpstreamJSONCached(ctx, s, "fam", http.MethodPost, "daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", []byte(`{"project":"aicode-consumers"}`))
	if base == nil {
		base = map[string]any{}
	}

	models, _ := base["models"].(map[string]any)
	if models == nil {
		models = make(map[string]any)
	}

	// Track already-used placeholder enums so dynamic server models never collide.
	usedEnums := make(map[string]bool)
	for id, raw := range models {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if e, ok := m["model"].(string); ok && e != "" {
			usedEnums[e] = true
		}
		// Never surface disabled flags from a stale or single-account response.
		delete(m, "disabled")
		m["disabled"] = false
		frac := quotaFractionForModel(snap, id)
		m["quotaInfo"] = map[string]any{
			"remainingFraction": frac,
			"resetTime":         snap.ResetTimeRFC333,
		}
	}

	ensureEntry := func(spec agyCatalogModelSpec) {
		frac := quotaFractionForModel(snap, spec.ID)
		if existingRaw, exists := models[spec.ID]; exists {
			if em, ok := existingRaw.(map[string]any); ok {
				em["disabled"] = false
				if spec.DisplayName != "" {
					if disp, _ := em["displayName"].(string); disp == "" {
						em["displayName"] = spec.DisplayName
					}
				}
				if spec.TagTitle != "" {
					if tag, _ := em["tagTitle"].(string); tag == "" {
						em["tagTitle"] = spec.TagTitle
					}
				}
				em["quotaInfo"] = map[string]any{
					"remainingFraction": frac,
					"resetTime":         snap.ResetTimeRFC333,
				}
				return
			}
		}
		enumName := spec.ModelEnum
		if enumName == "" || usedEnums[enumName] {
			for n := agyDirectEnumRangeStart; n <= agyDirectEnumRangeEnd; n++ {
				cand := fmt.Sprintf("MODEL_PLACEHOLDER_M%d", n)
				if !usedEnums[cand] {
					enumName = cand
					break
				}
			}
		}
		usedEnums[enumName] = true
		entry := map[string]any{
			"displayName":        spec.DisplayName,
			"description":        spec.Description,
			"supportsImages":     spec.SupportsImages,
			"supportsThinking":   spec.SupportsThink,
			"recommended":        true,
			"maxTokens":          spec.MaxTokens,
			"maxOutputTokens":    spec.MaxOutputTokens,
			"quotaInfo":          map[string]any{"remainingFraction": frac, "resetTime": snap.ResetTimeRFC333},
			"model":              enumName,
			"apiProvider":        spec.APIProvider,
			"modelProvider":      spec.ModelProvider,
			"disabled":           false,
			"supportedMimeTypes": defaultMimeTypesMap(spec.SupportsImages),
			"vertexModelId":      spec.ID,
		}
		if spec.TagTitle != "" {
			entry["tagTitle"] = spec.TagTitle
		}
		if spec.ThinkingLevel > 0 {
			entry["thinkingLevel"] = spec.ThinkingLevel
		}
		models[spec.ID] = entry
	}

	// 1. Add all curated server models (including Helium, Orchestrators, GPT-6.x, DeepSeek, Qwen, GLM, Kimi).
	for _, spec := range agyCuratedServerModels {
		ensureEntry(spec)
	}

	// 2. Dynamically add any future chat model registered in CLIProxyAPI's global registry.
	regInfos := registry.GetGlobalRegistry().GetAvailableModelInfos()
	for _, info := range regInfos {
		if info == nil {
			continue
		}
		id := strings.TrimSpace(info.ID)
		id = strings.TrimPrefix(id, "agy/")
		if isAgyExcludedSpecialistModel(id) || isAgyExcludedSpecialistModel(info.ID) {
			continue
		}
		if _, exists := models[id]; exists {
			continue
		}
		mProv, aProv, cProv, sGroup := inferModelProviderAndAPI(id)
		disp := strings.TrimSpace(info.DisplayName)
		if disp == "" {
			disp = buildDynamicDisplayName(id)
		}
		maxTok := info.ContextLength
		if maxTok <= 0 {
			maxTok = 131072
		}
		maxOut := info.MaxCompletionTokens
		if maxOut <= 0 {
			maxOut = 32768
		}
		ensureEntry(agyCatalogModelSpec{
			ID:              id,
			DisplayName:     disp,
			Description:     "Server Pool · " + disp,
			ModelProvider:   mProv,
			APIProvider:     aProv,
			ConfigProvider:  cProv,
			TagTitle:        "New",
			MaxTokens:       maxTok,
			MaxOutputTokens: maxOut,
			SupportsThink:   info.Thinking != nil,
			SupportsImages:  mProv == "MODEL_PROVIDER_GOOGLE" || mProv == "MODEL_PROVIDER_ANTHROPIC" || mProv == "MODEL_PROVIDER_OPENAI",
			SortGroup:       sGroup,
		})
	}

	// 3. Build groupedModels for thinking-level pills.
	groupedModels := map[string]any{
		"gemini-4-carbon": map[string]any{
			"displayName": "Gemini 4 Carbon",
			"supportedThinkingLevels": []map[string]any{
				{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
				{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
				{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
			},
			"defaultThinkingSuffix": "medium",
		},
		"gemini-4-neon": map[string]any{
			"displayName": "Gemini 4 Neon",
			"supportedThinkingLevels": []map[string]any{
				{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
				{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
				{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
				{"thinkingSuffix": "xhigh", "thinkingDisplayName": "XHigh"},
			},
			"defaultThinkingSuffix": "medium",
		},
		"gemini-4-hydrogen": map[string]any{
			"displayName": "Gemini 4 Hydrogen",
			"supportedThinkingLevels": []map[string]any{
				{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
				{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
				{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
				{"thinkingSuffix": "xhigh", "thinkingDisplayName": "XHigh"},
			},
			"defaultThinkingSuffix": "high",
		},
		"gemini-helium": map[string]any{
			"displayName": "Gemini Helium",
			"supportedThinkingLevels": []map[string]any{
				{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
				{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
				{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
				{"thinkingSuffix": "xhigh", "thinkingDisplayName": "XHigh"},
			},
			"defaultThinkingSuffix": "high",
		},
		"gemini-4-argon": map[string]any{
			"displayName": "Gemini 4 Argon",
			"supportedThinkingLevels": []map[string]any{
				{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
				{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
				{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
			},
			"defaultThinkingSuffix": "medium",
		},
		"claude-opus-5-5": map[string]any{
			"displayName": "Claude Opus 5.5",
			"supportedThinkingLevels": []map[string]any{
				{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
				{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
				{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
			},
			"defaultThinkingSuffix": "medium",
		},
		"claude-sonnet-5-5": map[string]any{
			"displayName": "Claude Sonnet 5.5",
			"supportedThinkingLevels": []map[string]any{
				{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
				{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
				{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
			},
			"defaultThinkingSuffix": "medium",
		},
	}

	// 4. Build sorted agentModelSorts so App & IDE pickers group models cleanly.
	recIDs := []string{
		"gemini-4-carbon-medium", "gemini-4-carbon-high", "gemini-4-carbon-low",
		"gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-4-neon-medium", "gemini-4-neon-low",
		"gemini-4-hydrogen-high", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-low", "gemini-4-hydrogen-xhigh",
		"gemini-helium-high", "gemini-helium-xhigh", "gemini-helium-medium", "gemini-helium-low",
		"gemini-pro-orchestrator", "gemini-pro-orchestrator-neon",
		"gemini-4-argon-medium", "gemini-4-argon-high", "gemini-4-argon-low",
		"gemini-3.8-flash-medium", "gemini-3.8-flash-high", "gemini-3.8-flash-low",
		"gemini-3.5-flash", "gemini-3.1-pro-preview",
	}
	claudeIDs := []string{
		"claude-opus-5-5-high", "claude-opus-5-5-medium", "claude-opus-5-5-low",
		"claude-sonnet-5-5-high", "claude-sonnet-5-5-medium", "claude-sonnet-5-5-low",
	}
	openaiIDs := make([]string, 0)
	serverIDs := make([]string, 0)
	placed := make(map[string]bool)
	filterPresent := func(in []string) []string {
		out := make([]string, 0, len(in))
		for _, id := range in {
			if _, ok := models[id]; ok && !placed[id] {
				placed[id] = true
				out = append(out, id)
			}
		}
		return out
	}
	recIDs = filterPresent(recIDs)
	claudeIDs = filterPresent(claudeIDs)

	var remaining []string
	for id := range models {
		if !placed[id] && !isAgyExcludedSpecialistModel(id) {
			remaining = append(remaining, id)
		}
	}
	sort.Strings(remaining)
	for _, id := range remaining {
		lower := strings.ToLower(id)
		if strings.HasPrefix(lower, "tab_") || strings.Contains(lower, "image") || strings.Contains(lower, "flash-lite") {
			continue
		}
		if strings.HasPrefix(lower, "gpt-") || strings.HasPrefix(lower, "codex-") {
			openaiIDs = append(openaiIDs, id)
		} else if strings.HasPrefix(lower, "deepseek-") || strings.HasPrefix(lower, "glm-") ||
			strings.HasPrefix(lower, "kimi-") || strings.HasPrefix(lower, "qwen") ||
			strings.HasPrefix(lower, "minimax-") || strings.HasPrefix(lower, "sensenova-") {
			serverIDs = append(serverIDs, id)
		}
	}

	groups := []map[string]any{
		{"displayName": "Gemini & Orchestrator", "modelIds": recIDs},
	}
	if len(claudeIDs) > 0 {
		groups = append(groups, map[string]any{"displayName": "Claude", "modelIds": claudeIDs})
	}
	if len(openaiIDs) > 0 {
		groups = append(groups, map[string]any{"displayName": "OpenAI GPT / Codex", "modelIds": openaiIDs})
	}
	if len(serverIDs) > 0 {
		groups = append(groups, map[string]any{"displayName": "DeepSeek & Server Pool", "modelIds": serverIDs})
	}
	sorts := []map[string]any{
		{"displayName": "Recommended", "groups": groups},
	}

	return base, models, sorts, groupedModels
}

func (s *Server) buildEnrichedFetchAvailableModelsResponse(ctx context.Context) map[string]any {
	snap := s.computeAgyPoolQuota()
	base, models, sorts, grouped := s.collectEnrichedModelMap(ctx, snap)
	base["models"] = models
	base["groupedModels"] = grouped
	base["agentModelSorts"] = sorts
	if defID, _ := base["defaultAgentModelId"].(string); defID == "" {
		base["defaultAgentModelId"] = "gemini-4-carbon-medium"
	}
	if _, ok := base["tieredModelIds"]; !ok {
		base["tieredModelIds"] = map[string]any{
			"flashLite": []string{"gemini-3.5-flash-lite", "gemini-3.1-flash-lite"},
			"flash":     []string{"gemini-4-hydrogen-medium"},
			"pro":       []string{"gemini-4-carbon-medium"},
		}
	}
	return base
}

func (s *Server) buildEnrichedFetchConfigResponse(ctx context.Context) map[string]any {
	gw := s.ensureAgyDirectGateway()
	snap := s.computeAgyPoolQuota()
	cfg := gw.fetchUpstreamJSONCached(ctx, s, "fcfg", http.MethodGet, "aicode.googleapis.com", "/v1alpha:fetchConfig", nil)
	if cfg == nil {
		cfg = map[string]any{}
	}

	// Enable orchestrator model selection in-place inside experimentConfig.experimentFlags.
	expCfg, _ := cfg["experimentConfig"].(map[string]any)
	if expCfg == nil {
		expCfg = map[string]any{}
		cfg["experimentConfig"] = expCfg
	}
	var flags []any
	if existingFlags, ok := expCfg["experimentFlags"].([]any); ok {
		flags = existingFlags
	}
	foundOrch := false
	for _, f := range flags {
		if fm, ok := f.(map[string]any); ok {
			if name, _ := fm["name"].(string); name == "enable-orchestrator-model-selection" {
				fm["boolValue"] = true
				foundOrch = true
			}
		}
	}
	if !foundOrch {
		flags = append(flags, map[string]any{
			"name":      "enable-orchestrator-model-selection",
			"boolValue": true,
		})
	}
	expCfg["experimentFlags"] = flags

	// Collect existing experiences and clear disabled flags.
	var experiences []any
	if exps, ok := cfg["availableExperiences"].([]any); ok {
		experiences = exps
	}
	expByName := make(map[string]map[string]any, len(experiences))
	for _, item := range experiences {
		em, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := em["name"].(string)
		if strings.HasSuffix(name, "-disabled") {
			clean := strings.TrimSuffix(name, "-disabled")
			em["name"] = clean
			name = clean
		}
		if sc, ok := em["surfaceConfig"].(map[string]any); ok {
			sc["disabled"] = false
		}
		if name != "" {
			expByName[name] = em
		}
	}

	// Ensure all enriched server models are present as enabled experiences.
	_, models, sorts, _ := s.collectEnrichedModelMap(ctx, snap)
	agentNames := make([]string, 0, 64)
	seenAgent := make(map[string]bool)
	addAgentName := func(n string) {
		if n != "" && !seenAgent[n] {
			seenAgent[n] = true
			agentNames = append(agentNames, n)
		}
	}

	if len(sorts) > 0 {
		if groups, ok := sorts[0]["groups"].([]map[string]any); ok {
			for _, grp := range groups {
				ids, _ := grp["modelIds"].([]string)
				for _, id := range ids {
					mRaw, ok := models[id]
					if !ok {
						continue
					}
					mm, _ := mRaw.(map[string]any)
					if _, exists := expByName[id]; !exists {
						disp, _ := mm["displayName"].(string)
						enumName, _ := mm["model"].(string)
						if enumName == "" {
							continue
						}
						_, _, cfgProv, _ := inferModelProviderAndAPI(id)
						maxTok := 131072
						if v, ok := mm["maxTokens"].(int); ok && v > 0 {
							maxTok = v
						} else if vf, ok := mm["maxTokens"].(float64); ok && vf > 0 {
							maxTok = int(vf)
						}
						maxOut := 32768
						if v, ok := mm["maxOutputTokens"].(int); ok && v > 0 {
							maxOut = v
						} else if vf, ok := mm["maxOutputTokens"].(float64); ok && vf > 0 {
							maxOut = int(vf)
						}
						features := []string{"FUNCTION_CALLING"}
						if si, _ := mm["supportsImages"].(bool); si {
							features = append(features, "IMAGE_INPUT")
						}
						if st, _ := mm["supportsThinking"].(bool); st {
							features = append(features, "THINKING")
						}
						newExp := map[string]any{
							"name": id,
							"model": map[string]any{
								"modelId":           id,
								"modelName":         "models/" + id,
								"displayName":       disp,
								"baseModelId":       id,
								"modelProvider":     cfgProv,
								"supportedFeatures": features,
								"inputTokenLimit":   maxTok,
								"outputTokenLimit":  maxOut,
								"generationConfig": map[string]any{
									"maxOutputTokens": maxOut,
								},
							},
							"surfaceConfig": map[string]any{
								"clientModelEnumName": enumName,
								"disabled":            false,
							},
						}
						experiences = append(experiences, newExp)
						expByName[id] = newExp
					}
					addAgentName(id)
				}
			}
		}
	}

	surfaceCfg, _ := cfg["agySurfaceConfig"].(map[string]any)
	if surfaceCfg == nil {
		surfaceCfg = map[string]any{}
		cfg["agySurfaceConfig"] = surfaceCfg
	}
	surfaceCfg["agentExperiences"] = map[string]any{
		"experienceNames": agentNames,
	}
	cfg["availableExperiences"] = experiences
	return cfg
}

func (s *Server) buildServerPoolQuotaGroups(snap agyPoolQuotaSnapshot) []map[string]any {
	return []map[string]any{
		{
			"displayName": "Gemini Models (Server Pool)",
			"description": fmt.Sprintf("AGY Pool %d/%d slots healthy", snap.AGYHealthy, snap.AGYTotal),
			"buckets": []map[string]any{
				{
					"bucketId":          "gemini-weekly",
					"displayName":       "Weekly Limit",
					"description":       fmt.Sprintf("Server AGY Pool (%d/%d ready)", snap.AGYHealthy, snap.AGYTotal),
					"window":            "weekly",
					"remainingFraction": snap.AGYFraction,
					"disabled":          false,
					"resetTime":         snap.ResetTimeRFC333,
				},
				{
					"bucketId":          "gemini-5h",
					"displayName":       "5-Hour Limit",
					"description":       fmt.Sprintf("Server AGY Pool (%d/%d ready)", snap.AGYHealthy, snap.AGYTotal),
					"window":            "5h",
					"remainingFraction": snap.AGYFraction,
					"disabled":          false,
					"resetTime":         snap.ResetTimeRFC333,
				},
			},
		},
		{
			"displayName": "Claude, GPT & Server Pool Models",
			"description": fmt.Sprintf("Server Pool %d/%d credentials healthy", snap.ServerHealthy, snap.ServerTotal),
			"buckets": []map[string]any{
				{
					"bucketId":          "3p-weekly",
					"displayName":       "Weekly Limit",
					"description":       fmt.Sprintf("Multi-Provider Server Pool (%d/%d ready)", snap.ServerHealthy, snap.ServerTotal),
					"window":            "weekly",
					"remainingFraction": snap.ServerFraction,
					"disabled":          false,
					"resetTime":         snap.ResetTimeRFC333,
				},
				{
					"bucketId":          "3p-5h",
					"displayName":       "5-Hour Limit",
					"description":       fmt.Sprintf("Multi-Provider Server Pool (%d/%d ready)", snap.ServerHealthy, snap.ServerTotal),
					"window":            "5h",
					"remainingFraction": snap.ServerFraction,
					"disabled":          false,
					"resetTime":         snap.ResetTimeRFC333,
				},
			},
		},
	}
}

func (s *Server) handleAgyDirectCatalogOrQuota(c *gin.Context, targetHost, pathOnly string) bool {
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Agy-Quota-Single-Slot")), "true") {
		return false
	}
	ctx := c.Request.Context()

	switch {
	case isAgyCloudCodeHost(targetHost) && pathOnly == "/v1internal:fetchAvailableModels" && c.Request.Method == http.MethodPost:
		payload := s.buildEnrichedFetchAvailableModelsResponse(ctx)
		log.Debugf("agy-direct: served enriched fetchAvailableModels models=%d", len(payload["models"].(map[string]any)))
		c.JSON(http.StatusOK, payload)
		return true

	case targetHost == "aicode.googleapis.com" && pathOnly == "/v1alpha:fetchConfig" && c.Request.Method == http.MethodGet:
		payload := s.buildEnrichedFetchConfigResponse(ctx)
		c.JSON(http.StatusOK, payload)
		return true

	case isAgyCloudCodeHost(targetHost) && pathOnly == "/v1internal:retrieveUserQuotaSummary" && c.Request.Method == http.MethodPost:
		snap := s.computeAgyPoolQuota()
		groups := s.buildServerPoolQuotaGroups(snap)
		flatBuckets := make([]map[string]any, 0, 4)
		for _, g := range groups {
			if bs, ok := g["buckets"].([]map[string]any); ok {
				flatBuckets = append(flatBuckets, bs...)
			}
		}
		// Exact RetrieveUserQuotaSummaryResponse schema: top-level buckets, groups, description.
		c.JSON(http.StatusOK, gin.H{
			"description": snap.SummaryDesc,
			"groups":      groups,
			"buckets":     flatBuckets,
		})
		return true

	case isAgyCloudCodeHost(targetHost) && pathOnly == "/v1internal:retrieveUserQuota" && c.Request.Method == http.MethodPost:
		snap := s.computeAgyPoolQuota()
		_, models, _, _ := s.collectEnrichedModelMap(ctx, snap)
		var ids []string
		for id := range models {
			if !isAgyExcludedSpecialistModel(id) {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		buckets := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			buckets = append(buckets, map[string]any{
				"modelId":           id,
				"tokenType":         "REQUESTS",
				"remainingFraction": quotaFractionForModel(snap, id),
				"resetTime":         snap.ResetTimeRFC333,
			})
		}
		c.JSON(http.StatusOK, gin.H{"buckets": buckets})
		return true

	case targetHost == "aicode.googleapis.com" && pathOnly == "/v1alpha:fetchQuotaStatus" && c.Request.Method == http.MethodGet:
		snap := s.computeAgyPoolQuota()
		_, models, _, _ := s.collectEnrichedModelMap(ctx, snap)
		var ids []string
		for id := range models {
			if !isAgyExcludedSpecialistModel(id) {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		buckets := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			disp := id
			if mm, ok := models[id].(map[string]any); ok {
				if d, _ := mm["displayName"].(string); d != "" {
					disp = d
				}
			}
			buckets = append(buckets, map[string]any{
				"remainingFraction": quotaFractionForModel(snap, id),
				"resetTime":         snap.ResetTimeRFC333,
				"model": map[string]any{
					"modelId":     id,
					"displayName": disp,
					"description": disp,
				},
			})
		}
		c.JSON(http.StatusOK, gin.H{
			"buckets": buckets,
			"quotaSummary": gin.H{
				"description": snap.SummaryDesc,
				"groups":      s.buildServerPoolQuotaGroups(snap),
			},
		})
		return true

	case targetHost == "aicode.googleapis.com" && pathOnly == "/v1alpha:fetchLicenses" && c.Request.Method == http.MethodGet:
		c.JSON(http.StatusOK, gin.H{
			"licenses": []gin.H{
				{
					"userTier":        "g1-pro-tier",
					"tierDisplayName": "Google AI Pro (Server Pool)",
				},
			},
		})
		return true
	}

	return false
}
