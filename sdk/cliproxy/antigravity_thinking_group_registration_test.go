package cliproxy

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestAntigravityThinkingGroupAutoRegistration(t *testing.T) {
	const catalogPayload = `{
		"models": {
			"custom-neon-low": {"model": "MODEL_CUSTOM_NEON_LOW", "maxTokens": 1048576, "maxOutputTokens": 65536},
			"custom-neon-medium": {"model": "MODEL_CUSTOM_NEON_MEDIUM", "maxTokens": 1048576, "maxOutputTokens": 65536},
			"custom-neon-high": {"model": "MODEL_CUSTOM_NEON_HIGH", "maxTokens": 1048576, "maxOutputTokens": 65536},
			"custom-neon-xhigh": {"model": "MODEL_CUSTOM_NEON_XHIGH", "maxTokens": 1048576, "maxOutputTokens": 65536},
			"claude-opus-5-5-medium": {"model": "MODEL_CLAUDE_OPUS_5_5_MEDIUM", "maxTokens": 200000, "maxOutputTokens": 64000},
			"claude-opus-5-5-high": {"model": "MODEL_CLAUDE_OPUS_5_5_HIGH", "maxTokens": 200000, "maxOutputTokens": 64000}
		},
		"groupedModels": {
			"custom-neon": {
				"supportedThinkingLevels": [
					{"thinkingSuffix": "low"},
					{"thinkingSuffix": "medium"},
					{"thinkingSuffix": "high"},
					{"thinkingSuffix": "xhigh"}
				]
			},
			"claude-opus-5-5": {
				"supportedThinkingLevels": [
					{"thinkingSuffix": "medium"},
					{"thinkingSuffix": "high"}
				]
			}
		}
	}`

	findModel := func(models []*registry.ModelInfo, id string) *registry.ModelInfo {
		for _, m := range models {
			if m != nil && m.ID == id {
				return m
			}
		}
		return nil
	}

	t.Run("registers_custom_base_group_and_skips_anthropic_group", func(t *testing.T) {
		resetAntigravityCapabilityCache()
		t.Cleanup(resetAntigravityCapabilityCache)

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(catalogPayload))
		}))
		defer server.Close()

		cfg := &config.Config{}
		mgr := coreauth.NewManager(nil, nil, nil)
		mgr.SetConfig(cfg)
		s := &Service{cfg: cfg, coreManager: mgr}

		acc := antigravityTestAuth(t.Name(), server.URL)
		acc.Metadata["expired"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		regAcc, errReg := mgr.Register(t.Context(), acc)
		if errReg != nil {
			t.Fatal(errReg)
		}
		t.Cleanup(func() { GlobalModelRegistry().UnregisterClient(regAcc.ID) })

		_, hints := s.probeAndRegisterAntigravityModels(t.Context(), regAcc, "antigravity", regAcc.RegistrationEpoch, GlobalModelRegistry().ClientRegistrationEpoch(regAcc.ID))
		models := s.antigravityModelsForHintsWithConfig(regAcc, hints, cfg)

		neon := findModel(models, "custom-neon")
		if neon == nil {
			t.Fatal("expected custom-neon base group model to be auto-registered")
		}
		if neon.SourceModelID != "custom-neon-medium" {
			t.Fatalf("custom-neon SourceModelID = %q, want custom-neon-medium", neon.SourceModelID)
		}
		if neon.Thinking == nil || !slices.Equal(neon.Thinking.Levels, []string{"medium", "high", "low", "xhigh"}) {
			t.Fatalf("custom-neon Thinking = %#v, want [medium high low xhigh]", neon.Thinking)
		}
		if !GlobalModelRegistry().ClientSupportsModel(regAcc.ID, "custom-neon") {
			t.Fatal("GlobalModelRegistry did not register custom-neon for client")
		}
		if findModel(models, "claude-opus-5-5") != nil {
			t.Fatal("claude-opus-5-5 must not be auto-registered on antigravity")
		}
		if findModel(models, "claude-opus-5-5-medium") == nil {
			t.Fatal("expected concrete claude-opus-5-5-medium to remain registered")
		}

		// Verify persisted hints round-trip preserves thinking_groups for cold-start hydration.
		projectID, _ := regAcc.Metadata["project_id"].(string)
		effectiveEP := effectiveAntigravityV1InternalEndpoint(regAcc)
		persistedVal := buildPersistedAntigravityCapabilityHintsValue(projectID, effectiveEP, hints)
		restored, okRestore := parsePersistedAntigravityCapabilityHints(map[string]any{
			antigravityPersistedHintsMetaKey: persistedVal,
		}, projectID, effectiveEP)
		if !okRestore {
			t.Fatal("parsePersistedAntigravityCapabilityHints() = false, want true")
		}
		restoredModels := s.antigravityModelsForHintsWithConfig(regAcc, restored, cfg)
		if findModel(restoredModels, "custom-neon") == nil {
			t.Fatal("expected persisted hints round-trip to synthesize custom-neon")
		}
	})

	t.Run("respects_excluded_models_and_explicit_oauth_aliases", func(t *testing.T) {
		resetAntigravityCapabilityCache()
		t.Cleanup(resetAntigravityCapabilityCache)

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(catalogPayload))
		}))
		defer server.Close()

		cfg := &config.Config{}
		mgr := coreauth.NewManager(nil, nil, nil)
		mgr.SetConfig(cfg)
		s := &Service{cfg: cfg, coreManager: mgr}

		acc := antigravityTestAuth(t.Name(), server.URL)
		acc.Metadata["expired"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		regAcc, errReg := mgr.Register(t.Context(), acc)
		if errReg != nil {
			t.Fatal(errReg)
		}
		t.Cleanup(func() { GlobalModelRegistry().UnregisterClient(regAcc.ID) })

		_, hints := s.probeAndRegisterAntigravityModels(t.Context(), regAcc, "antigravity", regAcc.RegistrationEpoch, GlobalModelRegistry().ClientRegistrationEpoch(regAcc.ID))

		// Excluding medium falls back to high as template variant.
		cfgExcludeMed := &config.Config{
			OAuthExcludedModels: map[string][]string{
				"antigravity": {"custom-neon-medium"},
			},
		}
		modelsExcludeMed := s.antigravityModelsForHintsWithConfig(regAcc, hints, cfgExcludeMed)
		neon := findModel(modelsExcludeMed, "custom-neon")
		if neon == nil {
			t.Fatal("expected custom-neon to remain available when only medium is excluded")
		}
		if neon.SourceModelID != "custom-neon-high" {
			t.Fatalf("SourceModelID = %q, want custom-neon-high", neon.SourceModelID)
		}
		if neon.Thinking == nil || slices.Contains(neon.Thinking.Levels, "medium") {
			t.Fatalf("excluded medium leaked into Thinking.Levels: %#v", neon.Thinking)
		}

		// Excluding the base group name suppresses it completely.
		cfgExcludeBase := &config.Config{
			OAuthExcludedModels: map[string][]string{
				"antigravity": {"custom-neon"},
			},
		}
		if findModel(s.antigravityModelsForHintsWithConfig(regAcc, hints, cfgExcludeBase), "custom-neon") != nil {
			t.Fatal("excluded base group custom-neon was still registered")
		}

		// Explicit oauth-model-alias overrides the synthesized base group without duplicate entries.
		cfgAlias := &config.Config{
			OAuthModelAlias: map[string][]config.OAuthModelAlias{
				"antigravity": {
					{Name: "custom-neon-low", Alias: "custom-neon", Fork: true},
				},
			},
		}
		modelsAlias := s.antigravityModelsForHintsWithConfig(regAcc, hints, cfgAlias)
		count := 0
		for _, m := range modelsAlias {
			if m != nil && m.ID == "custom-neon" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("custom-neon count with explicit alias = %d, want 1", count)
		}
	})
}
