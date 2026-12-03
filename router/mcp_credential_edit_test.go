package router

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func mcpPanelJSON(t *testing.T, engine *gin.Engine, issuer, login, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var err error
		data, err = common.Marshal(body)
		require.NoError(t, err)
	}
	r := httptest.NewRequest(method, issuer+path, bytes.NewReader(data))
	r.Header.Set("Origin", issuer)
	r.Header.Set("Authorization", "Bearer "+login)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, r)
	return w
}

// The consent page gets this version from the authenticated operator's own list.
func browserMCPGrantRevision(t *testing.T, engine *gin.Engine, issuer, login string, id int) string {
	t.Helper()
	w := mcpPanelJSON(t, engine, issuer, login, http.MethodGet, "/api/mcp-credentials/", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var result struct {
		Success bool
		Data    struct {
			Credentials []struct {
				ID       int
				Revision string
			}
		}
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	require.True(t, result.Success)
	for _, credential := range result.Data.Credentials {
		if credential.ID == id {
			require.Len(t, credential.Revision, 64)
			return credential.Revision
		}
	}
	t.Fatalf("delegation %d missing from owner list", id)
	return ""
}

type mcpEditBrowser struct {
	engine     *gin.Engine
	server     *httptest.Server
	credential model.MCPCredential
	login      string
	panelPath  string
	client     oauth2.Config
	ctx        context.Context
}

func newMCPEditBrowser(t *testing.T) *mcpEditBrowser {
	t.Helper()
	engine := setupLoginOriginRouter(t)
	server := httptest.NewTLSServer(engine)
	t.Cleanup(server.Close)
	configureMCPOAuth(t, server.URL)
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}))
	user := model.User{Username: "delegation-owner", AffCode: "edit-owner", Status: common.UserStatusEnabled, Role: common.RoleAdminUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&user).Error)
	login, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "operator panel")
	require.NoError(t, err)
	const path = "/api/mcp-credentials/"
	resp := mcpPanelJSON(t, engine, server.URL, login.AccessToken, http.MethodPost, path, map[string]any{"name": "on-call bot", "scopes": []string{"usage_logs"}})
	require.Equal(t, http.StatusOK, resp.Code)
	var created struct {
		Success bool
		Data    struct{ Credential model.MCPCredential }
	}
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &created))
	require.True(t, created.Success)
	grant := created.Data.Credential
	require.Positive(t, grant.ID)
	client := oauth2.Config{ClientID: mcpTestClientID, RedirectURL: mcpTestCallback, Scopes: []string{"mcp"},
		Endpoint: oauth2.Endpoint{AuthURL: server.URL + "/mcp/oauth/authorize", TokenURL: server.URL + "/mcp/oauth/token", AuthStyle: oauth2.AuthStyleInParams}}
	return &mcpEditBrowser{
		engine: engine, server: server, credential: grant, login: login.AccessToken,
		panelPath: path + strconv.Itoa(grant.ID), client: client,
		ctx: context.WithValue(t.Context(), oauth2.HTTPClient, server.Client()),
	}
}

func (b *mcpEditBrowser) authURL(verifier string) string {
	return b.client.AuthCodeURL("edit-test", oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("resource", b.server.URL+"/mcp"))
}

func (b *mcpEditBrowser) patch(t *testing.T, login string, changes map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return mcpPanelJSON(t, b.engine, b.server.URL, login, http.MethodPatch, b.panelPath, changes)
}

type editMCPResult struct {
	Success bool
	Data    struct {
		Credential model.MCPCredential
		Reconnect  bool `json:"reauthorization_required"`
	}
}

func (b *mcpEditBrowser) approvedCode(t *testing.T, verifier string) string {
	t.Helper()
	url := approveMCPBrowserGrant(t, b.engine, b.authURL(verifier), b.login, b.credential.ID)
	return url.Query().Get("code")
}

