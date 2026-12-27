package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	proxyconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

const cloudCodeTestUserAgent = "antigravity/cli/1.6.4 (aidev_client; os_type=darwin)"

func serveCloudCode(t *testing.T, enabled bool, method, path, body string) (*httptest.ResponseRecorder, *http.Request, string) {
	t.Helper()
	var upstreamReq *http.Request
	var upstreamBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		upstreamReq, upstreamBody = r, string(raw)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "data: {\"n\":1}\n\ndata: {\"n\":2}\n\n")
	}))
	t.Cleanup(upstream.Close)

	cfg := &proxyconfig.Config{SDKConfig: sdkconfig.SDKConfig{APIKeys: []string{"test-key"}}}
	cfg.Antigravity.CloudCodePassthrough = enabled
	server := newTestServerWithConfig(t, cfg)
	server.handlers.AuthManager.RegisterExecutor(executor.NewAntigravityExecutor(cfg))
	if _, errRegister := server.handlers.AuthManager.Register(context.Background(), &auth.Auth{
		ID: "pool", Provider: "antigravity", Status: auth.StatusActive,
		Attributes: map[string]string{"base_url": upstream.URL},
		Metadata: map[string]any{
			"access_token": "pool-token", "project_id": "pool-project",
			"expired": time.Now().Add(time.Hour).Format(time.RFC3339),
		},
	}); errRegister != nil {
		t.Fatalf("register auth: %v", errRegister)
	}

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer client-google-token")
	req.Header.Set("User-Agent", cloudCodeTestUserAgent)
	recorder := httptest.NewRecorder()
	server.engine.ServeHTTP(recorder, req)
	if strings.Contains(req.URL.String()+req.RequestURI, "test-key") {
		t.Errorf("the API key is visible to loggers: url=%q uri=%q", req.URL, req.RequestURI)
	}
	return recorder, upstreamReq, upstreamBody
}

func TestAntigravityCloudCodeForwardsWithPooledCredential(t *testing.T) {
	recorder, req, body := serveCloudCode(t, true, http.MethodPost,
		"/antigravity-cloudcode/test-key/v1internal:streamGenerateContent?alt=sse",
		`{"project":"client-project","model":"gemini-4-neon-xhigh","request":{"contents":[]}}`)
	if req == nil {
		t.Fatalf("no upstream request: %d %s", recorder.Code, recorder.Body)
	}
	if recorder.Code != http.StatusTooManyRequests || recorder.Body.String() != "data: {\"n\":1}\n\ndata: {\"n\":2}\n\n" {
		t.Errorf("response = %d %q, want the upstream response", recorder.Code, recorder.Body)
	}
	if req.URL.String() != "/v1internal:streamGenerateContent?alt=sse" {
		t.Errorf("upstream URL = %q", req.URL)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer pool-token" {
		t.Errorf("upstream Authorization = %q", got)
	}
	if got := req.Header.Get("User-Agent"); got != cloudCodeTestUserAgent {
		t.Errorf("upstream User-Agent = %q", got)
	}
	if want := `{"project":"pool-project","model":"gemini-4-neon-xhigh","request":{"contents":[]}}`; body != want {
		t.Errorf("upstream body = %s, want %s", body, want)
	}
}

func TestAntigravityCloudCodeForwardsRESTResources(t *testing.T) {
	_, req, _ := serveCloudCode(t, true, http.MethodGet, "/antigravity-cloudcode/test-key/v1internal/cascadeNuxes?page_size=1000", "")
	if req == nil || req.Method != http.MethodGet || req.URL.String() != "/v1internal/cascadeNuxes?page_size=1000" {
		t.Fatalf("upstream request = %+v", req)
	}
}

func TestAntigravityCloudCodeRejects(t *testing.T) {
	for _, test := range []struct {
		name    string
		enabled bool
		path    string
		want    int
	}{
		{"disabled", false, "/antigravity-cloudcode/test-key/v1internal:loadCodeAssist", http.StatusNotFound},
		{"wrong key", true, "/antigravity-cloudcode/bad-key/v1internal:loadCodeAssist", http.StatusUnauthorized},
		{"path traversal", true, "/antigravity-cloudcode/test-key/v1internal/../v1/models", http.StatusNotFound},
		{"other path", true, "/antigravity-cloudcode/test-key/v1/models", http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder, req, _ := serveCloudCode(t, test.enabled, http.MethodPost, test.path, `{}`)
			if recorder.Code != test.want || req != nil {
				t.Fatalf("status = %d, want %d; upstream called = %t", recorder.Code, test.want, req != nil)
			}
		})
	}
}
