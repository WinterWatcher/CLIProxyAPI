package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestAuthFilesList_ExposesMetadataPlanType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager := coreauth.NewManager(nil, nil, nil)
	auths := []*coreauth.Auth{
		{
			ID:         "agy-ultra",
			FileName:   "agy-ultra.json",
			Provider:   "agy",
			Attributes: map[string]string{"runtime_only": "true"},
			Metadata: map[string]any{
				"email":     "ultra@example.com",
				"plan_type": " ultra ",
			},
		},
		{
			ID:         "agy-tier",
			FileName:   "agy-tier.json",
			Provider:   "agy",
			Attributes: map[string]string{"runtime_only": "true"},
			Metadata: map[string]any{
				"email": "tier@example.com",
				"tier":  "pro",
			},
		},
		{
			ID:         "agy-blank",
			FileName:   "agy-blank.json",
			Provider:   "agy",
			Attributes: map[string]string{"runtime_only": "true"},
			Metadata: map[string]any{
				"email":     "blank@example.com",
				"plan_type": "   ",
			},
		},
	}
	for _, auth := range auths {
		if _, errRegister := manager.Register(context.Background(), auth); errRegister != nil {
			t.Fatalf("failed to register auth %s: %v", auth.ID, errRegister)
		}
	}

	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: t.TempDir()}, manager)

	for _, v8 := range []bool{false, true} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		target := "/v0/management/auth-files"
		if v8 {
			target = "/v8/management/credentials"
			ctx.Set(ConfigV8ContextKey, true)
		}
		ctx.Request = httptest.NewRequest(http.MethodGet, target, nil)
		h.ListAuthFiles(ctx)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", target, rec.Code)
		}
		var resp struct {
			Files []map[string]any `json:"files"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s unmarshal error: %v", target, err)
		}
		byName := make(map[string]map[string]any, len(resp.Files))
		for _, f := range resp.Files {
			byName[f["name"].(string)] = f
		}
		if got := byName["agy-ultra.json"]["plan_type"]; got != "ultra" {
			t.Fatalf("%s ultra plan_type = %#v, want ultra", target, got)
		}
		if got := byName["agy-tier.json"]["plan_type"]; got != "pro" {
			t.Fatalf("%s tier plan_type = %#v, want pro", target, got)
		}
		if _, exists := byName["agy-blank.json"]["plan_type"]; exists {
			t.Fatalf("%s blank plan_type unexpectedly set", target)
		}
	}
}
