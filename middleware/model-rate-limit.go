package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/common/limiter"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	ModelRequestRateLimitCountMark        = "MRRL"
	ModelRequestRateLimitSuccessCountMark = "MRRLS"
	modelRateLimitTimeFormat              = "2006-01-02T15:04:05.000Z"
)

// Keep the existing newest-first UTC success list for rolling upgrades. The
// Nth newest success must be outside the window, where N excludes live leases.
var reserveModelSuccess = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', tonumber(ARGV[1]) - tonumber(ARGV[5]))
if redis.call('ZSCORE', KEYS[2], ARGV[4]) then return 1 end
local slots = tonumber(ARGV[2]) - redis.call('ZCARD', KEYS[2])
if slots <= 0 then return 0 end
local last = redis.call('LINDEX', KEYS[1], slots - 1)
if last and last > ARGV[3] then return 0 end
redis.call('ZADD', KEYS[2], ARGV[1], ARGV[4])
redis.call('EXPIRE', KEYS[2], ARGV[5])
return 1
`)

var renewModelSuccess = redis.NewScript(`
if redis.call('ZSCORE', KEYS[1], ARGV[1]) then
  redis.call('ZADD', KEYS[1], ARGV[2], ARGV[1])
  redis.call('EXPIRE', KEYS[1], ARGV[3])
end
return 1
`)

var completeModelSuccess = redis.NewScript(`
if redis.call('ZREM', KEYS[2], ARGV[1]) == 1 and ARGV[2] ~= '' then
  redis.call('LPUSH', KEYS[1], ARGV[2])
  redis.call('LTRIM', KEYS[1], 0, tonumber(ARGV[3]) - 1)
  redis.call('EXPIRE', KEYS[1], ARGV[4])
