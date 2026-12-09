package auth

import (
	"path/filepath"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/kvstore"
)

func TestSelectAntigravityModel_BaseGroupDefaultFallback(t *testing.T) {
	run := func(t *testing.T, useKV bool) {
		if useKV {
			if errConfigure := kvstore.ConfigureLocal(true, filepath.Join(t.TempDir(), "state.db")); errConfigure != nil {
				t.Fatal(errConfigure)
			}
			t.Cleanup(func() {
				if errShutdown := kvstore.ShutdownLocal(); errShutdown != nil {
					t.Error(errShutdown)
				}
			})
		}

		auth := &Auth{
			ID:       "antigravity-group-default-" + t.Name(),
			Provider: "antigravity",
			Metadata: map[string]any{"email": "user@example.com"},
		}
		models := map[string]string{
			"gemini-4-neon-low":     "MODEL_GEMINI_4_NEON_LOW",
			"gemini-4-neon-medium":  "MODEL_GEMINI_4_NEON_MEDIUM",
			"gemini-4-neon-high":    "MODEL_GEMINI_4_NEON_HIGH",
			"direct-and-group":      "MODEL_DIRECT",
			"direct-and-group-high": "MODEL_DIRECT_HIGH",
		}
		groups := map[string]map[string]int{
			"gemini-4-neon": {
				"low":    65536,
				"medium": 65536,
				"high":   65536,
			},
			"direct-and-group": {
				"high": 32768,
			},
		}
		webSearch := map[string]bool{
			"gemini-4-neon-medium": true,
			"gemini-4-neon-high":   true,
		}
		StoreAntigravityModelCatalogFull(t.Context(), auth, models, groups, webSearch, nil, nil, nil)

		// Omitted thinking level selects preferred default (medium).
		sel := SelectAntigravityModel(t.Context(), auth, "gemini-4-neon", "", nil)
		if sel.ID != "gemini-4-neon-medium" || sel.Enum != "MODEL_GEMINI_4_NEON_MEDIUM" || sel.MaxOutputTokens != 65536 || !sel.WebSearch {
			t.Fatalf("omitted level selection = %+v, want gemini-4-neon-medium", sel)
		}

		// Explicit level selects matching variant.
		selHigh := SelectAntigravityModel(t.Context(), auth, "gemini-4-neon", "high", nil)
		if selHigh.ID != "gemini-4-neon-high" || selHigh.Enum != "MODEL_GEMINI_4_NEON_HIGH" {
			t.Fatalf("high level selection = %+v, want gemini-4-neon-high", selHigh)
		}

		// Unmatched level on a virtual group falls back to preferred default.
		selUnmatched := SelectAntigravityModel(t.Context(), auth, "gemini-4-neon", "minimal", nil)
		if selUnmatched.ID != "gemini-4-neon-medium" || selUnmatched.Enum != "MODEL_GEMINI_4_NEON_MEDIUM" {
			t.Fatalf("unmatched level selection = %+v, want gemini-4-neon-medium", selUnmatched)
		}

		// Excluded medium falls back to next preferred eligible variant (high).
		cfgExcludeMed := &internalconfig.Config{
			OAuthExcludedModels: map[string][]string{
				"antigravity": {"gemini-4-neon-medium"},
			},
		}
		selExcludeMed := SelectAntigravityModel(t.Context(), auth, "gemini-4-neon", "", cfgExcludeMed)
		if selExcludeMed.ID != "gemini-4-neon-high" || selExcludeMed.Enum != "MODEL_GEMINI_4_NEON_HIGH" {
			t.Fatalf("excluded-medium selection = %+v, want gemini-4-neon-high", selExcludeMed)
		}

		// Model with its own direct enum keeps it when thinking level is omitted.
		selDirect := SelectAntigravityModel(t.Context(), auth, "direct-and-group", "", nil)
		if selDirect.ID != "direct-and-group" || selDirect.Enum != "MODEL_DIRECT" {
			t.Fatalf("direct model selection = %+v, want direct-and-group/MODEL_DIRECT", selDirect)
		}
	}

	t.Run("in_memory_lru", func(t *testing.T) { run(t, false) })
	t.Run("local_kv", func(t *testing.T) { run(t, true) })
}