func (b *mcpEditBrowser) sdkSession(t *testing.T, token string) *mcp.ClientSession {
	t.Helper()
	h := &http.Client{Transport: mcpBearerTransport{token: token, transport: b.server.Client().Transport}}
	client := mcp.NewClient(&mcp.Implementation{Name: "delegated-connector", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: b.server.URL + "/mcp", HTTPClient: h}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPEditLiveDelegationRequiresFreshConsentForNewScope(t *testing.T) {
	b := newMCPEditBrowser(t)
	verifier := oauth2.GenerateVerifier()
	token, err := b.client.Exchange(b.ctx, b.approvedCode(t, verifier), oauth2.VerifierOption(verifier))
	require.NoError(t, err)
	oldSession := b.sdkSession(t, token.AccessToken)
	original := browserMCPGrantRevision(t, b.engine, b.server.URL, b.login, b.credential.ID)
	renamed := b.patch(t, b.login, map[string]any{"base_revision": original, "name": "weekend on-call"})
	require.Equal(t, http.StatusOK, renamed.Code)
	var result editMCPResult
	require.NoError(t, common.Unmarshal(renamed.Body.Bytes(), &result))
	require.True(t, result.Success)
	require.False(t, result.Data.Reconnect)
	require.Equal(t, "weekend on-call", result.Data.Credential.Name)
	require.NotEqual(t, original, result.Data.Credential.Revision)
	tools, err := oldSession.ListTools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, tools.Tools, 1)
	assert.Equal(t, "usage_logs", tools.Tools[0].Name)

	scopeEdit := map[string]any{"base_revision": original, "scopes": []string{"user_list"}}
	require.Equal(t, http.StatusConflict, b.patch(t, b.login, scopeEdit).Code)
	scopeEdit["base_revision"] = result.Data.Credential.Revision
	resp := b.patch(t, b.login, scopeEdit)
	require.Equal(t, http.StatusOK, resp.Code)
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &result))
	require.True(t, result.Success)
	require.True(t, result.Data.Reconnect)
	assert.Equal(t, b.credential.ID, result.Data.Credential.ID)
	assert.ElementsMatch(t, []string{"user_list"}, result.Data.Credential.Scopes)
	_, err = oldSession.ListTools(t.Context(), nil)
	require.ErrorContains(t, err, http.StatusText(http.StatusUnauthorized))
	newVerifier := oauth2.GenerateVerifier()
	newToken, err := b.client.Exchange(b.ctx, b.approvedCode(t, newVerifier), oauth2.VerifierOption(newVerifier))
	require.NoError(t, err)
	_, err = b.client.TokenSource(b.ctx, &oauth2.Token{RefreshToken: token.RefreshToken}).Token()
	var oauthErr *oauth2.RetrieveError
	require.ErrorAs(t, err, &oauthErr)
	assert.Equal(t, "invalid_grant", oauthErr.ErrorCode)
	newSession := b.sdkSession(t, newToken.AccessToken)
	tools, err = newSession.ListTools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, tools.Tools, 1)
	assert.Equal(t, "user_list", tools.Tools[0].Name)
}

func TestMCPEditRejectsStaleConsentAndUnexchangedCode(t *testing.T) {
	b := newMCPEditBrowser(t)
	verifier := oauth2.GenerateVerifier()
	code := b.approvedCode(t, verifier)
	waitingVerifier := oauth2.GenerateVerifier()
	flow := beginMCPBrowserGrant(t, b.engine, b.authURL(waitingVerifier))
	approve := map[string]any{"request": flow.handle, "credential_id": b.credential.ID, "approve": true}
	preview := mcpOAuthConsentRequest(t, b.engine, b.server.URL+"/api/mcp/oauth/preview", b.server.URL, b.login, flow.cookie, map[string]any{"request": flow.handle})
	require.Equal(t, http.StatusOK, preview.Code)
	revision := browserMCPGrantRevision(t, b.engine, b.server.URL, b.login, b.credential.ID)
	// An expiry edit invalidates an already delivered code as well as a consent tab
	// that still displays the old expiry.
	updated := b.patch(t, b.login, map[string]any{"base_revision": revision, "expires_at": b.credential.ExpiresAt - 3600})
	require.Equal(t, http.StatusOK, updated.Code)
	var result editMCPResult
	require.NoError(t, common.Unmarshal(updated.Body.Bytes(), &result))
	require.True(t, result.Data.Reconnect)
	_, err := b.client.Exchange(b.ctx, code, oauth2.VerifierOption(verifier))
	var oauthErr *oauth2.RetrieveError
	require.ErrorAs(t, err, &oauthErr)
	assert.Equal(t, "invalid_grant", oauthErr.ErrorCode)
	target := b.server.URL + "/api/mcp/oauth/consent"
	missing := mcpOAuthConsentRequest(t, b.engine, target, b.server.URL, b.login, flow.cookie, approve)
	require.Equal(t, http.StatusBadRequest, missing.Code)
	approve["credential_revision"] = revision
	stale := mcpOAuthConsentRequest(t, b.engine, target, b.server.URL, b.login, flow.cookie, approve)
	require.Equal(t, http.StatusConflict, stale.Code)
	assert.NotContains(t, stale.Body.String(), "redirect_uri")
	approve["credential_revision"] = browserMCPGrantRevision(t, b.engine, b.server.URL, b.login, b.credential.ID)
	approved := mcpOAuthConsentRequest(t, b.engine, target, b.server.URL, b.login, flow.cookie, approve)
	require.Equal(t, http.StatusOK, approved.Code)
	var callback struct {
		Data struct {
			RedirectURI string `json:"redirect_uri"`
		}
	}
	require.NoError(t, common.Unmarshal(approved.Body.Bytes(), &callback))
	redirect, err := url.Parse(callback.Data.RedirectURI)
	require.NoError(t, err)
	_, err = b.client.Exchange(b.ctx, redirect.Query().Get("code"), oauth2.VerifierOption(waitingVerifier))
	require.NoError(t, err)
}

