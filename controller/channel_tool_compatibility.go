package controller

import (
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func toolManagementError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		common.ApiErrorI18n(c, i18n.MsgNotFound)
	case errors.Is(err, model.ErrToolProbeChanged):
		common.ApiErrorI18n(c, i18n.MsgToolStrategyChanged)
	default:
		common.ApiErrorI18n(c, i18n.MsgDatabaseError)
	}
}

func GetToolCompatibility(c *gin.Context) {
	settings, err := model.GetToolProbeSettings()
	if err != nil {
		toolManagementError(c, err)
		return
	}
	total, byChannel, err := model.ToolProbeUsageToday()
	if err != nil {
		toolManagementError(c, err)
		return
	}
	history, err := model.RecentToolProbes()
	if err != nil {
		toolManagementError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"settings": settings, "used_tokens": total, "channel_usage": byChannel, "history": history})
}

func SaveToolProbeSettings(c *gin.Context) {
	// Require an explicit scope and spend limits. An omitted false value
	// must never broaden Gemini-only consent to all channels.
	var request struct {
		Enabled            *bool                    `json:"enabled"`
		ProbesEnabled      *bool                    `json:"probes_enabled"`
		GeminiOnly         *bool                    `json:"gemini_only"`
		DailyTokens        *int64                   `json:"daily_tokens"`
		ChannelDailyTokens *int64                   `json:"channel_daily_tokens"`
		CooldownHours      int                      `json:"cooldown_hours"`
		Expected           *model.ToolProbeSettings `json:"expected_settings"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &request) != nil ||
		request.Expected == nil || request.Enabled == nil || request.ProbesEnabled == nil || request.GeminiOnly == nil ||
		request.DailyTokens == nil || *request.DailyTokens < 0 || *request.DailyTokens > 100000000 ||
		request.ChannelDailyTokens == nil || *request.ChannelDailyTokens < 0 || *request.ChannelDailyTokens > 100000000 ||
		request.CooldownHours < 1 || request.CooldownHours > 720 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	settings := model.ToolProbeSettings{
		Enabled: *request.Enabled, ProbesEnabled: *request.ProbesEnabled, GeminiOnly: *request.GeminiOnly,
		DailyTokens: *request.DailyTokens, ChannelDailyTokens: *request.ChannelDailyTokens, CooldownHours: request.CooldownHours,
	}
	if err := model.ReplaceToolProbeSettings(c.Request.Context(), *request.Expected, settings); err != nil {
		toolManagementError(c, err)
		return
	}
	common.ApiSuccess(c, settings)
}

func ListChannelToolStrategies(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("channel_id"))
	if err != nil || id <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	ch, err := model.GetChannelById(id, false)
	if err != nil {
		toolManagementError(c, err)
		return
	}
	settings := ch.GetSetting()
	rows, err := model.ListChannelToolStrategies(c.Request.Context(), id)
	if err != nil {
		toolManagementError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": settings.ToolCallCompatibilityEnabled, "passthrough": settings.PassThroughBodyEnabled || model_setting.GetGlobalSettings().PassThroughRequestEnabled, "strategies": rows})
}

func SetChannelToolStrategy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("channel_id"))
	var request model.ToolStrategyEdit
	if err != nil || id <= 0 || common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &request) != nil ||
		(request.ExpectedLocked == nil) != (request.ExpectedStrategy == nil) ||
		!slices.Contains([]string{"reset", "auto", "native", "repair", "prompt"}, request.Strategy) || len(request.CacheKey) != 64 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if _, err := hex.DecodeString(request.CacheKey); err != nil || request.CacheKey != strings.ToLower(request.CacheKey) {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if err := model.SetChannelToolStrategy(c.Request.Context(), id, request); err != nil {
		toolManagementError(c, err)
		return
	}
	service.ForgetToolStrategy(request.CacheKey)
	common.ApiSuccess(c, nil)
}
