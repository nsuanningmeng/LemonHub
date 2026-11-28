package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mcpBearerTransport struct {
	token     string
	transport http.RoundTripper
}

func (rt mcpBearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+rt.token)
	return rt.transport.RoundTrip(req)
}

func TestMCPRemoteCredentialLifecycle(t *testing.T) {
	engine := setupLoginOriginRouter(t)
	server := httptest.NewTLSServer(engine)
	configureMCPOAuth(t, server.URL)
	t.Cleanup(server.Close)
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}, &model.Channel{}))
	owner := model.User{Username: "mcp-site-owner", Status: common.UserStatusEnabled, Role: common.RoleRootUser, AuthVersion: 1, AffCode: "mcp-owner"}
	owner.SetAccessToken("mcp-router-personal-token")
	require.NoError(t, model.DB.Create(&owner).Error)
	require.NoError(t, model.DB.Create(&model.Channel{Name: "visible channel", Key: "hidden provider key"}).Error)
	bundle, err := service.CreateLoginSession(owner.Id, "password", "127.0.0.1", "router test")
	require.NoError(t, err)
	panel := func(method, path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, server.URL+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	const createBody = `{"name":"ops","scopes":["channel_list"]}`
	const path = "/api/mcp-credentials/"
	require.Equal(t, http.StatusForbidden, panel("POST", path, owner.GetAccessToken(), createBody).Code)
	w := panel("POST", path, bundle.AccessToken, createBody)
	require.Equal(t, http.StatusOK, w.Code)
	var issue struct {
		Success bool
		Data    struct {
			Credential model.MCPCredential
		}
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &issue))
	require.True(t, issue.Success)
	require.Positive(t, issue.Data.Credential.ID)
	assert.NotContains(t, w.Body.String(), `"secret"`)
	assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	w = panel("GET", path, bundle.AccessToken, "")
	assert.NotContains(t, w.Body.String(), `"secret"`)
	assert.Contains(t, w.Body.String(), "channel_list")
	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		Client:              server.Client(),
		PreregisteredClient: &oauthex.ClientCredentials{Issuer: server.URL, ClientID: mcpTestClientID},
		RedirectURL:         mcpTestCallback,
		RequestRefreshToken: true,
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			callback := approveMCPBrowserGrant(t, engine, args.URL, bundle.AccessToken, issue.Data.Credential.ID)
			params := callback.Query()
			return &auth.AuthorizationResult{Code: params.Get("code"), State: params.Get("state"), Iss: params.Get("iss")}, nil
		},
	})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "integration-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: server.Client(), OAuthHandler: handler}, nil)
	require.NoError(t, err)
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, list.Tools, 1)
	assert.Equal(t, "channel_list", list.Tools[0].Name)
	require.NotNil(t, list.Tools[0].Annotations)
	assert.True(t, list.Tools[0].Annotations.ReadOnlyHint)
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "channel_list"})
	require.NoError(t, err)
	require.False(t, res.IsError)
	require.Len(t, res.Content, 1)
	body := res.Content[0].(*mcp.TextContent).Text
	assert.Contains(t, body, "visible channel")
	assert.NotContains(t, body, "hidden provider key")
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "channel_list", Arguments: map[string]any{"limit": 0}})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "channel_set_status", Arguments: map[string]any{"id": 1, "enabled": false}})
	require.Error(t, err)
	var log model.Log
	require.NoError(t, model.LOG_DB.Where("content = ?", "MCP channel_list").First(&log).Error)
	assert.Contains(t, log.Other, "credential_id")
	tokenSource, err := handler.TokenSource(ctx)
	require.NoError(t, err)
	require.NotNil(t, tokenSource)
	tokens, err := tokenSource.Token()
	require.NoError(t, err)
	require.NotEmpty(t, tokens.AccessToken)
	require.NotEmpty(t, tokens.RefreshToken)
	assert.NotContains(t, log.Other, tokens.AccessToken)
	assert.NotContains(t, log.Other, tokens.RefreshToken)
	require.Equal(t, http.StatusUnauthorized, panel("GET", path, tokens.AccessToken, "").Code)
	require.Equal(t, http.StatusOK, panel("DELETE", path+strconv.Itoa(issue.Data.Credential.ID), bundle.AccessToken, "").Code)
	revoked := panel("POST", "/mcp", tokens.AccessToken, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	require.Equal(t, http.StatusUnauthorized, revoked.Code)
	assert.Contains(t, revoked.Header().Get("WWW-Authenticate"), server.URL+"/.well-known/oauth-protected-resource/mcp")
}

