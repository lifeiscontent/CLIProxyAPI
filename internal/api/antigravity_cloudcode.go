package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/clienterror"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

// antigravityCloudCodePrefix is the base path that native Antigravity clients use
// in CLOUD_CODE_URL. These clients always send their own Google token in the
// Authorization header, so the proxy API key is the first path segment.
const antigravityCloudCodePrefix = "/antigravity-cloudcode/"

// antigravityCloudCodeKeyMiddleware moves the API key from the path to the
// Authorization header. This also removes the Google token of the client. The key
// is masked in the request URL, so this must run before all logging middleware.
// Gin matches the route first, so the path parameters keep their values.
func antigravityCloudCodeKeyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if rest, found := strings.CutPrefix(c.Request.URL.Path, antigravityCloudCodePrefix); found {
			key, method, _ := strings.Cut(rest, "/")
			c.Request.Header.Set("Authorization", "Bearer "+key)
			c.Request.URL.Path = antigravityCloudCodePrefix + "-/" + method
			c.Request.URL.RawPath = ""
			c.Request.RequestURI = c.Request.URL.RequestURI()
		}
		c.Next()
	}
}

func (s *Server) registerAntigravityCloudCodeRoutes() {
	group := s.engine.Group(antigravityCloudCodePrefix + ":key")
	group.Use(func(c *gin.Context) {
		if cfg := s.getConfig(); cfg == nil || !cfg.Antigravity.CloudCodePassthrough {
			c.AbortWithStatus(http.StatusNotFound)
		}
	}, AuthMiddleware(s.accessManager))
	group.Any("/*method", s.handleAntigravityCloudCode)
}

// handleAntigravityCloudCode sends one Cloud Code call through an Antigravity
// credential of the proxy and streams the response back. The payload is not
// translated. Only the project changes, because it must match the credential.
func (s *Server) handleAntigravityCloudCode(c *gin.Context) {
	// The CLI calls RPC methods (v1internal:loadCodeAssist) and REST resources
	// (v1internal/cascadeNuxes).
	method := strings.TrimPrefix(path.Clean(c.Param("method")), "/")
	if !strings.HasPrefix(method, "v1internal:") && !strings.HasPrefix(method, "v1internal/") {
		writeAntigravityCloudCodeError(c, http.StatusNotFound, "unsupported Cloud Code method")
		return
	}
	body, errRead := io.ReadAll(c.Request.Body)
	if errRead != nil {
		writeAntigravityCloudCodeError(c, clienterror.HTTPStatusFromErrorOr(errRead, http.StatusBadRequest), "failed to read request body")
		return
	}

	ctx := c.Request.Context()
	manager := s.handlers.AuthManager
	selected, errSelect := manager.SelectAuth(ctx, "antigravity", "", coreexecutor.Options{})
	if errSelect != nil {
		writeAntigravityCloudCodeError(c, clienterror.HTTPStatusFromErrorOr(errSelect, http.StatusServiceUnavailable), "no Antigravity credential is available: "+errSelect.Error())
		return
	}
	logging.SetGinCPATraceID(c, selected.EnsureIndex())

	projectID, _ := selected.Metadata["project_id"].(string)
	body, errProject := setAntigravityCloudCodeProject(body, projectID)
	if errProject != nil {
		writeAntigravityCloudCodeError(c, http.StatusBadRequest, "failed to set the project")
		return
	}

	upstream, errURL := url.Parse(executor.AntigravityRequestBaseURL(selected))
	if errURL != nil {
		writeAntigravityCloudCodeError(c, http.StatusBadGateway, "invalid Antigravity base URL")
		return
	}
	upstream.Path = strings.TrimRight(upstream.Path, "/") + "/" + method
	upstream.RawQuery = c.Request.URL.RawQuery
	req, errRequest := http.NewRequestWithContext(ctx, c.Request.Method, upstream.String(), bytes.NewReader(body))
	if errRequest != nil {
		writeAntigravityCloudCodeError(c, http.StatusBadRequest, "invalid request")
		return
	}
	// The executor keeps only the headers that Antigravity permits and sets the token.
	req.Header = c.Request.Header.Clone()

	resp, errDo := manager.HttpRequest(ctx, selected, req)
	if errDo != nil {
		writeAntigravityCloudCodeError(c, clienterror.HTTPStatusFromErrorOr(errDo, http.StatusBadGateway), errDo.Error())
		return
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.Errorf("antigravity cloudcode: close response body error: %v", errClose)
		}
	}()
	if resp.StatusCode >= http.StatusBadRequest {
		log.WithFields(log.Fields{"method": method, "status": resp.StatusCode}).Warn("antigravity cloudcode: upstream request failed")
	}

	for _, name := range []string{"Content-Type", "Retry-After"} {
		if value := resp.Header.Get(name); value != "" {
			c.Header(name, value)
		}
	}
	c.Status(resp.StatusCode)
	buf := make([]byte, 32<<10)
	for {
		n, errBody := resp.Body.Read(buf)
		if n > 0 {
			if _, errWrite := c.Writer.Write(buf[:n]); errWrite != nil {
				return
			}
			// Flush each read so that the client gets SSE events immediately.
			c.Writer.Flush()
		}
		if errors.Is(errBody, io.EOF) {
			return
		}
		if errBody != nil {
			if ctx.Err() == nil {
				log.Warnf("antigravity cloudcode: read upstream body: %v", errBody)
			}
			// A normal return would make a truncated response look complete.
			panic(http.ErrAbortHandler)
		}
	}
}

// setAntigravityCloudCodeProject replaces the top-level project, if there is one.
func setAntigravityCloudCodeProject(body []byte, projectID string) ([]byte, error) {
	if projectID == "" || len(bytes.TrimSpace(body)) == 0 {
		return body, nil
	}
	doc := ojson.NewDoc(body)
	if current := doc.Get("project"); !current.Exists() || current.String() == projectID {
		return body, nil
	}
	if errSet := doc.Set("project", projectID); errSet != nil {
		return nil, errSet
	}
	return doc.Bytes(), nil
}

// writeAntigravityCloudCodeError writes the Google API error format that the
// Antigravity clients read.
func writeAntigravityCloudCodeError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"error": gin.H{
		"code":    status,
		"message": message,
		"status":  strings.ToUpper(strings.ReplaceAll(http.StatusText(status), " ", "_")),
	}})
}
