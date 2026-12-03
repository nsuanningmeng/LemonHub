package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPManagementMalformedPathsNeverRedirectCredentials(t *testing.T) {
	engine := setupLoginOriginRouter(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/mcp-credentials"}, {http.MethodPost, "/api/mcp-credentials"},
		{http.MethodPatch, "/api/mcp-credentials/1"}, {http.MethodPatch, "/api/mcp-credentials/1/"},
		{http.MethodDelete, "/api/mcp-credentials/1/"},
		{http.MethodPost, "/api/mcp/survey-campaigns/"}, {http.MethodPost, "/api/mcp/survey-campaigns/1/end/"},
		{http.MethodPost, "/api/mcp/survey-campaigns/1/evidence/"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-Forwarded-Prefix", "/dashboard")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.GreaterOrEqual(t, w.Code, http.StatusBadRequest, tc.path)
		assert.Empty(t, w.Header().Get("Location"), tc.path)
		assert.Contains(t, w.Header().Get("Cache-Control"), "no-store", tc.path)
	}
}

func TestMCPCanRevokeWhileOperatorConsentRequestsAreActive(t *testing.T) {
	const issuer = "https://main.example"
	engine := setupLoginOriginRouter(t)
	configureMCPOAuth(t, issuer)
	require.NoError(t, model.DB.AutoMigrate(&model.MCPCredential{}))
	operator := model.User{Username: "operator", AffCode: "operator", Status: common.UserStatusEnabled, Role: common.RoleAdminUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&operator).Error)
	login, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "operator browser")
	require.NoError(t, err)
	credential := model.MCPCredential{OwnerID: operator.Id, OwnerRole: operator.Role, OwnerAuthVersion: 1, Name: "logs", Scopes: model.MCPToolScopes{"usage_logs"}}
	require.NoError(t, model.CreateMCPOAuthDelegation(t.Context(), &credential, credential.Scopes))

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan int, 2)
	var workers sync.WaitGroup
	defer func() { close(release); workers.Wait() }()
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, issuer+"/api/mcp/oauth/preview", &mcpManagementBody{
			Reader:     strings.NewReader("{}"),
			beforeRead: func() { entered <- struct{}{}; <-release },
		})
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", issuer)
		req.Header.Set("Authorization", "Bearer "+login.AccessToken)
		workers.Go(func() {
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			done <- w.Code
		})
		select {
		case <-entered:
		case code := <-done:
			t.Fatalf("preview exited before reading its authorized request: HTTP %d", code)
		}
	}
	revoke := httptest.NewRequest(http.MethodDelete, issuer+"/api/mcp-credentials/"+strconv.Itoa(credential.ID), nil)
	revoke.Header.Set("Authorization", "Bearer "+login.AccessToken)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, revoke)
	require.Equal(t, http.StatusOK, w.Code)
	var result struct{ Success bool }
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	assert.True(t, result.Success)
}

