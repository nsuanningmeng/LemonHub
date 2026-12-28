package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var modelRateLimitTestUserID atomic.Int64

func newModelRateLimitTestRouter(limiter gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	userID := 817100 + int(modelRateLimitTestUserID.Add(1))
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("id", userID) })
	router.Use(limiter)
	return router
}

func TestMemoryModelRateLimitFailedRequestReleasesSuccessQuota(t *testing.T) {
	router := newModelRateLimitTestRouter(memoryRateLimitHandler(strconv.FormatInt(modelRateLimitTestUserID.Add(1), 10), 60, 0, 1))
	router.GET("/fail", func(c *gin.Context) { c.Status(http.StatusBadGateway) })
	router.GET("/success", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	failed := httptest.NewRecorder()
	router.ServeHTTP(failed, httptest.NewRequest(http.MethodGet, "/fail", nil))
	require.Equal(t, http.StatusBadGateway, failed.Code)

	successful := httptest.NewRecorder()
	router.ServeHTTP(successful, httptest.NewRequest(http.MethodGet, "/success", nil))
	require.Equal(t, http.StatusNoContent, successful.Code, "failed requests must not consume success quota")

	limited := httptest.NewRecorder()
	router.ServeHTTP(limited, httptest.NewRequest(http.MethodGet, "/success", nil))
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
}

func TestMemoryModelRateLimitZeroSuccessLimitIsDisabled(t *testing.T) {
	router := newModelRateLimitTestRouter(memoryRateLimitHandler(strconv.FormatInt(modelRateLimitTestUserID.Add(1), 10), 60, 2, 0))
	router.GET("/", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	for _, expected := range []int{http.StatusNoContent, http.StatusNoContent, http.StatusTooManyRequests} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
		assert.Equal(t, expected, response.Code)
	}
}

func TestModelRateLimitHTTP200ProtocolFailureReleasesSuccessQuota(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			limiter := memoryRateLimitHandler(strconv.FormatInt(modelRateLimitTestUserID.Add(1), 10), 60, 0, 1)
			if backend == "redis" {
				useRateLimitMiniRedis(t)
				limiter = redisRateLimitHandler(strconv.FormatInt(modelRateLimitTestUserID.Add(1), 10), 60, 0, 1)
			}
			router := newModelRateLimitTestRouter(limiter)
			router.GET("/failed-stream", func(c *gin.Context) {
				c.String(http.StatusOK, "data: failure\n\n")
				common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
			})
			router.GET("/success", func(c *gin.Context) { c.Status(http.StatusNoContent) })
			for _, tt := range []struct {
				path   string
				status int
			}{
				{"/failed-stream", http.StatusOK},
				{"/success", http.StatusNoContent},
				{"/success", http.StatusTooManyRequests},
			} {
				response := httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tt.path, nil))
				assert.Equal(t, tt.status, response.Code, tt.path)
			}
		})
	}
}

func TestMemoryModelRateLimitFailureStillConsumesTotalQuota(t *testing.T) {
	router := newModelRateLimitTestRouter(memoryRateLimitHandler(strconv.FormatInt(modelRateLimitTestUserID.Add(1), 10), 60, 1, 1))
	router.GET("/", func(c *gin.Context) { c.Status(http.StatusBadGateway) })
	for _, expected := range []int{http.StatusBadGateway, http.StatusTooManyRequests} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
		assert.Equal(t, expected, response.Code)
	}
}

func TestModelRateLimitReservesInFlightAndReleasesPanic(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			subject := strconv.FormatInt(modelRateLimitTestUserID.Add(1), 10)
			limiter := memoryRateLimitHandler(subject, 60, 0, 1)
			if backend == "redis" {
				useRateLimitMiniRedis(t)
				limiter = redisRateLimitHandler(subject, 60, 0, 1)
			}
			router := newModelRateLimitTestRouter(limiter)
			started := make(chan struct{})
			release := make(chan struct{})
			finished := make(chan struct{})
			router.GET("/pending", func(c *gin.Context) {
				close(started)
				<-release
				c.Status(http.StatusBadGateway)
			})
			router.GET("/panic", func(c *gin.Context) { panic("test handler failure") })
			router.GET("/success", func(c *gin.Context) { c.Status(http.StatusNoContent) })

			pending := httptest.NewRecorder()
			go func() {
				defer close(finished)
				router.ServeHTTP(pending, httptest.NewRequest(http.MethodGet, "/pending", nil))
			}()
			<-started
			limited := httptest.NewRecorder()
			router.ServeHTTP(limited, httptest.NewRequest(http.MethodGet, "/success", nil))
			assert.Equal(t, http.StatusTooManyRequests, limited.Code)
			close(release)
			<-finished
			assert.Equal(t, http.StatusBadGateway, pending.Code)

			require.Panics(t, func() {
				router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/panic", nil))
			})
			successful := httptest.NewRecorder()
			router.ServeHTTP(successful, httptest.NewRequest(http.MethodGet, "/success", nil))
			assert.Equal(t, http.StatusNoContent, successful.Code, "panic must release its reservation")
		})
	}
}

