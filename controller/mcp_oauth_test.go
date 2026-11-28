package controller

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const oauthTestIssuer = "https://operations.example"
const oauthTestCallback = "https://connector.example/oauth/callback?integration=ops"

func setupMCPOAuthClient(t *testing.T) {
	t.Helper()
	secure, origins, secret := common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.SessionSecret
	t.Cleanup(func() {
		common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.SessionSecret = secure, origins, secret
	})
	common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.SessionSecret = true, []string{oauthTestIssuer}, strings.Repeat("k", 48)
	t.Setenv("MCP_OAUTH_ISSUER", oauthTestIssuer)
	t.Setenv("MCP_OAUTH_CLIENT_ID", "operations")
	t.Setenv("MCP_OAUTH_REDIRECT_URI", oauthTestCallback)
	t.Setenv("MCP_OAUTH_CLIENT_SECRET", "")
}

func TestMCPOAuthBrowserCallbackAndConsentBinding(t *testing.T) {
	setupMCPOAuthClient(t)
	g := gin.New()
	g.GET("/mcp/oauth/authorize", BeginMCPOAuth)
	g.POST("/api/mcp/oauth/consent", DecideMCPOAuthConsent)
	userState := "state.for-connector"
	digest := sha256.Sum256([]byte(strings.Repeat("v", 43)))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	authorize := func(fields map[string]string, suffix string) *http.Response {
		t.Helper()
		values := url.Values{
			"client_id": {"operations"}, "redirect_uri": {oauthTestCallback},
			"resource": {oauthTestIssuer + "/mcp"}, "scope": {"mcp"}, "state": {userState},
			"response_type": {"code"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		}
		for key, value := range fields {
			values.Set(key, value)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/mcp/oauth/authorize?"+values.Encode()+suffix, nil))
		return w.Result()
	}

	for _, tc := range []struct {
		name                  string
		fields                map[string]string
		suffix, protocolError string
	}{
		{"unregistered callback", map[string]string{"redirect_uri": "https://other.example/cb"}, "", ""},
		{"ambiguous client", nil, "&client_id=operations", ""},
		{"missing resource", map[string]string{"resource": ""}, "", "invalid_target"},
		{"foreign audience", map[string]string{"resource": oauthTestIssuer + "/api"}, "", "invalid_target"},
		{"plain PKCE", map[string]string{"code_challenge_method": "plain"}, "", "invalid_request"},
		{"malformed challenge", map[string]string{"code_challenge": "invalid"}, "", "invalid_request"},
		{"unsupported scope", map[string]string{"scope": "mcp admin"}, "", "invalid_scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := authorize(tc.fields, tc.suffix)
			assert.Empty(t, response.Cookies())
			if tc.protocolError == "" {
				assert.Equal(t, http.StatusBadRequest, response.StatusCode)
				assert.Empty(t, response.Header.Get("Location"))
				return
			}
			require.Equal(t, http.StatusFound, response.StatusCode)
			target, err := response.Location()
			require.NoError(t, err)
			assert.Equal(t, "connector.example", target.Host)
			assert.Equal(t, "ops", target.Query().Get("integration"))
			assert.Equal(t, userState, target.Query().Get("state"))
			assert.Equal(t, tc.protocolError, target.Query().Get("error"))
			assert.Equal(t, oauthTestIssuer, target.Query().Get("iss"))
		})
	}

	response := authorize(nil, "")
	require.Equal(t, http.StatusSeeOther, response.StatusCode)
	target, err := response.Location()
	require.NoError(t, err)
	assert.Equal(t, oauthTestIssuer+"/mcp-consent", target.Scheme+"://"+target.Host+target.Path)
	handle := target.Query().Get("request")
	require.Len(t, handle, 43)
	assert.NotContains(t, target.String(), userState)
	assert.NotContains(t, target.String(), challenge)
	cookies := response.Cookies()
	require.Len(t, cookies, 1)
	cookie := cookies[0]
	assert.True(t, cookie.Secure)
	assert.True(t, cookie.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	assert.Empty(t, cookie.Domain)
	assert.Equal(t, "/", cookie.Path)
	assert.NotContains(t, cookie.Value, userState)

	// A handle copied from a redirect cannot establish consent in another
	// browser, even if that browser has started a different authorization.
	second := authorize(nil, "")
	require.Len(t, second.Cookies(), 1)
	tampered := *cookie
	tampered.Value = "bad." + tampered.Value
	expired := *cookie
	cfg, ok := common.GetMCPOAuthConfig()
	require.True(t, ok)
	aead, err := mcpConsentCipher(cfg)
	require.NoError(t, err)
	payload, err := common.Marshal(mcpBrowserAuthorization{Request: handle, State: []byte(userState), Challenge: challenge, ExpiresAt: time.Now().Add(-time.Minute).Unix()})
	require.NoError(t, err)
	expired.Value = base64.RawURLEncoding.EncodeToString(aead.Seal(nil, nil, payload, nil))
	for _, tc := range []struct {
		name, origin string
		cookie       *http.Cookie
		want         int
	}{
		{"no request cookie", oauthTestIssuer, nil, 400},
		{"other browser", oauthTestIssuer, second.Cookies()[0], 400},
		{"modified request cookie", oauthTestIssuer, &tampered, 400},
		{"expired request cookie", oauthTestIssuer, &expired, 400},
		{"cross-origin request", "https://other.example", cookie, 403},
		{"no origin", "", cookie, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"request":"` + handle + `","approve":true,"credential_id":1}`
			req := httptest.NewRequest(http.MethodPost, "/api/mcp/oauth/consent", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			w := httptest.NewRecorder()
			g.ServeHTTP(w, req)
			assert.Equal(t, tc.want, w.Code)
			assert.NotContains(t, w.Body.String(), oauthTestCallback)
			assert.Empty(t, w.Header().Get("Location"))
		})
	}
}

func TestMCPOAuthTokenEndpointClientAuthentication(t *testing.T) {
	setupMCPOAuthClient(t)
	g := gin.New()
	g.POST("/mcp/oauth/token", ExchangeMCPOAuth)
	secret := strings.Repeat("s", 40)
	for _, tc := range []struct {
		name, registered, basic, bodySecret, suffix, query, want string
	}{
		{"public code needs valid grant", "", "", "", "", "", "invalid_grant"},
		{"public with unexpected secret", "", "", "dummy", "", "", "invalid_client"},
		{"confidential missing secret", secret, "", "", "", "", "invalid_client"},
		{"confidential wrong basic", secret, "wrong", "", "", "", "invalid_client"},
		{"confidential basic", secret, secret, "", "", "", "invalid_grant"},
		{"confidential body secret", secret, "", secret, "", "", "invalid_grant"},
		{"both methods", secret, secret, secret, "", "", "invalid_client"},
		{"duplicate parameter", secret, "", secret, "&code=other", "", "invalid_request"},
		{"query credentials", secret, "", secret, "", "?access_token=unexpected", "invalid_request"},
		{"wrong audience", secret, "", secret, "&resource=https%3A%2F%2Fother.example%2Fmcp", "", "invalid_target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MCP_OAUTH_CLIENT_SECRET", tc.registered)
			body := url.Values{"client_id": {"operations"}, "grant_type": {"authorization_code"}, "code": {"invalid-test-value"}, "code_verifier": {strings.Repeat("v", 43)}, "redirect_uri": {oauthTestCallback}}
			if tc.bodySecret != "" {
				body.Set("client_secret", tc.bodySecret)
			}
			req := httptest.NewRequest(http.MethodPost, "/mcp/oauth/token"+tc.query, strings.NewReader(body.Encode()+tc.suffix))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.basic != "" {
				req.SetBasicAuth("operations", tc.basic)
			}
			w := httptest.NewRecorder()
			g.ServeHTTP(w, req)
			var result struct {
				Error string `json:"error"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
			assert.Equal(t, tc.want, result.Error)
			if tc.want == "invalid_client" {
				assert.Equal(t, http.StatusUnauthorized, w.Code)
			} else {
				assert.Equal(t, http.StatusBadRequest, w.Code)
			}
			assert.NotContains(t, w.Body.String(), secret)
		})
	}
}

func TestMCPOAuthRejectsInvalidEnvelopeBeforeReadingBody(t *testing.T) {
	setupMCPOAuthClient(t)
	engine := gin.New()
	engine.POST("/mcp/oauth/token", ExchangeMCPOAuth)
	engine.POST("/api/mcp/oauth/consent", DecideMCPOAuthConsent)
	for _, tc := range []struct {
		path, media string
		length      int64
		encoding    []string
	}{
		{"/mcp/oauth/token", "application/x-www-form-urlencoded; padding=" + strings.Repeat("p", 512), -1, nil},
		{"/api/mcp/oauth/consent", "application/json", 4097, nil},
		{"/mcp/oauth/token", "application/x-www-form-urlencoded", -1, []string{"", "gzip"}},
	} {
		body := strings.NewReader("unread")
		req := httptest.NewRequest(http.MethodPost, tc.path, body)
		req.Header.Set("Origin", oauthTestIssuer)
		req.Header.Set("Content-Type", tc.media)
		req.Header["Content-Encoding"] = tc.encoding
		req.ContentLength = tc.length
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, len("unread"), body.Len())
	}
}