func TestMCPBrowserManagementRoleMatrix(t *testing.T) {
	for _, tc := range []struct {
		name        string
		role, site  int
		mcp, survey bool
	}{
		{"member", common.RoleCommonUser, 0, false, false},
		{"site-admin", common.RoleSubSiteAdmin, 3, false, false},
		{"tenant-owner", common.RoleRootUser, 3, false, false},
		{"operator", common.RoleAdminUser, 0, true, false},
		{"owner", common.RoleRootUser, 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := setupLoginOriginRouter(t)
			configureMCPOAuth(t, "https://main.example")
			require.NoError(t, model.DB.AutoMigrate(&model.MCPCredential{}, &model.MCPSurveyCampaign{}, &model.MCPSurveyEvidence{}, &model.CasbinRule{}))
			actor := model.User{Username: tc.name, AffCode: tc.name, Role: tc.role, SiteId: tc.site, Status: common.UserStatusEnabled, AuthVersion: 1}
			require.NoError(t, model.DB.Create(&actor).Error)
			bundle, err := service.CreateLoginSession(actor.Id, "password", "127.0.0.1", "manager test")
			require.NoError(t, err)
			request := func(method, path, body string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, path, strings.NewReader(body))
				r.RemoteAddr = "192.0.2." + strconv.Itoa(actor.Id) + ":1234"
				r.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, r)
				return w
			}
			var profile struct {
				Data struct {
					CanManageMCP bool `json:"can_manage_mcp_credentials"`
				}
			}
			self := request("GET", "/api/user/self", "")
			require.Equal(t, http.StatusOK, self.Code)
			require.NoError(t, common.Unmarshal(self.Body.Bytes(), &profile))
			assert.Equal(t, tc.mcp, profile.Data.CanManageMCP)
			want := http.StatusForbidden
			if tc.mcp {
				want = http.StatusOK
			}
			const path = "/api/mcp-credentials/"
			assert.Equal(t, want, request("GET", path, "").Code)
			issued := request("POST", path, `{"name":"read","scopes":["usage_logs"]}`)
			require.Equal(t, want, issued.Code)
			id := 1
			revision := strings.Repeat("a", 64)
			if tc.mcp {
				var result struct {
					Success bool
					Data    struct{ Credential model.MCPCredential }
				}
				require.NoError(t, common.Unmarshal(issued.Body.Bytes(), &result))
				require.True(t, result.Success)
				require.Positive(t, result.Data.Credential.ID)
				id = result.Data.Credential.ID
				revision = result.Data.Credential.Revision
			}
			edited := request("PATCH", path+strconv.Itoa(id), `{"name":"renamed","base_revision":"`+revision+`"}`)
			require.Equal(t, want, edited.Code, edited.Body.String())
			if tc.mcp {
				var result struct {
					Success bool
					Data    struct{ Credential model.MCPCredential }
				}
				require.NoError(t, common.Unmarshal(edited.Body.Bytes(), &result))
				require.True(t, result.Success)
				assert.Equal(t, "renamed", result.Data.Credential.Name)
				assert.Equal(t, id, result.Data.Credential.ID)
			}
			assert.Equal(t, want, request("DELETE", path+strconv.Itoa(id), "").Code)
			want = http.StatusForbidden
			if tc.survey {
				want = http.StatusOK
			}
			const campaign = "/api/mcp/survey-campaigns"
			endsAt := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
			res := request("POST", campaign, `{"campaign_key":"roles","title":"roles","quota_units":10,"ends_at":`+endsAt+`}`)
			require.Equal(t, want, res.Code)
			const entries = `{"entries":[{"user_id":1,"submission_id":"completed","previously_credited":false}]}`
			evidence := request("POST", campaign+"/1/evidence", entries)
			require.Equal(t, want, evidence.Code)
			end := request("POST", campaign+"/1/end", `{}`)
			require.Equal(t, want, end.Code)
			if tc.survey {
				for _, response := range []*httptest.ResponseRecorder{res, evidence, end} {
					var result struct{ Success bool }
					require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
					require.True(t, result.Success, response.Body.String())
				}
				afterEnd := request("POST", campaign+"/1/evidence", entries)
				require.Equal(t, http.StatusOK, afterEnd.Code)
				var refused struct {
					Success bool
					Code    string
				}
				require.NoError(t, common.Unmarshal(afterEnd.Body.Bytes(), &refused))
				assert.False(t, refused.Success)
				assert.Equal(t, i18n.MsgMCPSurveyInactive, refused.Code)
			}
		})
	}
}

type mcpManagementBody struct {
	io.Reader
	beforeRead func()
}

func (body *mcpManagementBody) Read(p []byte) (int, error) {
	if body.beforeRead != nil {
		body.beforeRead()
		body.beforeRead = nil
	}
	return body.Reader.Read(p)
}

func TestMCPManagementRevalidatesAfterReceivingBody(t *testing.T) {
	endsAt := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	for _, tc := range []struct {
		name, path, data string
		revokeSession    bool
	}{
		{"logout during credential request", "/api/mcp-credentials/", `{"name":"read","scopes":["usage_logs"]}`, true},
		{"demotion during campaign request", "/api/mcp/survey-campaigns", `{"campaign_key":"invalid","title":"invalid","quota_units":10,"ends_at":` + endsAt + `}`, false},
		{"logout during campaign end request", "/api/mcp/survey-campaigns/1/end", `{}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := setupLoginOriginRouter(t)
			require.NoError(t, model.DB.AutoMigrate(&model.MCPCredential{}, &model.MCPSurveyCampaign{}))
			actor := model.User{Username: "owner", AffCode: "owner", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
			require.NoError(t, model.DB.Create(&actor).Error)
			bundle, err := service.CreateLoginSession(actor.Id, "password", "127.0.0.1", "manager test")
			require.NoError(t, err)
			body := &mcpManagementBody{Reader: strings.NewReader(tc.data), beforeRead: func() {
				if tc.revokeSession {
					revoked, err := model.RevokeUserSession(actor.Id, bundle.Session.SID, "logout")
					require.NoError(t, err)
					require.True(t, revoked)
				} else {
					require.NoError(t, model.DB.Model(&actor).Update("role", common.RoleCommonUser).Error)
				}
			}}
			r := httptest.NewRequest(http.MethodPost, tc.path, body)
			r.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, r)
			require.Nil(t, body.beforeRead)
			require.Equal(t, http.StatusForbidden, w.Code)
			for _, table := range []any{&model.MCPCredential{}, &model.MCPSurveyCampaign{}} {
				var count int64
				require.NoError(t, model.DB.Model(table).Count(&count).Error)
				assert.Zero(t, count)
			}
		})
	}
}
