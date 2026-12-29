package router

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPSubscriptionRetriesDoNotDuplicateBusinessAudit(t *testing.T) {
	engine := setupLoginOriginRouter(t)
	configureMCPOAuth(t, "https://main.example")
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.MCPSubscriptionReceipt{}, &model.Task{}))
	payment := operation_setting.GetPaymentSetting()
	oldConfirmed, oldVersion := payment.ComplianceConfirmed, payment.ComplianceTermsVersion
	payment.ComplianceConfirmed, payment.ComplianceTermsVersion = true, operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() { payment.ComplianceConfirmed, payment.ComplianceTermsVersion = oldConfirmed, oldVersion })
	owner := model.User{Username: "receipt-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "sub-ops"}
	require.NoError(t, model.DB.Create(&owner).Error)
	target := model.User{Username: "subscriber", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "sub-user"}
	require.NoError(t, model.DB.Create(&target).Error)
	plan := model.SubscriptionPlan{Title: "Monthly", DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1}
	require.NoError(t, model.DB.Create(&plan).Error)
	cred := model.MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "subscriptions", Scopes: []string{model.MCPDashboardAPIScope}}
	require.NoError(t, model.CreateMCPOAuthDelegation(t.Context(), &cred, cred.Scopes))
	key := exchangeMCPTestDelegation(t, &cred, owner, "https://main.example").AccessToken

	call := func(operation, body string) bool {
		t.Helper()
		args := map[string]any{"action": "call", "operation": operation, "path_params": fmt.Sprintf(`{"id":"%d"}`, target.Id), "body": body}
		data, err := common.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": model.MCPDashboardAPIScope, "arguments": args}})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "https://main.example/mcp", bytes.NewReader(data))
		req.RemoteAddr = "198.51.100.42:9222"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var rpc struct {
			Result *struct {
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &rpc))
		require.NotNil(t, rpc.Result, rec.Body.String())
		return !rpc.Result.IsError
	}
	logCount := func(userID int) int64 {
		t.Helper()
		var count int64
		require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id = ? AND type = ? AND content <> ?", userID, model.LogTypeManage, "MCP dashboard_admin_api").Count(&count).Error)
		return count
	}
	bare := fmt.Sprintf(`{"plan_id":%d}`, plan.Id)
	require.False(t, call("user_subscription_assign", bare))
	assign := fmt.Sprintf(`{"plan_id":%d,"request_key":"c4130071-11ae-4329-babc-bf0f548774e6"}`, plan.Id)
	require.True(t, call("user_subscription_assign", assign))
	assignmentAudit := logCount(owner.Id)
	require.Positive(t, assignmentAudit)
	require.True(t, call("user_subscription_assign", assign))
	assert.Equal(t, assignmentAudit, logCount(owner.Id))
	reset := fmt.Sprintf(`{"plan_id":%d,"advance_reset_time":true,"request_key":"668aaad1-ce00-4846-a426-4af7331ef0f0"}`, plan.Id)
	require.True(t, call("user_subscription_reset", reset))
	require.Equal(t, assignmentAudit+1, logCount(owner.Id))
	require.EqualValues(t, 1, logCount(target.Id))
	require.True(t, call("user_subscription_reset", reset))
	assert.Equal(t, assignmentAudit+1, logCount(owner.Id))
	assert.EqualValues(t, 1, logCount(target.Id))
}
