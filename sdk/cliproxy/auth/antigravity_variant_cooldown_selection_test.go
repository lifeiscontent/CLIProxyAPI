package auth

import (
	"context"
	"net/http"
	"testing"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type variantCooldownTestExecutor struct {
	id          string
	onExecute   func(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error)
	onStream    func(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error)
	calledAuths []string
}

func (e *variantCooldownTestExecutor) Identifier() string { return e.id }

func (e *variantCooldownTestExecutor) Execute(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	e.calledAuths = append(e.calledAuths, auth.ID)
	if e.onExecute != nil {
		return e.onExecute(ctx, auth, req, opts)
	}
	return cliproxyexecutor.Response{Payload: []byte(`{"ok":true}`)}, nil
}

func (e *variantCooldownTestExecutor) ExecuteStream(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	e.calledAuths = append(e.calledAuths, auth.ID)
	if e.onStream != nil {
		return e.onStream(ctx, auth, req, opts)
	}
	ch := make(chan cliproxyexecutor.StreamChunk, 1)
	ch <- cliproxyexecutor.StreamChunk{Payload: []byte(`data: {"ok":true}`)}
	close(ch)
	return &cliproxyexecutor.StreamResult{Chunks: ch}, nil
}

func (e *variantCooldownTestExecutor) Refresh(ctx context.Context, auth *Auth) (*Auth, error) {
	return auth, nil
}

func (e *variantCooldownTestExecutor) CountTokens(ctx context.Context, auth *Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{Payload: []byte(`{"totalTokens":1}`)}, nil
}

func (e *variantCooldownTestExecutor) HttpRequest(ctx context.Context, auth *Auth, req *http.Request) (*http.Response, error) {
	return nil, nil
}

func setupVariantCooldownTestAuth(t *testing.T, id string) *Auth {
	t.Helper()
	auth := &Auth{
		ID:       id,
		Provider: "antigravity",
		Metadata: map[string]any{"email": "user@example.com"},
	}
	StoreAntigravityModelCatalogFull(t.Context(), auth,
		map[string]string{
			"gemini-4-neon-medium": "MODEL_GEMINI_4_NEON_MEDIUM",
			"gemini-4-neon-high":   "MODEL_GEMINI_4_NEON_HIGH",
		},
		map[string]map[string]int{
			"gemini-4-neon": {
				"medium": 65536,
				"high":   65536,
			},
		},
		nil, nil, nil, nil,
	)
	return auth
}

func TestAntigravityVariantCooldownSelection(t *testing.T) {
	highPayload := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}}}`)

	t.Run("aliased_medium_cooled_allows_high_execute_and_stream", func(t *testing.T) {
		cfg := &internalconfig.Config{
			OAuthModelAlias: map[string][]internalconfig.OAuthModelAlias{
				"antigravity": {
					{Name: "gemini-4-neon-medium", Alias: "gemini-4-neon", Fork: true},
				},
			},
		}
		mgr := NewManager(nil, NewSessionAffinitySelector(&RoundRobinSelector{}), nil)
		mgr.SetConfig(cfg)
		exec := &variantCooldownTestExecutor{id: "antigravity"}
		mgr.RegisterExecutor(exec)

		agAuth := setupVariantCooldownTestAuth(t, "ag-variant-aliased-"+t.Name())
		now := time.Now()
		agAuth.ModelStates = map[string]*ModelState{
			"gemini-4-neon-medium": {
				Status:         StatusActive,
				Unavailable:    true,
				NextRetryAfter: now.Add(12 * time.Hour),
				LastError:      &Error{HTTPStatus: 404, Message: "not found"},
			},
		}
		regAuth, errReg := mgr.Register(t.Context(), agAuth)
		if errReg != nil {
			t.Fatal(errReg)
		}
		registry.GetGlobalRegistry().RegisterClient(regAuth.ID, "antigravity", []*registry.ModelInfo{
			{ID: "gemini-4-neon", SourceModelID: "gemini-4-neon-medium"},
			{ID: "gemini-4-neon-medium"},
			{ID: "gemini-4-neon-high"},
		})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(regAuth.ID) })

		// Execute with opts.OriginalRequest omitted (falls back to req.Payload).
		if _, errExec := mgr.Execute(t.Context(), []string{"antigravity"}, cliproxyexecutor.Request{
			Model:   "gemini-4-neon",
			Payload: highPayload,
		}, cliproxyexecutor.Options{
			SourceFormat: translator.FormatGemini,
		}); errExec != nil {
			t.Fatalf("Execute() error = %v, want nil (healthy -high variant)", errExec)
		}

		// ExecuteStream with opts.OriginalRequest populated.
		streamRes, errStream := mgr.ExecuteStream(t.Context(), []string{"antigravity"}, cliproxyexecutor.Request{
			Model:   "gemini-4-neon",
			Payload: highPayload,
		}, cliproxyexecutor.Options{
			SourceFormat:    translator.FormatGemini,
			OriginalRequest: highPayload,
		})
		if errStream != nil {
			t.Fatalf("ExecuteStream() error = %v, want nil (healthy -high variant)", errStream)
		}
		for range streamRes.Chunks {
		}
		if len(exec.calledAuths) != 2 {
			t.Fatalf("calledAuths = %v, want 2 calls to antigravity auth", exec.calledAuths)
		}
	})

	t.Run("unaliased_direct_medium_cooled_bypasses_scheduler_fast_path_for_high", func(t *testing.T) {
		mgr := NewManager(nil, &RoundRobinSelector{}, nil)
		exec := &variantCooldownTestExecutor{id: "antigravity"}
		mgr.RegisterExecutor(exec)

		agAuth := setupVariantCooldownTestAuth(t, "ag-variant-direct-"+t.Name())
		agAuth.ModelStates = map[string]*ModelState{
			"gemini-4-neon-medium": {
				Status:         StatusActive,
				Unavailable:    true,
				NextRetryAfter: time.Now().Add(12 * time.Hour),
				LastError:      &Error{HTTPStatus: 404, Message: "not found"},
			},
		}
		regAuth, errReg := mgr.Register(t.Context(), agAuth)
		if errReg != nil {
			t.Fatal(errReg)
		}
		registry.GetGlobalRegistry().RegisterClient(regAuth.ID, "antigravity", []*registry.ModelInfo{
			{ID: "gemini-4-neon-medium"},
			{ID: "gemini-4-neon-high"},
		})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(regAuth.ID) })

		if _, errExec := mgr.Execute(t.Context(), []string{"antigravity"}, cliproxyexecutor.Request{
			Model:   "gemini-4-neon-medium",
			Payload: highPayload,
		}, cliproxyexecutor.Options{
			SourceFormat:    translator.FormatGemini,
			OriginalRequest: highPayload,
		}); errExec != nil {
			t.Fatalf("Execute() via scheduler fast path error = %v, want nil", errExec)
		}
		if len(exec.calledAuths) != 1 || exec.calledAuths[0] != regAuth.ID {
			t.Fatalf("calledAuths = %v, want [%s]", exec.calledAuths, regAuth.ID)
		}
	})

	t.Run("credential_lockout_still_blocked_even_with_healthy_variant", func(t *testing.T) {
		mgr := NewManager(nil, &RoundRobinSelector{}, nil)
		exec := &variantCooldownTestExecutor{id: "antigravity"}
		mgr.RegisterExecutor(exec)

		agAuth := setupVariantCooldownTestAuth(t, "ag-variant-cred-locked-"+t.Name())
		now := time.Now()
		agAuth.Unavailable = true
		agAuth.NextRetryAfter = now.Add(30 * time.Minute)
		agAuth.Quota = QuotaState{
			Exceeded:      true,
			Reason:        "credential_quota",
			NextRecoverAt: now.Add(30 * time.Minute),
		}
		agAuth.ModelStates = map[string]*ModelState{
			"gemini-4-neon-medium": {
				Status:         StatusActive,
				Unavailable:    true,
				NextRetryAfter: now.Add(12 * time.Hour),
			},
		}
		regAuth, errReg := mgr.Register(t.Context(), agAuth)
		if errReg != nil {
			t.Fatal(errReg)
		}
		registry.GetGlobalRegistry().RegisterClient(regAuth.ID, "antigravity", []*registry.ModelInfo{
			{ID: "gemini-4-neon-medium"},
			{ID: "gemini-4-neon-high"},
		})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(regAuth.ID) })

		_, errExec := mgr.Execute(t.Context(), []string{"antigravity"}, cliproxyexecutor.Request{
			Model:   "gemini-4-neon-medium",
			Payload: highPayload,
		}, cliproxyexecutor.Options{
			SourceFormat:    translator.FormatGemini,
			OriginalRequest: highPayload,
		})
		if errExec == nil {
			t.Fatal("Execute() succeeded despite credential-level lockout")
		}
		if len(exec.calledAuths) != 0 {
			t.Fatalf("executor should not be called on credential lockout, got %v", exec.calledAuths)
		}
	})

	t.Run("both_medium_and_high_cooled_uses_high_cooldown_deadline", func(t *testing.T) {
		mgr := NewManager(nil, &RoundRobinSelector{}, nil)
		exec := &variantCooldownTestExecutor{id: "antigravity"}
		mgr.RegisterExecutor(exec)

		agAuth := setupVariantCooldownTestAuth(t, "ag-variant-both-cooled-"+t.Name())
		now := time.Now()
		agAuth.ModelStates = map[string]*ModelState{
			"gemini-4-neon-medium": {
				Status:         StatusActive,
				Unavailable:    true,
				NextRetryAfter: now.Add(12 * time.Hour),
				LastError:      &Error{HTTPStatus: 404, Message: "medium missing"},
			},
			"gemini-4-neon-high": {
				Status:         StatusActive,
				Unavailable:    true,
				NextRetryAfter: now.Add(5 * time.Minute),
				Quota: QuotaState{
					Exceeded:      true,
					NextRecoverAt: now.Add(5 * time.Minute),
				},
				LastError: &Error{HTTPStatus: 429, Message: "high busy"},
			},
		}
		regAuth, errReg := mgr.Register(t.Context(), agAuth)
		if errReg != nil {
			t.Fatal(errReg)
		}
		registry.GetGlobalRegistry().RegisterClient(regAuth.ID, "antigravity", []*registry.ModelInfo{
			{ID: "gemini-4-neon-medium"},
			{ID: "gemini-4-neon-high"},
		})
		t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(regAuth.ID) })

		_, errExec := mgr.Execute(t.Context(), []string{"antigravity"}, cliproxyexecutor.Request{
			Model:   "gemini-4-neon-medium",
			Payload: highPayload,
		}, cliproxyexecutor.Options{
			SourceFormat:    translator.FormatGemini,
			OriginalRequest: highPayload,
		})
		if errExec == nil {
			t.Fatal("Execute() succeeded when both medium and high are cooled")
		}
		cooldownErr, okCooldown := errExec.(*modelCooldownError)
		if !okCooldown {
			t.Fatalf("expected *modelCooldownError, got %T (%v)", errExec, errExec)
		}
		if cooldownErr.resetIn > 6*time.Minute || cooldownErr.resetIn < 4*time.Minute {
			t.Fatalf("resetIn = %v, want ~5m (gemini-4-neon-high's cooldown, not 12h medium cooldown)", cooldownErr.resetIn)
		}
	})
}
