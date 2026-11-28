package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPAdminSubscriptionUsesLiveDashboardAuthorization(t *testing.T) {
	engine := setupLoginOriginRouter(t)
	server := httptest.NewTLSServer(engine)
	configureMCPOAuth(t, server.URL)
	t.Cleanup(server.Close)
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}, &model.SubscriptionPlan{}))
	pay := operation_setting.GetPaymentSetting()
	originalConfirmed, originalVersion := pay.ComplianceConfirmed, pay.ComplianceTermsVersion
	pay.ComplianceConfirmed, pay.ComplianceTermsVersion = true, operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() { pay.ComplianceConfirmed, pay.ComplianceTermsVersion = originalConfirmed, originalVersion })
	owner := model.User{Username: "subscription-operator", Status: common.UserStatusEnabled, Role: common.RoleAdminUser, AuthVersion: 1, AffCode: "mcp-subs"}
	require.NoError(t, model.DB.Create(&owner).Error)
	plan := model.SubscriptionPlan{Title: "Operator test", Enabled: true}
	require.NoError(t, model.DB.Create(&plan).Error)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	creds := model.MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "subscription operations", Scopes: []string{"dashboard_admin_api"}}
	require.NoError(t, model.CreateMCPOAuthDelegation(ctx, &creds, creds.Scopes))
	access := exchangeMCPTestDelegation(t, &creds, owner, server.URL).AccessToken
	client := mcp.NewClient(&mcp.Implementation{Name: "ops", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: mcpBearerTransport{access, server.Client().Transport}}}, nil)
	require.NoError(t, err)
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	require.Len(t, tools.Tools, 1)
	require.Equal(t, "dashboard_admin_api", tools.Tools[0].Name)
	call := func(args map[string]any) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "dashboard_admin_api", Arguments: args})
		require.NoError(t, err)
		require.Len(t, result.Content, 1)
		return result
	}
	list := call(map[string]any{"action": "list", "filter": "subscription_plan"})
	require.False(t, list.IsError)
	assert.Contains(t, list.Content[0].(*mcp.TextContent).Text, "subscription_plan_set_status")
	hardDelete := call(map[string]any{"action": "call", "operation": "user_subscription_delete", "path_params": `{"id":"1"}`})
	require.True(t, hardDelete.IsError, "historical subscriptions must remain available for deferred billing")
	assert.Contains(t, hardDelete.Content[0].(*mcp.TextContent).Text, "not authorized")
	readRevision := func() string {
		t.Helper()
		plans := call(map[string]any{"action": "call", "operation": "subscription_plan_list"})
		require.False(t, plans.IsError, plans.Content[0].(*mcp.TextContent).Text)
		var envelope struct {
			Data []struct {
				ID       int    `json:"id"`
				Title    string `json:"title"`
				Revision string `json:"revision"`
			} `json:"data"`
		}
		require.NoError(t, common.UnmarshalJsonStr(plans.Content[0].(*mcp.TextContent).Text, &envelope))
		require.Len(t, envelope.Data, 1)
		require.Equal(t, plan.Id, envelope.Data[0].ID)
		require.Equal(t, plan.Title, envelope.Data[0].Title)
		require.Len(t, envelope.Data[0].Revision, 64)
		return envelope.Data[0].Revision
	}
	revision := readRevision()
	params := `{"id":"` + strconv.Itoa(plan.Id) + `"}`
	setStatus := func(body, revision string) *mcp.CallToolResult {
		t.Helper()
		args := map[string]any{"action": "call", "operation": "subscription_plan_set_status", "path_params": params, "body": body}
		if revision != "" {
			args["base_revision"] = revision
		}
		return call(args)
	}
	missing := setStatus(`{"enabled":false}`, "")
	require.True(t, missing.IsError)
	assert.Contains(t, missing.Content[0].(*mcp.TextContent).Text, "base_revision")
	write := setStatus(`{"enabled":false}`, revision)
	require.False(t, write.IsError, write.Content[0].(*mcp.TextContent).Text)
	stale := setStatus(`{"enabled":true}`, revision)
	require.True(t, stale.IsError)
	assert.Contains(t, stale.Content[0].(*mcp.TextContent).Text, "resource changed")
	var stored model.SubscriptionPlan
	require.NoError(t, model.DB.First(&stored, plan.Id).Error)
	assert.False(t, stored.Enabled)
	var audit model.Log
	require.NoError(t, model.LOG_DB.Where("content = ?", "MCP dashboard_admin_api").Order("id DESC").First(&audit).Error)
	assert.Contains(t, audit.Other, "subscription_plan_set_status")
	assert.NotContains(t, audit.Other, access)
	fresh := readRevision()
	pay.ComplianceConfirmed = false
	denied := setStatus(`{"enabled":true}`, fresh)
	require.True(t, denied.IsError, "the native payment compliance gate must still apply")
	require.NoError(t, model.DB.First(&stored, plan.Id).Error)
	assert.False(t, stored.Enabled)
	require.NoError(t, model.RevokeMCPCredential(ctx, owner.Id, creds.ID))
	_, err = session.ListTools(ctx, nil)
	require.Error(t, err)
}

func TestMCPAdminSubscriptionRejectsPartialReplacementAndUnsafeDuration(t *testing.T) {
	const create = `{"plan":{"title":"Monthly","price_amount":9,"enabled":false,"total_amount":100,"duration_unit":"month","duration_value":1}}`
	assert.True(t, subscriptionPlanBody(false)([]byte(create)))
	assert.False(t, subscriptionPlanBody(true)([]byte(create)), "full replacement would otherwise clear provider mappings and group settings")
	assert.False(t, subscriptionPlanBody(false)([]byte(`{"plan":{"title":"Large","price_amount":9,"enabled":true,"total_amount":100,"duration_unit":"year","duration_value":999}}`)))
	assert.False(t, subscriptionPlanBody(false)([]byte(`{"plan":{"title":"Incomplete","price_amount":9,"enabled":true,"total_amount":100,"duration_unit":"custom","duration_value":0}}`)))
}