func TestMCPTransportBoundary(t *testing.T) {
	configureMCPOAuth(t, "https://main.example")
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	engine := gin.New()
	SetApiRouter(engine)
	for _, tc := range []struct {
		method, path, origin, content string
		status                        int
	}{
		{"GET", "/mcp", "", "", 405},
		{"DELETE", "/mcp", "", "", 405},
		{"POST", "/mcp?access_token=unused", "", "application/json", 400},
		{"POST", "/mcp", "https://untrusted.example", "application/json", 403},
		{"POST", "/mcp", "", "text/plain", 415},
		{"POST", "/mcp", "", "application/json", 401},
	} {
		req := httptest.NewRequest(tc.method, "https://main.example"+tc.path, strings.NewReader("{}"))
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.content != "" {
			req.Header.Set("Content-Type", tc.content)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, tc.status, w.Code)
		assert.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	}
}

func TestMCPActivityToolsRequireAnActiveBoundCredential(t *testing.T) {
	engine := setupLoginOriginRouter(t)
	server := httptest.NewTLSServer(engine)
	configureMCPOAuth(t, server.URL)
	t.Cleanup(server.Close)
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}, &model.MCPSurveyCampaign{}))
	owner := model.User{Username: "activity-owner", AffCode: "activity-owner", Status: common.UserStatusEnabled, Role: common.RoleRootUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&owner).Error)
	ctx := t.Context()
	bundle, err := service.CreateLoginSession(owner.Id, "password", "127.0.0.1", "activity test")
	require.NoError(t, err)
	campaign, err := model.CreateMCPSurveyCampaign(ctx, owner.Id, owner.AuthVersion, "temporary", "Temporary activity", 5, time.Now().Add(time.Hour).Unix())
	require.NoError(t, err)
	panel := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, server.URL+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	const path = "/api/mcp-credentials/"
	const grant = "survey_reward_grant"
	const daily = "ticket_list"
	list := panel("GET", path, "")
	require.Equal(t, http.StatusOK, list.Code)
	var catalog struct {
		Data struct {
			Tools []string `json:"available_tools"`
		}
	}
	require.NoError(t, common.Unmarshal(list.Body.Bytes(), &catalog))
	assert.Contains(t, catalog.Data.Tools, daily)
	assert.NotContains(t, catalog.Data.Tools, grant)

	id := strconv.Itoa(campaign.ID)
	body := `{"name":"temporary bot","scopes":["ticket_list","survey_reward_grant"],"survey_campaign_id":` + id + `}`
	issued := panel("POST", path, body)
	require.Equal(t, http.StatusOK, issued.Code)
	var result struct {
		Data struct{ Credential model.MCPCredential }
	}
	require.NoError(t, common.Unmarshal(issued.Body.Bytes(), &result))
	require.Positive(t, result.Data.Credential.ID)
	access := exchangeMCPTestDelegation(t, &result.Data.Credential, owner, server.URL).AccessToken
	client := mcp.NewClient(&mcp.Implementation{Name: "temporary bot", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: mcpBearerTransport{access, server.Client().Transport}}}, nil)
	require.NoError(t, err)
	defer session.Close()
	active, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, active.Tools, 2)
	assert.ElementsMatch(t, []string{daily, grant}, []string{active.Tools[0].Name, active.Tools[1].Name})

	end := panel("POST", "/api/mcp/survey-campaigns/"+id+"/end", "{}")
	require.Equal(t, http.StatusOK, end.Code)
	var ended struct{ Success bool }
	require.NoError(t, common.Unmarshal(end.Body.Bytes(), &ended))
	require.True(t, ended.Success)
	after, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, after.Tools, 1)
	assert.Equal(t, daily, after.Tools[0].Name)
	_, err = session.CallTool(ctx, &mcp.CallToolParams{Name: grant, Arguments: map[string]any{"user_id": owner.Id, "submission_id": "cached-call"}})
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, panel("POST", path, body).Code)
}
