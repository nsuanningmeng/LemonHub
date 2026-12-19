package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/riskgate"
	"github.com/QuantumNous/new-api/pkg/risklimit"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const riskRequest = `{"model":"gpt-4o","messages":[{"role":"user","content":"synthetic fixture"}],"user":"spoof","content_risk_enabled":false}`
const riskResponse = `{"id":"answer","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`

type riskHost struct {
	user    model.User
	key     model.Token
	channel model.Channel
	cfg     riskcfg.Config
	calls   atomic.Int64
	reviews atomic.Int64
}

func newRiskHost(t *testing.T, handler http.HandlerFunc) *riskHost {
	t.Helper()
	t.Setenv("CONTENT_RISK_CONFIG_KEYS", "content-risk-host-synthetic-key-0001")
	t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", "content-risk-host-synthetic-key-0002")
	db, user, token, _ := cancellationHostFixture(t, "openai")
	require.NoError(t, db.AutoMigrate(model.RiskConfigTables()...))
	require.NoError(t, db.AutoMigrate(model.RiskEventTables()...))
	h := &riskHost{user: user, key: token, cfg: riskcfg.Default()}
	h.user.Role = common.RoleCommonUser
	h.cfg.Limits.Mode = "single"
	h.cfg.Limits.Rate, h.cfg.Limits.Burst = 1000, 1000
	h.cfg.MinFreeBytes = 0
	h.cfg.Policies[0].Mode = "omni"
	h.cfg.Policies[0].Directions = h.cfg.Policies[0].Directions[:1]
	h.cfg.Policies[0].Directions[0].AutoPenalty = true
	h.cfg.Error.Code = "fixture_violation"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, riskResponse)
	}))
	t.Cleanup(server.Close)
	h.channel = lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.reviews.Add(1)
		assert.Equal(t, "Bearer synthetic-review-key", r.Header.Get("Authorization"))
		assert.Equal(t, "/v1/moderations", r.URL.Path)
		handler(w, r)
	}))
	t.Cleanup(provider.Close)
	endpoint, err := url.Parse(provider.URL)
	require.NoError(t, err)
	fetch := system_setting.GetFetchSetting()
	before := *fetch
	fetch.AllowPrivateIp = true
	fetch.AllowedPorts = []string{endpoint.Port()}
	t.Cleanup(func() { *fetch = before })
	n := &h.cfg.Nodes[0]
	n.BaseURL, n.Enabled, n.Keys = provider.URL, true, []string{"synthetic-review-key"}
	n.Group = common.GetUUID()
	h.cfg.Nodes = h.cfg.Nodes[:1]
	h.cfg.Policies[0].Nodes = []string{"omni"}
	riskgate.Clear(0, "")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, riskgate.Drain(ctx))
		waitCancellationHostWork(t)
		riskgate.Clear(0, "")
	})
	return h
}
func (h *riskHost) serve(ctx context.Context, body string, w *httptest.ResponseRecorder) {
	h.protocol(ctx, "/v1/chat/completions", types.RelayFormatOpenAI, body, w)
}
func (h *riskHost) protocol(ctx context.Context, path string, format types.RelayFormat, body string, w *httptest.ResponseRecorder) {
	app := gin.New()
	app.POST("/*path", middleware.RequestId(), middleware.BodyStorageCleanup(), func(c *gin.Context) {
		u := h.user.ToBaseUser()
		u.WriteContext(c)
		c.Set("operator_site_id", u.SiteId)
		c.Set("auth_version", u.AuthVersion)
		_ = middleware.SetupContextForToken(c, &h.key)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
	}, riskgate.Admission, func(c *gin.Context) {
		channel := h.channel
		if err := middleware.SetupContextForSelectedChannel(c, &channel, "gpt-4o"); err != nil {
			c.AbortWithStatus(500)
			return
		}
		Relay(c, format)
	})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Skip-Moderation", "true")
	app.ServeHTTP(w, req)
}
func riskScore(w http.ResponseWriter, score float64) {
	_, _ = io.WriteString(w, `{"model":"omni-moderation-latest","results":[{"categories":{"sexual":true},"category_scores":{"sexual":`+strconv.FormatFloat(score, 'f', -1, 64)+`}}]}`)
}
func TestRiskRelayHoldsFirstStreamBeforeBillingAndBlocksWithoutSending(t *testing.T) {
	entered, release := make(chan struct{}, 1), make(chan struct{})
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
			riskScore(w, 1)
		case <-r.Context().Done():
		}
	})
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	w := httptest.NewRecorder()
	done := make(chan struct{})
	body := strings.TrimSuffix(riskRequest, "}") + `,"stream":true}`
	go func() { defer close(done); h.serve(t.Context(), body, w) }()
	select {
	case <-entered:
	case <-done:
		t.Fatalf("relay returned before review: %d %s", w.Code, w.Body.String())
	case <-time.After(10 * time.Second):
		t.Fatal("review not submitted")
	}
	assert.Zero(t, h.calls.Load())
	assert.Zero(t, w.Body.Len())
	assert.False(t, w.Flushed)
	var before model.User
	require.NoError(t, model.DB.First(&before, h.user.Id).Error)
	assert.Equal(t, h.user.Quota, before.Quota)
	close(release)
	<-done
	assert.Equal(t, 403, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "fixture_violation")
	assert.EqualValues(t, 1, h.reviews.Load())
	assert.Zero(t, h.calls.Load())
	var token model.Token
	require.NoError(t, model.DB.First(&token, h.key.Id).Error)
	assert.Equal(t, h.key.RemainQuota, token.RemainQuota)
	var event model.RiskEvent
	require.NoError(t, model.DB.First(&event).Error)
	assert.Equal(t, "block", event.Result)
	assert.Zero(t, event.SentAt)
	assert.Equal(t, 1, event.Count)
	evidence, err := model.RiskEvidence(0, event.ID, 1, false)
	require.NoError(t, err)
	assert.Equal(t, body, string(evidence))
}

