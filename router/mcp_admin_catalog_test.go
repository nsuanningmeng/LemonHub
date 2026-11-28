package router

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPAdminCatalogBindsReviewedDashboardRoutesOnly(t *testing.T) {
	engine := gin.New()
	SetApiRouter(engine)
	// Extending a dashboard group must never extend the agent's authority.
	engine.GET("/api/vendors/export-private", func(*gin.Context) {})
	bridge := mcpAdminBridge{engine: engine}
	bridge.freeze(mcpAdminCatalog)
	require.Len(t, bridge.routes, len(mcpAdminCatalog), "every declared operation must still match its dashboard route")
	for _, path := range []string{"/api/vendors/export-private", "/api/models/sync_upstream", "/api/system-task/log-cleanup", "/api/log/request_body/:request_id", "/api/site/:id/wallet/recharge"} {
		for _, route := range bridge.routes {
			assert.NotEqual(t, path, route.Path)
		}
	}
}

func TestMCPAdminCatalogValidationPreventsImplicitReplacementAndUnreviewedFields(t *testing.T) {
	registered := map[string]mcpAdminRoute{}
	for _, op := range mcpAdminCatalog {
		registered[op.Name] = op
	}
	for _, tc := range []struct {
		name  string
		op    string
		q     url.Values
		body  string
		valid bool
	}{
		{"partial model status", "model_catalog_update", url.Values{"status_only": {"true"}}, `{"id":2,"status":0}`, true},
		{"partial model replacement", "model_catalog_update", nil, `{"id":2,"status":0}`, false},
		{"status with extra fields", "model_catalog_update", url.Values{"status_only": {"true"}}, `{"id":2,"status":1,"name_rule":1}`, false},
		{"unknown model fields", "model_catalog_create", nil, `{"model_name":"sample","status":1,"sync_official":1,"api_key":"extra"}`, false},
		{"read only group id", "prefill_group_create", nil, `{"id":7,"name":"fast","type":"model","items":[]}`, false},
		{"builtin endpoint group", "prefill_group_create", nil, `{"name":"open","type":"endpoint","items":["openai-response"]}`, true},
		{"arbitrary endpoint configuration", "prefill_group_create", nil, `{"name":"remote","type":"endpoint","items":[{"name":"openai","url":"https://example.invalid"}]}`, false},
		{"numeric string", "vendor_replace", nil, `{"id":"42","name":"test","status":1,"icon":"","description":""}`, false},
		{"explicit zero", "vendor_replace", nil, `{"id":42,"name":"test","status":0,"icon":"","description":""}`, true},
		{"unexpected query", "tenant_site_search", url.Values{"include_payment_config": {"true"}}, "", false},
		{"repeated page size", "tenant_site_search", url.Values{"page_size": {"10", "20"}}, "", false},
		{"oversized page", "tenant_site_search", url.Values{"page_size": {"101"}}, "", false},
		{"unregistered task kind", "system_task_current", url.Values{"type": {"unregistered"}}, "", false},
		{"incorrect case", "vendor_create", nil, `{"Name":"sample"}`, false},
		{"missing status", "model_catalog_create", nil, `{"model_name":"sample","status":null,"sync_official":1}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op, ok := registered[tc.op]
			require.True(t, ok)
			require.NotNil(t, op.Validate)
			err := op.Validate(tc.q, []byte(tc.body))
			if tc.valid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestMCPAdminCatalogProjectsStoredAndFuturePrivateFields(t *testing.T) {
	registered := map[string]mcpAdminRoute{}
	for _, op := range mcpAdminCatalog {
		registered[op.Name] = op
	}
	for _, tc := range []struct{ name, input, want string }{
		{"tenant_site_get", `{"id":1,"name":"example","pay_config":"private","future":{"private":"value"},"wallet_balance":4294967299}`, `{"id":1,"name":"example","wallet_balance":4294967299}`},
		{"model_catalog_get", `{"id":2,"model_name":"example","endpoints":"[\"openai\"]","bound_channels":[{"secret":"private"}]}`, `{"id":2,"model_name":"example","endpoints":"[\"openai\"]"}`},
		{"model_catalog_get", `{"id":2,"endpoints":"{\"headers\":{\"authorization\":\"private\"}}"}`, `{"id":2,"custom_endpoints":true}`},
		{"prefill_group_list", `[{"type":"model","items":["example"]},{"type":"endpoint","items":{"secret":"private"}},{"type":"endpoint","items":["anthropic"]}]`, `[{"type":"model","items":["example"]},{"type":"endpoint"},{"type":"endpoint","items":["anthropic"]}]`},
		{"system_task_list", `[{"id":7,"status":"failed","payload":{"internal":42},"error":"private","result":"private","locked_by":"private"}]`, `[{"id":7,"status":"failed"}]`},
		{"vendor_list", `{"page":1,"page_size":5,"total":1,"items":[{"id":8,"name":"example","token":"private"}],"extra":"private"}`, `{"page":1,"page_size":5,"total":1,"items":[{"id":8,"name":"example"}]}`},
		{"system_task_current", "null", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op, ok := registered[tc.name]
			require.True(t, ok)
			require.NotNil(t, op.Project)
			out, err := op.Project(json.RawMessage(tc.input))
			require.NoError(t, err)
			// Only a fully visible model or prefill group may issue a write
			// revision; opaque legacy configurations must remain read-only.
			switch tc.name {
			case "model_catalog_get":
				row := out.(map[string]json.RawMessage)
				if row["custom_endpoints"] != nil {
					assert.NotContains(t, row, "revision")
				} else {
					var revision string
					require.NoError(t, common.Unmarshal(row["revision"], &revision))
					assert.Regexp(t, adminRevision, revision)
					delete(row, "revision")
				}
			case "prefill_group_list":
				for _, item := range out.([]any) {
					row := item.(map[string]json.RawMessage)
					if row["items"] == nil {
						assert.NotContains(t, row, "revision")
						continue
					}
					var revision string
					require.NoError(t, common.Unmarshal(row["revision"], &revision))
					assert.Regexp(t, adminRevision, revision)
					delete(row, "revision")
				}
			}
			encoded, err := common.Marshal(out)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(encoded))
		})
	}
	_, err := registered["vendor_get"].Project(json.RawMessage(`{"name":{"future_secret":"private"}}`))
	assert.Error(t, err)
}
