package controller

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const (
	mcpOAuthScope      = "mcp"
	mcpOAuthCookieName = "__Host-mcp_oauth_consent"
	mcpConsentLifetime = 10 * time.Minute
)

func GetMCPOAuthMetadata(c *gin.Context) {
	cfg, ok := common.GetMCPOAuthConfig()
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		return
	}
	if c.FullPath() == "/.well-known/oauth-authorization-server" {
		authMethods := []string{"none"}
		if cfg.ClientSecret != "" {
			authMethods = []string{"client_secret_basic", "client_secret_post"}
		}
		c.JSON(http.StatusOK, gin.H{
			"issuer": cfg.Issuer, "authorization_endpoint": cfg.Issuer + "/mcp/oauth/authorize",
			"token_endpoint":           cfg.Issuer + "/mcp/oauth/token",
			"grant_types_supported":    []string{"authorization_code", "refresh_token"},
			"response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"},
			"code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{mcpOAuthScope},
			"token_endpoint_auth_methods_supported": authMethods, "authorization_response_iss_parameter_supported": true,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"resource": cfg.Issuer + "/mcp", "authorization_servers": []string{cfg.Issuer},
		"scopes_supported": []string{mcpOAuthScope}, "bearer_methods_supported": []string{"header"},
	})
}

// The browser carries only an opaque handle across the login screen. The
// request approved by the user stays in a short-lived authenticated cookie.
type mcpBrowserAuthorization struct {
	Request   string `json:"request"`
	State     []byte `json:"state"`
	Challenge string `json:"challenge"`
	ExpiresAt int64  `json:"expires_at"`
}