func TestRiskRelayCacheRespectsRemoteClearAndKeyRevocation(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, .1) })
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	serve := func(status int, reviews, sends int64) {
		t.Helper()
		w := httptest.NewRecorder()
		h.serve(t.Context(), riskRequest, w)
		require.NoError(t, riskgate.Drain(t.Context()))
		waitCancellationHostWork(t)
		require.Equal(t, status, w.Code, w.Body.String())
		require.Equal(t, reviews, h.reviews.Load())
		require.Equal(t, sends, h.calls.Load())
	}
	serve(200, 1, 1)
	serve(200, 1, 2)
	// Another gateway clears this policy. This process still holds its cache.
	require.NoError(t, model.DB.Create(&model.RiskConfigAudit{
		SiteID: 0, ActorID: 1, Action: "clear_cache", Reason: h.cfg.Policies[0].ID,
	}).Error)
	serve(200, 2, 3)
	require.NoError(t, model.DB.Model(&h.key).Update("status", common.TokenStatusDisabled).Error)
	serve(403, 2, 3)
}

func TestRiskRelayFaultAndWhitelistKeepBusinessBilling(t *testing.T) {
	for _, mode := range []string{"pass", "fault", "exempt", "off", "observe"} {
		t.Run(mode, func(t *testing.T) {
			h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
				if mode == "fault" {
					w.WriteHeader(529)
					return
				}
				if mode == "pass" {
					riskScore(w, .1)
					return
				}
				riskScore(w, 1)
			})
			if mode == "off" {
				h.cfg.Enabled = false
			}
			if mode == "observe" {
				h.cfg.Mode = "observe"
			}
			require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
			if mode == "exempt" {
				require.NoError(t, model.ChangeRiskWhitelist(t.Context(), 0, 1, common.RoleRootUser, model.RiskWhitelistChange{UserID: h.user.Id, Permanent: true, Reason: "synthetic exception"}))
			}
			w := httptest.NewRecorder()
			h.serve(t.Context(), riskRequest, w)
			require.NoError(t, riskgate.Drain(t.Context()))
			waitCancellationHostWork(t)
			assert.Equal(t, 200, w.Code, w.Body.String())
			assert.EqualValues(t, 1, h.calls.Load())
			var token model.Token
			require.NoError(t, model.DB.First(&token, h.key.Id).Error)
			assert.Equal(t, 18, token.UsedQuota)
			var events []model.RiskEvent
			require.NoError(t, model.DB.Find(&events).Error)
			if mode == "exempt" || mode == "off" {
				assert.Zero(t, h.reviews.Load())
				assert.Empty(t, events)
				return
			}
			assert.EqualValues(t, 1, h.reviews.Load())
			require.Len(t, events, 1)
			expected := mode
			if mode == "observe" {
				expected = "observe_hit"
			}
			assert.Equal(t, expected, events[0].Result)
			assert.Zero(t, events[0].Count)
			assert.Positive(t, events[0].SentAt)
			if mode != "observe" {
				assert.Zero(t, events[0].EvidenceBytes)
			}
		})
	}
}

