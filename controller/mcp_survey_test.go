package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMCPSurveyGrantCannotChooseCampaignOrAmount(t *testing.T) {
	valid := model.MCPCredential{ID: 4, OwnerID: 5, OwnerRole: common.RoleRootUser, SurveyCampaignID: 12, SurveyGrantEndsAt: time.Now().Add(time.Hour).Unix(), Scopes: model.MCPToolScopes{"survey_reward_grant"}}
	scopedArgs := map[string]any{"user_id": 7, "submission_id": "completed-7"}
	for _, tc := range []struct {
		name       string
		credential *model.MCPCredential
		actor      int
		args       map[string]any
	}{
		{"missing credential", nil, 5, scopedArgs},
		{"different owner", &valid, 6, scopedArgs},
		{"missing capability", &model.MCPCredential{ID: 4, OwnerID: 5, OwnerRole: common.RoleRootUser, SurveyCampaignID: 12}, 5, scopedArgs},
		{"unbound campaign", &model.MCPCredential{ID: 4, OwnerID: 5, OwnerRole: common.RoleRootUser, SurveyGrantEndsAt: valid.SurveyGrantEndsAt, Scopes: valid.Scopes}, 5, scopedArgs},
		{"override amount", &valid, 5, map[string]any{"user_id": 7, "submission_id": "completed-7", "quota_units": 999}},
		{"override campaign", &valid, 5, map[string]any{"user_id": 7, "submission_id": "completed-7", "campaign_id": 13}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("id", tc.actor)
			c.Set("mcp_credential", tc.credential)
			_, err := GrantMCPSurveyReward(c, tc.args)
			require.ErrorIs(t, err, mcpError("Verified survey reward unavailable"))
		})
	}
}

func TestMCPSurveyAdminRejectsInvalidCampaignRequests(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		body    string
		code    string
	}{
		{"ambiguous amount", CreateMCPSurveyCampaign, `{"campaign_key":"q","title":"Q","quota_units":1,"quota_units":20,"ends_at":4102444800}`, i18n.MsgMCPSurveyInvalid},
		{"missing deadline", CreateMCPSurveyCampaign, `{"campaign_key":"q","title":"Q","quota_units":1}`, i18n.MsgMCPSurveyDeadlineRequired},
		{"ambiguous deadline", CreateMCPSurveyCampaign, `{"campaign_key":"q","title":"Q","quota_units":1,"ends_at":4102444800,"ends_at":4102444810}`, i18n.MsgMCPSurveyInvalid},
		{"ambiguous prior payment", ImportMCPSurveyEvidence, `{"entries":[{"user_id":1,"submission_id":"q1","previously_credited":true,"previously_credited":false}]}`, i18n.MsgMCPSurveyInvalid},
		{"override campaign to end", EndMCPSurveyCampaign, `{"campaign_id":2}`, i18n.MsgInvalidParams},
		{"end with null body", EndMCPSurveyCampaign, `null`, i18n.MsgInvalidParams},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			c.Request.Header.Set("Accept-Language", "zh-TW")
			c.Params = gin.Params{{Key: "id", Value: "1"}}
			tc.handler(c)
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
				Code    string `json:"code"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.False(t, result.Success)
			require.Equal(t, tc.code, result.Code)
			require.Equal(t, i18n.Translate(i18n.LangZhTW, tc.code), result.Message)
		})
	}
}
