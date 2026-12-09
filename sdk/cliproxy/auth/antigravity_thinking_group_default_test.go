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
			"custom-neon-low":       "MODEL_CUSTOM_NEON_LOW",
			"custom-neon-medium":    "MODEL_CUSTOM_NEON_MEDIUM",
			"custom-neon-high":      "MODEL_CUSTOM_NEON_HIGH",
			"direct-and-group":      "MODEL_DIRECT",
			"direct-and-group-high": "MODEL_DIRECT_HIGH",
		}
		groups := map[string]map[string]int{
			"custom-neon": {
				"low":    65536,
				"medium": 65536,
				"high":   65536,
			},
			"direct-and-group": {
				"high": 32768,
			},
		}
		webSearch := map[string]bool{
			"custom-neon-medium": true,
			"custom-neon-high":   true,
		}
		StoreAntigravityModelCatalogFull(t.Context(), auth, models, groups, webSearch, nil, nil, nil)

		// Omitted thinking level selects preferred default (medium).
		sel := SelectAntigravityModel(t.Context(), auth, "custom-neon", "", nil)
		if sel.ID != "custom-neon-medium" || sel.Enum != "MODEL_CUSTOM_NEON_MEDIUM" || sel.MaxOutputTokens != 65536 || !sel.WebSearch {
			t.Fatalf("omitted level selection = %+v, want custom-neon-medium", sel)
		}

		// Explicit level selects matching variant.
		selHigh := SelectAntigravityModel(t.Context(), auth, "custom-neon", "high", nil)
		if selHigh.ID != "custom-neon-high" || selHigh.Enum != "MODEL_CUSTOM_NEON_HIGH" {
			t.Fatalf("high level selection = %+v, want custom-neon-high", selHigh)
		}

		// Unmatched level on a virtual group falls back to preferred default.
		selUnmatched := SelectAntigravityModel(t.Context(), auth, "custom-neon", "minimal", nil)
		if selUnmatched.ID != "custom-neon-medium" || selUnmatched.Enum != "MODEL_CUSTOM_NEON_MEDIUM" {
			t.Fatalf("unmatched level selection = %+v, want custom-neon-medium", selUnmatched)
		}

		// Excluded medium falls back to next preferred eligible variant (high).
		cfgExcludeMed := &internalconfig.Config{
			OAuthExcludedModels: map[string][]string{
				"antigravity": {"custom-neon-medium"},
			},
		}
		selExcludeMed := SelectAntigravityModel(t.Context(), auth, "custom-neon", "", cfgExcludeMed)
		if selExcludeMed.ID != "custom-neon-high" || selExcludeMed.Enum != "MODEL_CUSTOM_NEON_HIGH" {
			t.Fatalf("excluded-medium selection = %+v, want custom-neon-high", selExcludeMed)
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
