package middleware

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// maskChannelRoutingError replaces channel-routing failure text（无可用渠道等，
// 会暴露分组/渠道架构）with the unified error message when configured, keeping
// the original message in the runtime log for admins.
func maskChannelRoutingError(c *gin.Context, message string) string {
	overrideText, ok := service.ChannelErrorOverrideText(c)
	if !ok {
		return common.PublicErrorText(message)
	}
	logger.LogError(c.Request.Context(), fmt.Sprintf("channel routing error (masked for user): %s", message))
	return overrideText
}

func abortWithOpenAiMessage(c *gin.Context, statusCode int, message string, code ...types.ErrorCode) {
	codeStr := ""
	if len(code) > 0 {
		codeStr = common.PublicErrorText(string(code[0]))
	}
	userId := c.GetInt("id")
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"message": common.MessageWithRequestId(message, c.GetString(common.RequestIdKey)),
			"type":    "new_api_error",
			"code":    codeStr,
		},
	})
	c.Abort()
	logger.LogError(c.Request.Context(), fmt.Sprintf("user %d | %s", userId, message))
}

func abortWithMidjourneyMessage(c *gin.Context, statusCode int, code int, description string) {
	c.JSON(statusCode, gin.H{
		"description": common.PublicErrorText(description),
		"type":        "new_api_error",
		"code":        code,
	})
	c.Abort()
	logger.LogError(c.Request.Context(), description)
}