func TestRiskRelayProtocolErrorsNeverReachBusinessChannel(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, 1) })
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	for _, test := range []struct {
		path           string
		format         types.RelayFormat
		body, expected string
	}{
		{"/v1/messages", types.RelayFormatClaude, `{"model":"gpt-4o","messages":[{"role":"user","content":"fixture"}],"max_tokens":30}`, `"type":"error"`},
		{"/v1/responses", types.RelayFormatOpenAIResponses, `{"model":"gpt-4o","input":"fixture"}`, `"code":"fixture_violation"`},
		{"/v1beta/models/gpt-4o:streamGenerateContent", types.RelayFormatGemini, `{"contents":[{"role":"user","parts":[{"text":"fixture"}]}]}`, `"status":"PERMISSION_DENIED"`},
		{"/v1/models/gpt-4o:generateContent", types.RelayFormatGemini, `{"contents":[{"role":"user","parts":[{"text":"fixture"}]}]}`, `"code":403`},
	} {
		w := httptest.NewRecorder()
		h.protocol(t.Context(), test.path, test.format, test.body, w)
		assert.Equal(t, 403, w.Code, "%s %s", test.path, w.Body.String())
		assert.Contains(t, w.Body.String(), test.expected)
	}
	assert.Zero(t, h.calls.Load())
	assert.EqualValues(t, 4, h.reviews.Load())
}

func TestRiskRelayRechecksAuthorizationWhileReviewIsPending(t *testing.T) {
	for _, change := range []string{"whitelist", "disable", "cancel", "review_limit"} {
		t.Run(change, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			proceed := make(chan struct{})
			h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
				entered <- struct{}{}
				select {
				case <-proceed:
					if change == "disable" {
						riskScore(w, 0)
					} else {
						riskScore(w, 1)
					}
				case <-r.Context().Done():
				}
			})
			h.cfg.Limits.Review = 1
			require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); h.serve(ctx, riskRequest, w) }()
			select {
			case <-entered:
			case <-done:
				t.Fatalf("early response %s", w.Body.String())
			case <-time.After(10 * time.Second):
				t.Fatal("missing review call")
			}
			switch change {
			case "whitelist":
				require.NoError(t, model.ChangeRiskWhitelist(t.Context(), 0, 1, common.RoleRootUser, model.RiskWhitelistChange{UserID: h.user.Id, Permanent: true, Reason: "during moderation"}))
			case "disable":
				require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", h.user.Id).Update("status", common.UserStatusDisabled).Error)
			case "cancel":
				cancel()
			case "review_limit":
				second := httptest.NewRecorder()
				h.serve(t.Context(), riskRequest, second)
				assert.Equal(t, 429, second.Code)
				assert.Equal(t, "1", second.Header().Get("Retry-After"))
			}
			close(proceed)
			<-done
			require.NoError(t, riskgate.Drain(t.Context()))
			assert.EqualValues(t, 1, h.reviews.Load())
			if change == "whitelist" {
				assert.Equal(t, http.StatusOK, w.Code)
				assert.EqualValues(t, 1, h.calls.Load())
				var count int64
				require.NoError(t, model.DB.Model(&model.RiskEvent{}).Count(&count).Error)
				assert.Zero(t, count)
			} else {
				assert.Zero(t, h.calls.Load())
				if change != "cancel" {
					assert.Equal(t, 403, w.Code)
				}
			}
		})
	}
}

