package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func riskSettingsDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	original, originalLog := model.DB, model.LOG_DB
	redis, memory := common.RedisEnabled, common.MemoryCacheEnabled
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = original, originalLog
		common.RedisEnabled, common.MemoryCacheEnabled = redis, memory
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.User{}, &model.Log{}))
	require.NoError(t, db.AutoMigrate(model.RiskConfigTables()...))
	return db
}

func TestRiskWhitelistAPIAuthAndSiteBoundary(t *testing.T) {
	db := riskSettingsDB(t)
	user := model.User{Username: "target", SiteId: 9}
	require.NoError(t, db.Create(&user).Error)
	grant, err := common.Marshal(model.RiskWhitelistChange{UserID: user.Id, Reason: "synthetic grant", Permanent: true})
	require.NoError(t, err)
	cases := []struct {
		name         string
		role, site   int
		method, path string
		allowed      bool
	}{
		{"user cannot grant", common.RoleCommonUser, 9, http.MethodPost, "/whitelist?site_id=9", false},
		{"subsite admin cannot write", common.RoleSubSiteAdmin, 9, http.MethodPost, "/whitelist?site_id=9", false},
		{"target belongs to another site", common.RoleRootUser, 0, http.MethodPost, "/whitelist?site_id=0", false},
		{"authorized grant", common.RoleRootUser, 0, http.MethodPost, "/whitelist?site_id=9", true},
		{"replayed grant", common.RoleRootUser, 0, http.MethodPost, "/whitelist?site_id=9", false},
		{"ordinary user cannot list", common.RoleCommonUser, 9, http.MethodGet, "/whitelist?site_id=9", false},
		{"query cannot override site", common.RoleSubSiteAdmin, 7, http.MethodGet, "/whitelist?site_id=9", false},
		{"subsite cannot inherit all-sites sentinel", common.RoleSubSiteAdmin, model.SiteScopeAll, http.MethodGet, "/whitelist?site_id=9", false},
		{"duplicate sites are ambiguous", common.RoleSubSiteAdmin, 9, http.MethodGet, "/whitelist?site_id=9&site_id=8", false},
		{"empty site must not widen scope", common.RoleSubSiteAdmin, 9, http.MethodGet, "/whitelist?site_id=", false},
		{"invalid user must not list everyone", common.RoleSubSiteAdmin, 9, http.MethodGet, "/whitelist?user_id=invalid", false},
		{"same site administrator may list", common.RoleSubSiteAdmin, 9, http.MethodGet, "/whitelist", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(tc.method, tc.path, bytes.NewReader(grant))
			c.Set("id", 101)
			c.Set("role", tc.role)
			c.Set("operator_site_id", tc.site)
			if tc.method == http.MethodPost {
				SaveRiskWhitelist(c)
			} else {
				ListRiskWhitelist(c)
			}
			var response struct {
				Success bool `json:"success"`
				Data    struct {
					Items []model.RiskWhitelist `json:"items"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			require.Equal(t, tc.allowed, response.Success, w.Body.String())
			if tc.allowed && tc.method == http.MethodGet {
				require.Len(t, response.Data.Items, 1)
				assert.Equal(t, user.Id, response.Data.Items[0].UserID)
				assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			}
			if !tc.allowed {
				assert.NotContains(t, w.Body.String(), "synthetic grant")
			}
		})
	}
	var count int64
	require.NoError(t, db.Model(&model.RiskConfigAudit{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestRiskConfigCommittedOverrides(t *testing.T) {
	db := riskSettingsDB(t)
	require.NoError(t, db.AutoMigrate(&model.CasbinRule{}))
	rule := model.CasbinRule{Ptype: "p", V0: authz.UserSubject(101), V1: authz.ResourceContentRisk, V2: "edit_whitelist", V3: authz.EffectAllow}
	require.NoError(t, db.Create(&rule).Error)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", 101)
	c.Set("role", common.RoleAdminUser)
	c.Request = httptest.NewRequest(http.MethodPost, "/whitelist", nil)
	require.True(t, riskAllowed(c, "edit_whitelist"))
	assert.False(t, riskAllowed(c, "policy"))
	require.NoError(t, db.Model(&rule).Update("v3", authz.EffectDeny).Error)
	assert.False(t, riskAllowed(c, "edit_whitelist"))

	// An override on sensitive fields alone does not authorize a batch edit.
	require.NoError(t, db.Create(&model.CasbinRule{Ptype: "p", V0: rule.V0, V1: authz.ResourceChannel, V2: authz.ActionSensitiveWrite, V3: authz.EffectAllow}).Error)
	require.True(t, riskAdminAllowed(c, authz.ChannelSensitiveWrite))
	channel := model.Channel{Name: "protected", Key: "synthetic-key"}
	require.NoError(t, db.Create(&channel).Error)
	c.Request = httptest.NewRequest(http.MethodPost, "/channels", bytes.NewBufferString(`{"ids":[`+strconv.Itoa(channel.Id)+`],"content_risk_enabled":false}`))
	SetRiskChannels(c)
	var response struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	assert.False(t, response.Success)
	enabled, _, err := model.RiskChannel(c.Request.Context(), 0, channel.Id)
	require.NoError(t, err)
	assert.True(t, enabled)
}

func TestRiskChannelAPIImportAndCopy(t *testing.T) {
	db := riskSettingsDB(t)
	cases := []struct {
		name, path, body string
		enabled, multi   bool
		count            int
	}{
		{"batch omitted defaults on", "/channel/", `{"mode":"batch","channel":{"name":"import","type":1,"key":"first\nsecond","models":"test-model"}}`, true, false, 2},
		{"merged keys honor false", "/channel/", `{"mode":"multi_to_single","channel":{"name":"merged","type":1,"key":"first\nsecond","models":"test-model","content_risk_enabled":false}}`, false, true, 3},
		{"copy defaults on", "/channel/copy/3", "", true, true, 4},
		{"copy inherits false", "/channel/copy/3?inherit_content_risk=true", "", false, true, 5},
		{"copy explicit off", "/channel/copy/1?content_risk_enabled=false", "", false, false, 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("id", 123)
			c.Set("role", common.RoleRootUser)
			if tc.body != "" {
				AddChannel(c)
			} else {
				c.Params = gin.Params{{Key: "id", Value: c.Request.URL.Path[len("/channel/copy/"):]}}
				CopyChannel(c)
			}
			var result struct {
				Success bool `json:"success"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
			require.True(t, result.Success, w.Body.String())
			var channel model.Channel
			require.NoError(t, db.Last(&channel).Error)
			assert.Equal(t, tc.count, channel.Id)
			require.NotNil(t, channel.ContentRiskEnabled)
			assert.Equal(t, tc.enabled, *channel.ContentRiskEnabled)
			assert.Equal(t, tc.multi, channel.ChannelInfo.IsMultiKey)
		})
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("role", common.RoleCommonUser)
	c.Request = httptest.NewRequest(http.MethodPut, "/channel/", bytes.NewBufferString(`{"id":`+strconv.Itoa(cases[0].count)+`,"content_risk_enabled":false}`))
	UpdateChannel(c)
	var result struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	assert.False(t, result.Success)
	enabled, _, err := model.RiskChannel(c.Request.Context(), 0, 2)
	require.NoError(t, err)
	assert.True(t, enabled)
}

func TestRiskChannelWritesObserveCommittedPermissionChanges(t *testing.T) {
	db := riskSettingsDB(t)
	require.NoError(t, db.AutoMigrate(&model.CasbinRule{}))
	route := model.CasbinRule{Ptype: "p", V0: authz.UserSubject(101), V1: authz.ResourceChannel, V2: authz.ActionWrite, V3: authz.EffectAllow}
	secret := model.CasbinRule{Ptype: "p", V0: route.V0, V1: authz.ResourceChannel, V2: authz.ActionSensitiveWrite, V3: authz.EffectAllow}
	require.NoError(t, db.Create(&route).Error)
	channel := model.Channel{Name: "protected", Type: 1, Key: "never-in-response", Models: "test"}
	require.NoError(t, db.Create(&channel).Error)
	id := strconv.Itoa(channel.Id)
	write := func(handler gin.HandlerFunc, query, body string, want bool) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/channel/"+query, bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: id}}
		c.Set("id", 101)
		c.Set("role", common.RoleAdminUser)
		handler(c)
		var response struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.Equal(t, want, response.Success, w.Body.String())
		assert.NotContains(t, w.Body.String(), channel.Key)
	}
	patch := `{"id":` + id + `,"content_risk_enabled":false,"content_risk_policy":"default"}`
	batch := `{"ids":[` + id + `],"content_risk_enabled":true}`
	add := `{"mode":"single","channel":{"name":"new","key":"synthetic","type":1,"models":"test","content_risk_enabled":false}}`
	write(UpdateChannel, "", `{"id":`+id+`,"name":"renamed","content_risk_enabled":true}`, true)
	write(UpdateChannel, "", patch, false)
	write(SetRiskChannels, "", batch, false)
	write(AddChannel, "", add, false)
	write(CopyChannel, "?content_risk_enabled=false", "", false)

	require.NoError(t, db.Create(&secret).Error)
	write(UpdateChannel, "", patch, true)
	write(CopyChannel, "?inherit_content_risk=true&inherit_content_risk=false", "", false)
	write(CopyChannel, "?inherit_content_risk=true", "", true)
	var clone model.Channel
	require.NoError(t, db.Last(&clone).Error)
	require.NotEqual(t, channel.Id, clone.Id)
	require.NotNil(t, clone.ContentRiskEnabled)
	require.NotNil(t, clone.ContentRiskPolicy)
	assert.False(t, *clone.ContentRiskEnabled)
	assert.Equal(t, "default", *clone.ContentRiskPolicy)
	write(SetRiskChannels, "", batch, true)
	write(UpdateChannel, "", patch, true)

	require.NoError(t, db.Model(&secret).Update("v3", authz.EffectDeny).Error)
	write(CopyChannel, "", "", false)
	write(AddChannel, "", add, false)
	write(UpdateChannel, "", `{"id":`+id+`,"content_risk_policy":""}`, false)
	write(UpdateChannel, "", `{"id":`+id+`,"CONTENT_RISK_ENABLED":true}`, false)
	write(SetRiskChannels, "", batch, false)
	write(UpdateChannel, "", `{"id":`+id+`,"name":"renamed twice"}`, true)
	var count int64
	require.NoError(t, db.Model(&model.Channel{}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	enabled, policy, err := model.RiskChannel(t.Context(), 0, channel.Id)
	require.NoError(t, err)
	assert.False(t, enabled)
	assert.Equal(t, "default", policy)
}