func TestModelRedisRateLimitUsesUTCRegardlessOfLocalTimezone(t *testing.T) {
	redisServer, redisClient := useRateLimitMiniRedis(t)
	previousLocation := time.Local
	time.Local = time.FixedZone("test-utc-plus-eight", 8*60*60)
	t.Cleanup(func() { time.Local = previousLocation })

	ctx := context.Background()
	recordKey := "rateLimit:MRRLS:model-utc-record"
	router := newModelRateLimitTestRouter(redisRateLimitHandler("model-utc-record", 60, 0, 2))
	router.GET("/", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	require.Equal(t, 204, performRateLimitRequest(router, "/", "127.0.0.1:1234").Code)
	recorded, err := redisClient.LIndex(ctx, recordKey, 0).Result()
	require.NoError(t, err)
	recordedAt, err := time.Parse(modelRateLimitTimeFormat, recorded)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().UTC(), recordedAt, 2*time.Second)

	withinWindow := time.Now().UTC().Add(-30 * time.Second).Format(modelRateLimitTimeFormat)
	_, err = redisServer.Push(recordKey, withinWindow)
	require.NoError(t, err)
	assert.Equal(t, 429, performRateLimitRequest(router, "/", "127.0.0.1:1234").Code)
	redisServer.FastForward(time.Minute)
	assert.Equal(t, 204, performRateLimitRequest(router, "/", "127.0.0.1:1234").Code)
}

func TestModelRateLimitConfiguredGroupsHaveIndependentBudgets(t *testing.T) {
	previousEnabled, previousMinutes := setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitDurationMinutes
	previousTotal, previousSuccess := setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount
	previousGroups, previousRedis := setting.ModelRequestRateLimitGroup2JSONString(), common.RedisEnabled
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitDurationMinutes = previousEnabled, previousMinutes
		setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount = previousTotal, previousSuccess
		common.RedisEnabled = previousRedis
		require.NoError(t, setting.UpdateModelRequestRateLimitGroupByJSONString(previousGroups))
	})
	setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitDurationMinutes = true, 1
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			common.RedisEnabled = false
			if backend == "redis" {
				useRateLimitMiniRedis(t)
			}
			for _, limit := range []string{"total", "success"} {
				t.Run(limit, func(t *testing.T) {
					if limit == "total" {
						setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount = 1, 0
						require.NoError(t, setting.UpdateModelRequestRateLimitGroupByJSONString(`{"a":[3,0],"b":[1,0]}`))
					} else {
						setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount = 0, 1
						require.NoError(t, setting.UpdateModelRequestRateLimitGroupByJSONString(`{"a":[0,3],"b":[0,1]}`))
					}
					userID := int(modelRateLimitTestUserID.Add(1)) + 950000
					router := gin.New()
					router.GET("/:group", func(c *gin.Context) {
						c.Set("id", userID)
						common.SetContextKey(c, constant.ContextKeyTokenGroup, c.Param("group")+",fallback")
						common.SetContextKey(c, constant.ContextKeyUsingGroup, c.Param("group"))
					}, ModelRequestRateLimit(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
					for _, step := range []struct {
						group  string
						status int
					}{
						{"a", 204}, {"a", 204}, {"b", 204}, {"b", 429}, {"a", 204}, {"a", 429},
						{"c", 204}, {"d", 429},
					} {
						assert.Equal(t, step.status, performRateLimitRequest(router, "/"+step.group, "127.0.0.1:1234").Code, step.group)
					}
				})
			}
		})
	}
}

func TestMemoryModelRateLimitReturnsExplainedOpenAIError(t *testing.T) {
	for _, limits := range [][2]int{{1, 0}, {0, 1}} {
		router := newModelRateLimitTestRouter(memoryRateLimitHandler(strconv.FormatInt(modelRateLimitTestUserID.Add(1), 10), 60, limits[0], limits[1]))
		router.GET("/", func(c *gin.Context) { c.Status(http.StatusNoContent) })
		require.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/", "127.0.0.1:1234").Code)
		response := performRateLimitRequest(router, "/", "127.0.0.1:1234")
		require.Equal(t, http.StatusTooManyRequests, response.Code)
		var body struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		assert.Contains(t, body.Error.Message, "请求数限制")
		assert.Equal(t, "new_api_error", body.Error.Type)
	}
}

// A crashed worker cannot release a reservation. Its lease must lapse even
// when other streams for this user are continuously extending the key TTL.
func TestRedisModelReservationsExpireIndividually(t *testing.T) {
	_, rdb := useRateLimitMiniRedis(t)
	ctx := context.Background()
	keys := []string{"rateLimit:MRRLS:lease-test", "rateLimit:pending:MRRLS:lease-test"}
	now := time.Now().UTC()
	ttl := int64(modelReservationTTL / time.Second)
	reserve := func(id string, at time.Time) int {
		allowed, err := reserveModelSuccess.Run(ctx, rdb, keys, at.Unix(), 2, at.Add(-time.Minute).Format(modelRateLimitTimeFormat), id, ttl).Int()
		require.NoError(t, err)
		return allowed
	}
	require.Equal(t, 1, reserve("gone", now))
	require.Equal(t, 1, reserve("live", now))
	require.NoError(t, renewModelSuccess.Run(ctx, rdb, keys[1:], "live", now.Add(modelReservationTTL/2).Unix(), ttl).Err())
	assert.Equal(t, 0, reserve("early", now.Add(modelReservationTTL-time.Second)))
	assert.Equal(t, 1, reserve("replacement", now.Add(modelReservationTTL)))
	assert.Equal(t, 0, reserve("excess", now.Add(modelReservationTTL)))
}