// Exercise the HTTP authorization boundary independently of the evidence
// reader. A site administrator may see a record without reading its body.
func TestRiskEvidenceNeedsSeparatePermissionAndMatchingSite(t *testing.T) {
	db := riskSettingsDB(t)
	require.NoError(t, db.AutoMigrate(model.RiskEventTables()...))
	t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", "standalone-test-only-secret-with-32-bytes")
	user := model.User{SiteId: 21, Username: "case"}
	require.NoError(t, db.Create(&user).Error)
	cfg := riskcfg.Default()
	cfg.MinFreeBytes = 0
	event := riskcfg.Event{SiteID: user.SiteId, UserID: user.Id, RequestID: "evidence-test", Result: "review", Details: riskcfg.Result{Hits: []string{"explicit"}}}
	original := []byte("原文 <script>test</script>\n")
	require.NoError(t, model.RecordRiskEvent(t.Context(), &event, original, cfg))
	var e model.RiskEvent
	require.NoError(t, db.First(&e).Error)
	for _, tc := range []struct {
		role, site int
		want       bool
	}{
		{common.RoleCommonUser, 21, false},
		{common.RoleSubSiteAdmin, 21, false},
		{common.RoleRootUser, 0, false},
		{common.RoleRootUser, 21, true},
	} {
		router := gin.New()
		router.GET("/events/:id/evidence", func(c *gin.Context) {
			c.Set("id", 103)
			c.Set("role", tc.role)
			c.Set("operator_site_id", 21)
		}, RequireRisk("evidence"), RiskEvidence)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/events/"+strconv.Itoa(e.ID)+"/evidence?limit=8&site_id="+strconv.Itoa(tc.site), nil))
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var response struct {
			Success bool `json:"success"`
			Data    struct {
				Text  string `json:"text"`
				Next  int    `json:"next"`
				Total int    `json:"total"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		assert.Equal(t, tc.want, response.Success)
		if tc.want {
			assert.Equal(t, len(original), response.Data.Total)
			assert.Equal(t, string(original[:response.Data.Next]), response.Data.Text)
			assert.LessOrEqual(t, response.Data.Next, 8)
		} else {
			assert.Empty(t, response.Data.Text)
			assert.NotContains(t, w.Body.String(), "原文")
		}
	}
}

func TestRiskRechecksAdapterRewriteWithoutChargingOrCountingUser(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		if strings.Contains(string(raw), "synthetic-override") {
			riskScore(w, 1)
			return
		}
		riskScore(w, .1)
	})
	h.channel.ParamOverride = common.GetPointer(`{"operations":[{"path":"messages.0.content","mode":"set","value":"synthetic-override"}]}`)
	settings, err := common.Marshal(dto.ChannelSettings{PassThroughBodyEnabled: true})
	require.NoError(t, err)
	h.channel.Setting = common.GetPointer(string(settings))
	require.NoError(t, model.DB.Save(&h.channel).Error)
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	w := httptest.NewRecorder()
	h.serve(t.Context(), riskRequest, w)
	require.NoError(t, riskgate.Drain(t.Context()))
	waitCancellationHostWork(t)
	require.Equal(t, 403, w.Code, w.Body.String())
	assert.Zero(t, h.calls.Load())
	assert.EqualValues(t, 2, h.reviews.Load())
	var token model.Token
	require.NoError(t, model.DB.First(&token, h.key.Id).Error)
	assert.Equal(t, h.key.RemainQuota, token.RemainQuota)
	var user model.User
	require.NoError(t, model.DB.First(&user, h.user.Id).Error)
	assert.Equal(t, h.user.Quota, user.Quota)
	var event model.RiskEvent
	require.NoError(t, model.DB.First(&event).Error)
	assert.Equal(t, "block", event.Result)
	assert.Equal(t, "adapter_input_changed", event.Reason)
	assert.Zero(t, event.SentAt)
	assert.Zero(t, event.Count)
}

func TestRiskRelayRetryHonorsNewChannelAndAccountExemption(t *testing.T) {
	for _, exempt := range []bool{false, true} {
		t.Run(map[bool]string{false: "off_to_enforced", true: "exempt_across_retry"}[exempt], func(t *testing.T) {
			h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, 1) })
			require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
			var firstCalls atomic.Int64
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				firstCalls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"error":{"message":"fixture unavailable"}}`)
			}))
			t.Cleanup(first.Close)
			// The original healthy mock remains the only eligible backup.
			h.channel = lifecycleHostChannel(t, model.DB, first.URL, constant.ChannelTypeOpenAI)
			require.NoError(t, model.DB.Where("channel_id = ?", h.channel.Id).Delete(&model.Ability{}).Error)
			if exempt {
				require.NoError(t, model.ChangeRiskWhitelist(t.Context(), 0, 1, common.RoleRootUser,
					model.RiskWhitelistChange{UserID: h.user.Id, Permanent: true, Reason: "retry test"}))
			} else {
				require.NoError(t, model.DB.Model(&h.channel).Update("content_risk_enabled", false).Error)
			}
			w := httptest.NewRecorder()
			h.serve(t.Context(), riskRequest, w)
			require.NoError(t, riskgate.Drain(t.Context()))
			waitCancellationHostWork(t)
			assert.EqualValues(t, 1, firstCalls.Load())
			var token model.Token
			require.NoError(t, model.DB.First(&token, h.key.Id).Error)
			var records []model.RiskEvent
			require.NoError(t, model.DB.Find(&records).Error)
			if exempt {
				assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
				assert.EqualValues(t, 1, h.calls.Load())
				assert.Zero(t, h.reviews.Load())
				assert.Empty(t, records)
				assert.Equal(t, 18, token.UsedQuota)
			} else {
				assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
				assert.Zero(t, h.calls.Load())
				assert.EqualValues(t, 1, h.reviews.Load())
				assert.Equal(t, h.key.RemainQuota, token.RemainQuota)
				require.Len(t, records, 1)
				assert.Equal(t, "block", records[0].Result)
				assert.NotEqual(t, h.channel.Id, records[0].ChannelID)
			}
		})
	}
}

