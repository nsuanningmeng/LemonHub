package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminCreateSubscriptionPlanPreservesEnabled(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}))
	confirmPaymentComplianceForTest(t)
	router := gin.New()
	router.POST("/api/subscription/admin/plans", AdminCreateSubscriptionPlan)
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"draft", `{"plan":{"title":"Draft","enabled":false}}`, false},
		{"published", `{"plan":{"title":"Published","enabled":true}}`, true},
		{"omitted", `{"plan":{"title":"Legacy client"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/subscription/admin/plans", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					ID      int   `json:"id"`
					Enabled *bool `json:"enabled"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success, response.Body.String())
			require.Positive(t, result.Data.ID)
			require.NotNil(t, result.Data.Enabled)
			assert.Equal(t, tc.want, *result.Data.Enabled)
			var plan model.SubscriptionPlan
			require.NoError(t, db.First(&plan, result.Data.ID).Error)
			assert.Equal(t, tc.want, plan.Enabled)
		})
	}
}

func TestAdminCreateSubscriptionPlanRejectedDraftDoesNotBecomePublished(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}))
	confirmPaymentComplianceForTest(t)
	// Reject storage of a draft regardless of whether its status is supplied
	// in INSERT or UPDATE. No published fallback row may survive the failure.
	const rejectDraft = `CREATE TRIGGER reject_draft_%[1]s BEFORE %[1]s ON subscription_plans
		WHEN NEW.enabled = 0 BEGIN SELECT RAISE(ABORT, 'draft storage unavailable'); END`
	for _, event := range []string{"INSERT", "UPDATE"} {
		require.NoError(t, db.Exec(fmt.Sprintf(rejectDraft, event)).Error)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/subscription/admin/plans", strings.NewReader(`{"plan":{"title":"Internal draft","enabled":false}}`))
	c.Request.Header.Set("Content-Type", "application/json")
	AdminCreateSubscriptionPlan(c)
	var result struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	require.False(t, result.Success)
	require.Contains(t, result.Message, "draft storage unavailable")
	var count int64
	require.NoError(t, db.Model(&model.SubscriptionPlan{}).Count(&count).Error)
	assert.Zero(t, count)
}