func TestMCPDelegationEditCannotTransferOwnershipOrReviveLegacy(t *testing.T) {
	b := newMCPEditBrowser(t)
	revision := browserMCPGrantRevision(t, b.engine, b.server.URL, b.login, b.credential.ID)
	changes := map[string]any{"base_revision": revision, "scopes": []string{"user_list"}}
	another := model.User{Username: "another-owner", AffCode: "edit-other", Status: common.UserStatusEnabled, Role: common.RoleRootUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&another).Error)
	login, err := service.CreateLoginSession(another.Id, "password", "127.0.0.1", "another operator")
	require.NoError(t, err)
	denied := b.patch(t, login.AccessToken, changes)
	assert.Equal(t, http.StatusNotFound, denied.Code)
	assert.NotContains(t, denied.Body.String(), b.credential.Name)
	assert.Equal(t, revision, browserMCPGrantRevision(t, b.engine, b.server.URL, b.login, b.credential.ID))
	legacy := model.MCPCredential{OwnerID: b.credential.OwnerID, OwnerRole: common.RoleAdminUser, OwnerAuthVersion: 1, Name: "old static grant", SecretHash: common.GetUUID(), Scopes: []string{"usage_logs"}, ExpiresAt: b.credential.ExpiresAt}
	require.NoError(t, model.DB.Create(&legacy).Error)
	changes["base_revision"] = legacy.ManagementRevision()
	refused := mcpPanelJSON(t, b.engine, b.server.URL, b.login, http.MethodPatch, "/api/mcp-credentials/"+strconv.Itoa(legacy.ID), changes)
	assert.Equal(t, http.StatusNotFound, refused.Code)
	var stored model.MCPCredential
	require.NoError(t, model.DB.First(&stored, legacy.ID).Error)
	assert.False(t, stored.OAuthEnabled)
	assert.Equal(t, legacy.Scopes, stored.Scopes)

	_, err = model.BumpUserAuthVersion(b.credential.OwnerID)
	require.NoError(t, err)
	newLogin, err := service.CreateLoginSession(b.credential.OwnerID, "password", "127.0.0.1", "after account security change")
	require.NoError(t, err)
	panel := mcpPanelJSON(t, b.engine, b.server.URL, newLogin.AccessToken, http.MethodGet, "/api/mcp-credentials/", nil)
	require.Equal(t, http.StatusOK, panel.Code)
	var list struct {
		Data struct{ Credentials []model.MCPCredential }
	}
	require.NoError(t, common.Unmarshal(panel.Body.Bytes(), &list))
	require.Len(t, list.Data.Credentials, 2)
	var ids []int
	for _, row := range list.Data.Credentials {
		assert.Empty(t, row.Revision, "unusable grants remain available for revocation only")
		ids = append(ids, row.ID)
	}
	require.ElementsMatch(t, []int{b.credential.ID, legacy.ID}, ids)
	changes["base_revision"] = revision
	assert.Equal(t, http.StatusNotFound, b.patch(t, newLogin.AccessToken, changes).Code)
	revoked := mcpPanelJSON(t, b.engine, b.server.URL, newLogin.AccessToken, http.MethodDelete, b.panelPath, nil)
	require.Equal(t, http.StatusOK, revoked.Code)
	var remaining int64
	require.NoError(t, model.DB.Model(&model.MCPCredential{}).Where("id = ?", b.credential.ID).Count(&remaining).Error)
	assert.Zero(t, remaining)
}
