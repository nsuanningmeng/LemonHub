package riskgate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/risklimit"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBeforeBillingSkipsReviewAfterCancellationOrRejection(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		if cancelled {
			cancel()
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
		r := &request{rejected: !cancelled}
		c.Set(requestKey, r)
		require.False(t, BeforeBilling(c, "test-model"))
		require.False(t, r.active)
		require.Nil(t, r.last)
		cancel()
	}
}

func TestAdmissionRefusesUnresolvedAccountBeforeLookingUpPolicy(t *testing.T) {
	for _, tc := range []struct {
		site any
		user int
	}{
		{nil, 42}, {"0", 42}, {-1, 42}, {0, 0},
	} {
		app := gin.New()
		app.POST("/v1/messages", func(c *gin.Context) {
			c.Set("id", tc.user)
			if tc.site != nil {
				c.Set("operator_site_id", tc.site)
			}
		}, Admission, func(*gin.Context) { t.Error("unresolved site reached relay") })
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/messages", nil))
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.Contains(t, w.Body.String(), "account_admission_unavailable")
	}
}

func sessionFixture(t *testing.T, site int) (*gorm.DB, model.UserSession) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	old := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = old
		_ = pool.Close()
		sites.Delete(site)
	})
	require.NoError(t, db.AutoMigrate(&model.RiskConfigState{}, &model.User{}, &model.UserSession{}))
	user := model.User{Username: "test-session", SiteId: site, Status: common.UserStatusEnabled, AuthVersion: 5}
	require.NoError(t, db.Create(&user).Error)
	s := model.UserSession{SID: "active-session", UserID: user.Id, UserAuthVersion: user.AuthVersion,
		Version: 7, Status: model.UserSessionStatusActive, ExpiresAt: time.Now().Add(time.Hour).Unix()}
	require.NoError(t, db.Create(&s).Error)
	return db, s
}

func TestAdmissionSessionRechecksRevocationBeforeSend(t *testing.T) {
	for _, site := range []int{0, 843219} {
		t.Run(strconv.Itoa(site), func(t *testing.T) {
			db, s := sessionFixture(t, site)
			app := gin.New()
			app.POST("/v1/embeddings", func(c *gin.Context) {
				c.Set("id", s.UserID)
				c.Set("operator_site_id", site)
				c.Set("session_id", s.SID)
				c.Set("auth_version", s.UserAuthVersion)
				c.Set("session_version", s.Version)
			}, Admission, func(c *gin.Context) {
				c.Set("token_id", 0) // The playground uses a temporary token.
				require.Equal(t, site, current(c).site)
				require.True(t, BeforeBilling(c, "test-model"))
				require.True(t, BeforeSDKSend(c, nil))
				require.NoError(t, db.Model(&s).Update("revoked_at", time.Now().Unix()).Error)
				require.False(t, BeforeSDKSend(c, nil))
				require.True(t, Rejected(c))
			})
			w := httptest.NewRecorder()
			app.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil))
			require.Equal(t, http.StatusForbidden, w.Code)
			require.EqualValues(t, 1, Stats(site)["sent"])
		})
	}
	// An internal request not routed through Admission keeps its caller's
	// authorization contract.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.True(t, BeforeBilling(c, "test-model"))
	require.True(t, BeforeSDKSend(c, nil))
}

func TestAdmissionLeaseLossDuringAccountReadPreventsDispatch(t *testing.T) {
	const site = 843220
	db, s := sessionFixture(t, site)
	server := miniredis.RunT(t)
	parent := redis.NewClient(&redis.Options{Addr: server.Addr()})
	old, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = parent, true
	defer func() {
		risklimit.Close()
		common.RDB, common.RedisEnabled = old, enabled
		_ = parent.Close()
	}()
	lease, err := risklimit.Acquire(t.Context(), site, s.UserID, "active", riskcfg.Limits{
		Mode: "redis", Business: 1, Review: 1, Rate: 1, Burst: 1}, false)
	require.NoError(t, err)
	defer lease.Release()
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:clear_lease", func(*gorm.DB) {
		server.FlushAll()
		require.False(t, lease.Valid(t.Context()))
	}))
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
	c.Set(requestKey, &request{site: site, user: s.UserID, business: lease})
	c.Set("session_id", s.SID)
	c.Set("auth_version", s.UserAuthVersion)
	c.Set("session_version", s.Version)
	require.False(t, BeforeSDKSend(c, nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.EqualValues(t, 1, Stats(site)["business_error_send_lease"])
	require.Zero(t, Stats(site)["sent"])
}