func mcpConsentCipher(cfg common.MCPOAuthConfig) (cipher.AEAD, error) {
	// Changing the registration, including rotation of its client secret,
	// invalidates browser requests that began under the old configuration.
	info := strings.Join([]string{"MCP OAuth browser consent v1", cfg.Issuer, cfg.ClientID, cfg.RedirectURI, cfg.ClientSecret}, "\x00")
	key, err := hkdf.Key(sha256.New, []byte(common.SessionSecret), nil, info, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func mcpOAuthParams(raw string) (url.Values, bool) {
	if len(raw) > 8192 {
		return nil, false
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	for name, entries := range values {
		if name == "" || len(entries) != 1 || len(name) > 128 {
			return nil, false
		}
	}
	return values, true
}

// Validate the protocol envelope before parsing MIME parameters or waiting for
// the body. The separate reader bound also covers chunked requests.
func readMCPOAuthBody(c *gin.Context, mediaType string, limit int64) ([]byte, bool) {
	contentType := c.Request.Header.Values("Content-Type")
	if c.Request.URL.RawQuery != "" || len(c.Request.Header.Values("Content-Encoding")) != 0 ||
		len(contentType) != 1 || len(contentType[0]) > 512 || c.Request.ContentLength > limit {
		return nil, false
	}
	media, _, err := mime.ParseMediaType(contentType[0])
	if err != nil || media != mediaType {
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	return body, err == nil
}

func mcpOAuthCallback(cfg common.MCPOAuthConfig, state, code, protocolError string) string {
	callback, _ := url.Parse(cfg.RedirectURI) // already parsed and pinned at registration
	values := callback.Query()
	values.Set("iss", cfg.Issuer)
	if state != "" {
		values.Set("state", state)
	}
	if protocolError != "" {
		values.Set("error", protocolError)
	} else {
		values.Set("code", code)
	}
	callback.RawQuery = values.Encode()
	return callback.String()
}

func BeginMCPOAuth(c *gin.Context) {
	cfg, ok := common.GetMCPOAuthConfig()
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		return
	}
	params, valid := mcpOAuthParams(c.Request.URL.RawQuery)
	if !valid || params.Get("client_id") != cfg.ClientID || params.Get("redirect_uri") != cfg.RedirectURI {
		// Never send the browser to a URI supplied by an unverified client.
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	state := params.Get("state")
	if len(state) > 1024 || strings.IndexFunc(state, func(r rune) bool { return r < 0x20 || r > 0x7e }) >= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	challenge := params.Get("code_challenge")
	hash, err := base64.RawURLEncoding.Strict().DecodeString(challenge)
	var protocolError string
	switch {
	case params.Get("response_type") != "code":
		protocolError = "unsupported_response_type"
	case params.Has("response_mode") && params.Get("response_mode") != "query", params.Has("request"), params.Has("request_uri"):
		protocolError = "invalid_request"
	case params.Get("resource") != cfg.Issuer+"/mcp":
		protocolError = "invalid_target"
	case params.Has("scope") && params.Get("scope") != mcpOAuthScope:
		protocolError = "invalid_scope"
	case params.Get("code_challenge_method") != "S256", err != nil, len(hash) != sha256.Size, len(challenge) != 43:
		protocolError = "invalid_request"
	}
	if protocolError != "" {
		c.Redirect(http.StatusFound, mcpOAuthCallback(cfg, state, "", protocolError))
		return
	}

	var handle [32]byte
	rand.Read(handle[:])
	request := mcpBrowserAuthorization{
		Request: base64.RawURLEncoding.EncodeToString(handle[:]), State: []byte(state),
		Challenge: challenge, ExpiresAt: time.Now().Add(mcpConsentLifetime).Unix(),
	}
	aead, err := mcpConsentCipher(cfg)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	plain, err := common.Marshal(request)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "server_error"})
		return
	}
	cookie := base64.RawURLEncoding.EncodeToString(aead.Seal(nil, nil, plain, nil))
	http.SetCookie(c.Writer, &http.Cookie{Name: mcpOAuthCookieName, Value: cookie, Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(mcpConsentLifetime.Seconds())})
	c.Redirect(http.StatusSeeOther, cfg.Issuer+"/mcp-consent?request="+request.Request)
}

func browserMCPAuthorization(c *gin.Context, cfg common.MCPOAuthConfig, handle string) (*mcpBrowserAuthorization, bool) {
	cookies := c.Request.CookiesNamed(mcpOAuthCookieName)
	if len(handle) != 43 || len(cookies) != 1 || len(cookies[0].Value) > 3900 {
		return nil, false
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(cookies[0].Value)
	if err != nil {
		return nil, false
	}
	aead, err := mcpConsentCipher(cfg)
	if err != nil {
		return nil, false
	}
	decoded, err := aead.Open(nil, nil, ciphertext, nil)
	if err != nil {
		return nil, false
	}
	var req mcpBrowserAuthorization
	if common.Unmarshal(decoded, &req) != nil || req.ExpiresAt <= time.Now().Unix() ||
		subtle.ConstantTimeCompare([]byte(req.Request), []byte(handle)) != 1 {
		return nil, false
	}
	return &req, true
}

func DecideMCPOAuthConsent(c *gin.Context) {
	cfg, ok := common.GetMCPOAuthConfig()
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		return
	}
	origins := c.Request.Header.Values("Origin")
	sites := c.Request.Header.Values("Sec-Fetch-Site")
	if len(origins) != 1 || origins[0] != cfg.Issuer || len(sites) > 1 || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		c.JSON(http.StatusForbidden, gin.H{"error": "access_denied"})
		return
	}
	var input struct {
		Request            string `json:"request"`
		CredentialID       int    `json:"credential_id"`
		CredentialRevision string `json:"credential_revision"`
		Approve            *bool  `json:"approve"`
	}
	body, valid := readMCPOAuthBody(c, "application/json", 4096)
	if !valid || common.UnmarshalUniqueObject(body, &input) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	req, ok := browserMCPAuthorization(c, cfg, input.Request)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	if !validateMCPManager(c) {
		return
	}
	if c.FullPath() == "/api/mcp/oauth/preview" {
		common.ApiSuccess(c, gin.H{"client_id": cfg.ClientID, "redirect_uri": cfg.RedirectURI, "resource": cfg.Issuer + "/mcp", "scope": mcpOAuthScope})
		return
	}
	if input.Approve == nil || (*input.Approve && (input.CredentialID <= 0 || len(input.CredentialRevision) != 64)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	var code, protocolError string
	var err error
	if *input.Approve {
		code, err = model.AuthorizeMCPOAuth(ctx, c.GetInt("id"), c.GetInt("role"), c.GetInt64("auth_version"), input.CredentialID,
			model.MCPOAuthBinding{ClientID: cfg.ClientID, RedirectURI: cfg.RedirectURI, Resource: cfg.Issuer + "/mcp", CodeChallenge: req.Challenge,
				SessionID: c.GetString("session_id"), SessionVersion: c.GetInt64("session_version"),
				ConsentRequest: req.Request, ConsentExpiresAt: req.ExpiresAt, CredentialRevision: input.CredentialRevision})
	} else {
		protocolError = "access_denied"
		err = model.DenyMCPOAuth(ctx, req.Request, req.ExpiresAt)
	}
	if err != nil {
		if errors.Is(err, model.ErrMCPRecordChanged) {
			c.JSON(http.StatusConflict, gin.H{"error": "credential_changed"})
		} else if errors.Is(err, model.ErrMCPCredentialInvalid) {
			c.JSON(http.StatusForbidden, gin.H{"error": "access_denied"})
		} else {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		}
		return
	}
	if *input.Approve {
		recordManageAudit(c, "mcp.oauth.authorize", map[string]any{"credential_id": input.CredentialID})
	}
	http.SetCookie(c.Writer, &http.Cookie{Name: mcpOAuthCookieName, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	common.ApiSuccess(c, gin.H{"redirect_uri": mcpOAuthCallback(cfg, string(req.State), code, protocolError)})
}

// Token endpoint client authentication is independent from browser login. A
// confidential client must authenticate every exchange, including refreshes.
func mcpTokenClient(request *http.Request, form url.Values, cfg common.MCPOAuthConfig) bool {
	id, secret := form.Get("client_id"), form.Get("client_secret")
	headers := request.Header.Values("Authorization")
	if len(headers) > 0 {
		if len(headers) != 1 || len(headers[0]) > 4096 || cfg.ClientSecret == "" || form.Has("client_secret") {
			return false
		}
		basicID, basicSecret, ok := request.BasicAuth()
		basicID, idErr := url.QueryUnescape(basicID)
		basicSecret, secretErr := url.QueryUnescape(basicSecret)
		if !ok || idErr != nil || secretErr != nil || (form.Has("client_id") && id != basicID) {
			return false
		}
		id, secret = basicID, basicSecret
	}
	if id != cfg.ClientID || (cfg.ClientSecret == "" && form.Has("client_secret")) {
		return false
	}
	a, b := sha256.Sum256([]byte(secret)), sha256.Sum256([]byte(cfg.ClientSecret))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func ExchangeMCPOAuth(c *gin.Context) {
	cfg, ok := common.GetMCPOAuthConfig()
	if !ok {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		return
	}
	body, valid := readMCPOAuthBody(c, "application/x-www-form-urlencoded", 8192)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	form, valid := mcpOAuthParams(string(body))
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	if !mcpTokenClient(c.Request, form, cfg) {
		c.Header("WWW-Authenticate", `Basic realm="MCP OAuth"`)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_client"})
		return
	}
	resource := cfg.Issuer + "/mcp"
	if form.Has("resource") && form.Get("resource") != resource {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_target"})
		return
	}
	if form.Has("scope") && form.Get("scope") != mcpOAuthScope {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_scope"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	var pair *model.MCPOAuthTokenPair
	var err error
	switch form.Get("grant_type") {
	case "authorization_code":
		if form.Get("code") == "" || form.Get("code_verifier") == "" || form.Get("redirect_uri") != cfg.RedirectURI || form.Has("refresh_token") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
			return
		}
		pair, err = model.ExchangeMCPOAuthCode(ctx, form.Get("code"), form.Get("code_verifier"), cfg.ClientID, cfg.RedirectURI, resource)
	case "refresh_token":
		if form.Get("refresh_token") == "" || form.Has("code") || form.Has("code_verifier") || form.Has("redirect_uri") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
			return
		}
		pair, err = model.RefreshMCPOAuth(ctx, form.Get("refresh_token"), cfg.ClientID, resource)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported_grant_type"})
		return
	}
	if err != nil {
		if errors.Is(err, model.ErrMCPCredentialInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_grant"})
		} else {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"access_token": pair.AccessToken, "refresh_token": pair.RefreshToken, "token_type": "Bearer", "expires_in": pair.ExpiresIn, "scope": mcpOAuthScope})
}