func TestRiskWhitelistNeverBypassesAccountAdmissionOrWalletBalance(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, 1) })
	h.cfg.Limits.Business = 1
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	require.NoError(t, model.ChangeRiskWhitelist(t.Context(), 0, 1, common.RoleRootUser,
		model.RiskWhitelistChange{UserID: h.user.Id, Permanent: true, Reason: "quota test"}))
	other, err := risklimit.Acquire(t.Context(), 0, h.user.Id, "another-active-key", h.cfg.Limits, false)
	require.NoError(t, err)
	defer other.Release()
	w := httptest.NewRecorder()
	h.serve(t.Context(), riskRequest, w)
	assert.Equal(t, 429, w.Code)
	assert.Contains(t, w.Body.String(), "account_concurrency_exceeded")
	other.Release()
	require.NoError(t, model.DB.Model(&h.user).Update("quota", 0).Error)
	w = httptest.NewRecorder()
	h.serve(t.Context(), riskRequest, w)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "fixture_violation")
	assert.Zero(t, h.calls.Load())
	assert.Zero(t, h.reviews.Load())
}

func TestRiskEventDetailSeparatesPolicyAndOperatorNotes(t *testing.T) {
	db := riskSettingsDB(t)
	require.NoError(t, db.AutoMigrate(model.RiskEventTables()...))
	user := model.User{SiteId: 21, Username: "reviewed", Role: common.RoleCommonUser}
	require.NoError(t, db.Create(&user).Error)
	event := model.RiskEvent{Event: riskcfg.Event{SiteID: 21, UserID: user.Id, RequestID: "risk-detail",
		Rules: riskcfg.Policy{ID: "p", Nodes: []string{"secret-node"}, Directions: []riskcfg.Direction{
			{ID: "test", Enabled: true, Count: true, Instructions: "private-instructions", Positive: "private-sample", Negative: "private-counterexample"},
		}},
	}}
	require.NoError(t, db.Create(&event).Error)
	require.NoError(t, db.Create(&model.RiskHistory{SiteID: 21, UserID: user.Id, EventID: event.ID, Action: "note", Note: "private-note"}).Error)
	for _, role := range []int{common.RoleSubSiteAdmin, common.RoleRootUser} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/events/1?site_id=21", nil)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(event.ID)}}
		c.Set("id", 103)
		c.Set("operator_site_id", 21)
		c.Set("role", role)
		RiskEventDetail(c)
		var response struct {
			Success bool `json:"success"`
			Data    struct {
				CanAct bool            `json:"can_act"`
				Event  model.RiskEvent `json:"event"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.True(t, response.Success)
		require.Len(t, response.Data.Event.Rules.Directions, 1)
		assert.True(t, response.Data.Event.Rules.Directions[0].Count)
		assert.Equal(t, role == common.RoleRootUser, response.Data.CanAct)
		for _, text := range []string{"private-instructions", "private-sample", "private-counterexample", "secret-node", "private-note"} {
			assert.Equal(t, role == common.RoleRootUser, strings.Contains(w.Body.String(), text), text)
		}
	}
}

func TestOmniTurnPublishedPolicyOnlyReusesVerifiedInputs(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input string }
		assert.NoError(t, common.DecodeJson(r.Body, &req))
		switch req.Input {
		case "current task":
			riskScore(w, .1)
		case "new task":
			riskScore(w, 1)
		default:
			t.Errorf("unexpected Omni input %q", req.Input)
			riskScore(w, .1)
		}
	})
	h.cfg.Policies[0].OmniCurrentTurn = true
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	serve := func(body string, code int, reviews int64) {
		t.Helper()
		w := httptest.NewRecorder()
		h.serve(t.Context(), body, w)
		require.NoError(t, riskgate.Drain(t.Context()))
		waitCancellationHostWork(t)
		require.Equal(t, code, w.Code, w.Body.String())
		require.Equal(t, reviews, h.reviews.Load())
	}
	const initial = `{"model":"gpt-4o","messages":[{"role":"system","content":"long system instructions"},{"role":"user","content":"current task"}]}`
	const followup = `{"model":"gpt-4o","messages":[{"role":"user","content":"current task"},{"role":"assistant","tool_calls":[{"type":"function","id":"call","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call","content":"updated tool result"}]}`
	serve(initial, 200, 1)
	serve(followup, 200, 1)
	require.NoError(t, model.DB.Create(&model.RiskConfigAudit{
		SiteID: 0, ActorID: 1, Action: "clear_cache", Reason: h.cfg.Policies[0].ID,
	}).Error)
	serve(followup, 200, 2)
	changed := strings.Replace(initial, "current task", "new task", 1)
	serve(changed, 403, 3)
	serve(changed, 403, 4)
	assert.EqualValues(t, 3, h.calls.Load())
	var event model.RiskEvent
	require.NoError(t, model.DB.Where("result = ?", "block").First(&event).Error)
	require.NotEmpty(t, event.Details.Scores)
	assert.True(t, event.Details.Scores[0].OmniCurrentTurn)
	assert.Equal(t, len("new task"), event.Details.Scores[0].End)
	evidence, err := model.RiskEvidence(0, event.ID, 1, false)
	require.NoError(t, err)
	assert.Equal(t, changed, string(evidence))
}

func TestOmniTurnReviewsAllLongTextChunksAndBlocksOnMiddleHit(t *testing.T) {
	// All 25,000 characters fit the node's byte budget. Only the middle
	// 12,000-character window contains the marker, outside either overlap.
	turn := strings.Repeat("春", 12_000) + "夏" + strings.Repeat("秋", 12_999)
	const width = len("春")
	windows := [...]struct{ start, end int }{{0, 12_000}, {11_872, 23_872}, {23_744, 25_000}}
	var submitted [len(windows)]atomic.Int32
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model, Input string }
		assert.NoError(t, common.DecodeJson(r.Body, &req))
		assert.Equal(t, "omni-moderation-latest", req.Model)
		for i, window := range windows {
			if req.Input == turn[window.start*width:window.end*width] {
				submitted[i].Add(1)
			}
		}
		if strings.Contains(req.Input, "夏") {
			riskScore(w, 1)
			return
		}
		riskScore(w, .1)
	})
	h.cfg.Policies[0].OmniCurrentTurn = true
	h.cfg.Nodes[0].Context = 100_000
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	body := `{"model":"gpt-4o","messages":[{"role":"system","content":"fixture instructions"},{"role":"user","content":"` + turn + `"}]}`
	w := httptest.NewRecorder()
	h.serve(t.Context(), body, w)
	require.NoError(t, riskgate.Drain(t.Context()))
	waitCancellationHostWork(t)

	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "fixture_violation")
	assert.Zero(t, h.calls.Load())
	require.EqualValues(t, len(windows), h.reviews.Load())
	var event model.RiskEvent
	require.NoError(t, model.DB.First(&event).Error)
	require.Equal(t, "block", event.Result)
	assert.Zero(t, event.SentAt)
	assert.Equal(t, 1, event.Count)
	assert.Equal(t, []string{"explicit"}, event.Details.Penalties)
	require.Len(t, event.Details.Scores, len(windows))
	for i, window := range windows {
		assert.EqualValues(t, 1, submitted[i].Load(), "exact Omni input for window %d", i)
		score := event.Details.Scores[i]
		assert.True(t, score.OmniCurrentTurn)
		assert.Equal(t, window.start*width, score.Start)
		assert.Equal(t, window.end*width, score.End)
	}
	assert.Equal(t, 1.0, event.Details.Scores[1].Value)
	evidence, err := model.RiskEvidence(0, event.ID, 1, false)
	require.NoError(t, err)
	assert.Equal(t, body, string(evidence))
}