end
return 1
`)

// Renew long streams independently of the success window. If a process
// disappears, its reservations eventually stop counting even on busy keys.
const modelReservationTTL = 2 * time.Minute

func keepModelReservation(ctx context.Context, rdb *redis.Client, key, id string) {
	ticker := time.NewTicker(modelReservationTTL / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			err := renewModelSuccess.Run(ctx, rdb, []string{key}, id, now.Unix(), int64(modelReservationTTL/time.Second)).Err()
			if err != nil && ctx.Err() == nil {
				common.SysError("renew model rate limit reservation: " + err.Error())
			}
		}
	}
}

// Redis限流处理器
func redisRateLimitHandler(subject string, duration int64, totalMaxCount, successMaxCount int) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := context.Background()
		rdb := common.RDB
		if (successMaxCount > 0 || totalMaxCount > 0) && (rdb == nil || duration <= 0) {
			abortWithOpenAiMessage(c, http.StatusInternalServerError, "rate_limit_check_failed")
			return
		}

		success := false
		if successMaxCount > 0 {
			suffix := ModelRequestRateLimitSuccessCountMark + ":" + subject
			keys := []string{"rateLimit:" + suffix, "rateLimit:pending:" + suffix}
			id := common.GetUUID()
			now := time.Now().UTC()
			cutoff := now.Add(-time.Duration(duration) * time.Second).Format(modelRateLimitTimeFormat)
			allowed, err := reserveModelSuccess.Run(ctx, rdb, keys, now.Unix(), successMaxCount, cutoff, id, int64(modelReservationTTL/time.Second)).Int()
			if err != nil {
				common.SysError("reserve model rate limit: " + err.Error())
				abortWithOpenAiMessage(c, http.StatusInternalServerError, "rate_limit_check_failed")
				return
			}
			if allowed != 1 {
				abortWithOpenAiMessage(c, http.StatusTooManyRequests, fmt.Sprintf("您已达到请求数限制：%d分钟内最多请求%d次", setting.ModelRequestRateLimitDurationMinutes, successMaxCount))
				return
			}
			leaseCtx, cancel := context.WithCancel(ctx)
			go keepModelReservation(leaseCtx, rdb, keys[1], id)
			defer func() {
				cancel()
				completed := ""
				if success {
					completed = time.Now().UTC().Format(modelRateLimitTimeFormat)
				}
				if err := completeModelSuccess.Run(ctx, rdb, keys, id, completed, successMaxCount, duration).Err(); err != nil {
					common.SysError("complete model rate limit reservation: " + err.Error())
				}
			}()
		}

		//2.检查总请求数限制并记录总请求（当totalMaxCount为0时会自动跳过，使用令牌桶限流器
		if totalMaxCount > 0 {
			totalKey := fmt.Sprintf("rateLimit:%s", subject)
			// 初始化
			tb := limiter.New(ctx, rdb)
			allowed, err := tb.Allow(
				ctx,
				totalKey,
				limiter.WithCapacity(int64(totalMaxCount)*duration),
				limiter.WithRate(int64(totalMaxCount)),
				limiter.WithRequested(duration),
			)

			if err != nil {
				fmt.Println("检查总请求数限制失败:", err.Error())
				abortWithOpenAiMessage(c, http.StatusInternalServerError, "rate_limit_check_failed")
				return
			}

			if !allowed {
				abortWithOpenAiMessage(c, http.StatusTooManyRequests, fmt.Sprintf("您已达到总请求数限制：%d分钟内最多请求%d次，包括失败次数，请检查您的请求是否正确", duration/60, totalMaxCount))
				return
			}
		}

		// 4. 处理请求
		c.Next()

		success = modelRequestSucceeded(c)
	}
}

// 内存限流处理器
func memoryRateLimitHandler(subject string, duration int64, totalMaxCount, successMaxCount int) gin.HandlerFunc {
	inMemoryRateLimiter.Init(time.Duration(duration) * time.Second)

	return func(c *gin.Context) {
		totalKey := ModelRequestRateLimitCountMark + subject
		successKey := ModelRequestRateLimitSuccessCountMark + subject

		// 1. 检查总请求数限制（当totalMaxCount为0时跳过）
		if totalMaxCount > 0 && !inMemoryRateLimiter.Request(totalKey, totalMaxCount, duration) {
			abortWithOpenAiMessage(c, http.StatusTooManyRequests, fmt.Sprintf("您已达到总请求数限制：%d分钟内最多请求%d次，包括失败次数，请检查您的请求是否正确", duration/60, totalMaxCount))
			return
		}

		// Reserve before starting work so simultaneous requests cannot exceed
		// the success limit. Zero disables only the success limit.
		var reservation *common.RateLimitReservation
		if successMaxCount > 0 {
			reservation = inMemoryRateLimiter.Reserve(successKey, successMaxCount, duration)
			if reservation == nil {
				abortWithOpenAiMessage(c, http.StatusTooManyRequests, fmt.Sprintf("您已达到请求数限制：%d分钟内最多请求%d次", duration/60, successMaxCount))
				return
			}
			defer reservation.Complete(false)
		}

		// 3. 处理请求
		c.Next()

		// 4. 如果请求成功，记录到实际的成功请求计数中
		reservation.Complete(modelRequestSucceeded(c))
	}
}

func modelRequestSucceeded(c *gin.Context) bool {
	return c.Writer.Status() < http.StatusBadRequest && !common.GetContextKeyBool(c, constant.ContextKeyResponseFailed)
}

// ModelRequestRateLimit 模型请求限流中间件
func ModelRequestRateLimit() func(c *gin.Context) {
	return func(c *gin.Context) {
		// 读取与配置同步共用同一把锁，请求完成时仍使用准入时的限流窗口。
		common.OptionMapRWMutex.RLock()
		enabled := setting.ModelRequestRateLimitEnabled
		duration := int64(setting.ModelRequestRateLimitDurationMinutes) * 60
		totalMaxCount := setting.ModelRequestRateLimitCount
		successMaxCount := setting.ModelRequestRateLimitSuccessCount
		common.OptionMapRWMutex.RUnlock()
		if !enabled {
			c.Next()
			return
		}

		// TokenAuth resolves a multi-group token to its authenticated primary group.
		// Count admission against that group before channel selection/retry.
		group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		if group == "" {
			group = common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
		}
		if group == "" {
			group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		}

		// Groups with configured limits have separate counters; all other groups share the user limit.
		subject := strconv.Itoa(c.GetInt("id"))
		groupTotalCount, groupSuccessCount, found := setting.GetGroupRateLimit(group)
		if found {
			totalMaxCount = groupTotalCount
			successMaxCount = groupSuccessCount
			subject += ":" + group
		}

		// 根据存储类型选择并执行限流处理器
		if common.RedisEnabled {
			redisRateLimitHandler(subject, duration, totalMaxCount, successMaxCount)(c)
		} else {
			memoryRateLimitHandler(subject, duration, totalMaxCount, successMaxCount)(c)
		}
	}
}
