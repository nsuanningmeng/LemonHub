package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/pkg/riskgate"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	case relayconstant.RelayModeToolsSearch, relayconstant.RelayModeToolsFetch:
		err = relay.DeepSeekToolsHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			if overrideText, ok := newAPIError.UserMessageOverride(); ok {
				newAPIError.ApplyUserMessageOverride(common.MessageWithRequestId(overrideText, requestId))
			} else {
				newAPIError.SetMessage(common.MessageWithRequestId(maskMappedModelName(c, newAPIError.Error()), requestId))
			}
			if relayFormat != types.RelayFormatOpenAIRealtime && c.Writer.Written() {
				emitCommittedRelayError(c, relayFormat, newAPIError)
				return
			}
			if relayFormat != types.RelayFormatOpenAIRealtime {
				c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
				for _, name := range []string{"Transfer-Encoding", "Connection", "X-Accel-Buffering"} {
					c.Writer.Header().Del(name)
				}
				delete(c.Keys, "event_stream_headers_set")
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithStatusCode(http.StatusBadRequest), types.ErrOptionWithSkipRetry())
		}
		return
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	sensitiveMode := setting.SensitivePromptMode()
	needSensitiveCheck := sensitiveMode != "off"
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, _ := service.CheckSensitiveText(meta.CombineText)
		if contains && sensitiveMode == "warn" {
			logger.LogWarn(c, "sensitive-word list matched (warning only)")
		} else if contains {
			logger.LogWarn(c, "sensitive-word list matched (enforced)")
			newAPIError = types.NewErrorWithStatusCode(errors.New("request contains content blocked by the configured sensitive-word policy"), types.ErrorCodeSensitiveWordsDetected, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			return
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)

	priceData, err := helper.ModelPriceHelper(c, relayInfo, tokens, meta)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	if !riskgate.BeforeBilling(c, relayInfo.OriginModelName) {
		return
	}
	if priceData.FreeModel {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		newAPIError = service.PreConsumeBilling(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			return
		}
	}

	defer func() {
		// A panic before the first write bypasses the normal error return. The
		// session owns idempotency and refuses to refund uncertain commits.
		if interrupted := recover(); interrupted != nil {
			if relayInfo.Billing != nil {
				outcome := relayInfo.StreamOutcome()
				if !c.Writer.Written() || (outcome.ResponseFailure != "" && outcome.PartialUsage == nil) ||
					(outcome.CancelledWithoutBillableOutput && relayInfo.IsPureDownstreamCancellation()) {
					relayInfo.Billing.Refund(c)
				} else if relayInfo.Billing.NeedsRefund() {
					logger.LogError(c, "relay interrupted after write, reconcile billing for request "+relayInfo.RequestId)
				}
			}
			panic(interrupted)
		}
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			outcome := relayInfo.StreamOutcome()
			if outcome.PartialUsage != nil {
				// The adapter delivered a usable partial result. Its settlement
				// owns the charge even when the stream ended with an error.
				return
			}
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			if outcome.ResponseFailure == "" {
				service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
			}
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: common.NormalizeRelayPath(c.Request.URL.Path),
		Retry:       common.GetPointer(0),
	}
	clientIsStream := relayInfo.IsStream
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil
	errorLogs := &relayChannelErrorLogs{}
	c.Set(relayChannelErrorLogsKey, errorLogs)
	defer func() {
		errorLogs.record(newAPIError)
		delete(c.Keys, relayChannelErrorLogsKey)
	}()

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		// A previous channel may have forced SSE for a non-streaming client.
		// Resolve protection against the client's original mode on every route.
		relayInfo.IsStream = clientIsStream
		common.SetContextKey(c, constant.ContextKeyIsStream, clientIsStream)
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			// On a retry, channel acquisition failed (pool exhausted — e.g. the only channel was
			// auto-disabled by the upstream error we just hit — or group/selection failed). The
			// REAL upstream failure is more useful to the client than the internal "channel not
			// found", so surface LastError instead of masking it, then stop (nothing left to try).
			if relayInfo.LastError != nil && retryParam.GetRetry() > 0 {
				// 透传真实上游失败：沿用循环内的打标决策（泄密门控已做过），
				// 不能在此按路由类补标，否则内容审核等有用报错会被误遮
				newAPIError = relayInfo.LastError
			} else {
				newAPIError = channelErr
				// 无可用渠道/获取渠道失败会暴露分组与渠道架构，属路由类，
				// 无需关键词命中即纳入屏蔽（渠道配置文案优先，全局兜底）
				if overrideText, ok := service.ChannelErrorOverrideText(c); ok {
					newAPIError.SetUserMessageOverride(overrideText)
				}
			}
			break
		}
		channel, profile, policyErr := checkCapabilityAttempt(c, relayInfo, channel)
		if policyErr != nil {
			newAPIError = policyErr
			if relayInfo.LastError != nil {
				// An ineligible fallback must not mask the previous upstream
				// failure or discard that channel's user-facing error override.
				newAPIError = relayInfo.LastError
			}
			break
		}
		addUsedChannel(c, channel.Id)
		if relayInfo.RetryIndex > 0 {
			riskgate.Retry(c)
		}
		if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
			newAPIError = billingErr
			break
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		// Uncommitted SSE headers from a failed attempt must not label a retry's JSON.
		if !c.Writer.Written() {
			for _, name := range []string{"Content-Type", "Transfer-Encoding", "Connection", "X-Accel-Buffering"} {
				c.Writer.Header().Del(name)
			}
			delete(c.Keys, "event_stream_headers_set")
		}

		// A successful retry must not inherit the previous attempt's outcome.
		common.SetContextKey(c, constant.ContextKeyResponseFailed, false)
		relayInfo.StreamStatus = nil
		relayInfo.ResetStreamOutcome()
		relayInfo.ResetConversionDiagnostics()
		newAPIError = relayAttempt(c, relayInfo, relayFormat, profile)
		if riskgate.Rejected(c) {
			newAPIError = nil
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			return
		}
		if newAPIError == nil {
			riskgate.UpstreamOutcome(c, false, "")
			if relayInfo.HasSendResponse() {
				riskgate.FirstToken(c, relayInfo.FirstResponseTime)
			}
		} else {
			riskgate.UpstreamOutcome(c, true, string(newAPIError.GetErrorCode()))
		}
		if newAPIError != nil {
			// A context ending later cannot erase a previously classified upstream error.
			requestErr := c.Request.Context().Err()
			confirmedStreamFailure := false
			if status := relayInfo.StreamStatus; status != nil {
				switch status.EndReason {
				case relaycommon.StreamEndReasonTimeout, relaycommon.StreamEndReasonPanic:
					confirmedStreamFailure = true
				case relaycommon.StreamEndReasonScannerErr, relaycommon.StreamEndReasonHandlerStop:
					confirmedStreamFailure = status.EndError != nil && (requestErr == nil || !errors.Is(status.EndError, requestErr))
				}
			}
			if confirmedStreamFailure || relayInfo.StreamOutcome().UpstreamFailed || requestErr == nil || !errors.Is(newAPIError, requestErr) {
				relayInfo.MarkUpstreamFailureStatus(newAPIError.StatusCode)
			} else {
				// HandlerStop may win the scanner select before its context branch.
				// The wrapped request cause independently confirms downstream cancellation.
				relayInfo.MarkDownstreamCancelled()
			}
		}

		if relayInfo.IsPureDownstreamCancellation() {
			// Only explicit downstream cancellation facts can neutralize this attempt.
			// A failed upstream protocol/transport outcome takes priority in the facts.
			if newAPIError != nil && relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			newAPIError = nil
			relayInfo.LastError = nil
			other := map[string]interface{}{
				"error_type": "downstream_cancelled", "status_code": 499,
				"admin_info": map[string]interface{}{"stream_outcome": "downstream_cancelled"},
			}
			if c.Request != nil && c.Request.URL != nil {
				other["request_path"] = c.Request.URL.Path
			}
			model.RecordErrorLog(c, relayInfo.UserId, relayInfo.ChannelId, relayInfo.OriginModelName,
				c.GetString("token_name"), "downstream_cancelled", relayInfo.TokenId,
				int(time.Since(relayInfo.StartTime).Seconds()), relayInfo.IsStream, relayInfo.UsingGroup, other, false, time.Now())
			return
		}

		if newAPIError == nil {
			if status := relayInfo.StreamStatus; status != nil && (!status.IsNormalEnd() || status.HasErrors()) {
				common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
			}
			relayInfo.LastError = nil
			return
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		// 渠道来源错误仅在命中泄密关键词时替换（内容审核等有用报错透传）；
		// 需在 processChannelError 前打标，错误日志据此记录用户实际看到的文案
		if overrideText, ok := service.ChannelErrorOverrideForError(c, newAPIError.Error()+" "+string(newAPIError.GetErrorCode())); ok {
			newAPIError.SetUserMessageOverride(overrideText)
		}

		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)

		if relayInfo.StreamOutcome().ResponseFailure != "" || !shouldRetry(c, newAPIError, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
		if profile != nil {
			// Re-evaluate the original conversation on the next channel, even
			// when this attempt trimmed history or added a reminder.
			relayInfo.Request, relayInfo.CapabilityInput = request, nil
			relayInfo.SetEstimatePromptTokens(tokens)
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil {
		// Only whitelisted HTTP errors lower the success rate; other errors
		// contribute successful samples. An empty whitelist counts every error.
		success := !perf_metrics_setting.ShouldCountErrorAsFailure(newAPIError.StatusCode)
		sample := perfmetrics.BuildRelaySample(relayInfo, success, 0, time.Now())
		sample.Success = success // This path already classified the final mapped HTTP status.
		gopool.Go(func() {
			perfmetrics.Record(sample)
		})
	}
}

func relayAttempt(c *gin.Context, info *relaycommon.RelayInfo, format types.RelayFormat, profile *model.ChannelCapability) *types.NewAPIError {
	// An earlier failed attempt may have received HTTP 200 with an error body.
	info.CapabilityProtocol = ""
	ingress := capabilityProtocol(info)
	owner := profile
	if snapshot := capabilityRuntime.snapshot.Load(); owner == nil && snapshot != nil && ingress != "" {
		channelID := c.GetInt("channel_id")
		if snapshot.keyed[channelID] {
			owner = snapshot.protocolOwner(channelID, info.OriginModelName, ingress, capabilityCredential(c))
		} else {
			owner = snapshot.protocolOwners[capabilityRoute{channel: channelID, model: info.OriginModelName}]
		}
	}
	info.CapabilityTracking = owner != nil
	var capture *capabilityResponse
	if profile != nil && profile.BehaviorMode != "off" && info.CapabilityInput != nil {
		capture = startCapabilityCapture(c, info, profile)
		if capture != nil {
			defer capture.release(c, info)
		}
	}
	var err *types.NewAPIError
	switch format {
	case types.RelayFormatOpenAIRealtime:
		err = relay.WssHelper(c, info)
	case types.RelayFormatClaude:
		err = relay.ClaudeHelper(c, info)
	case types.RelayFormatGemini:
		err = geminiRelayHandler(c, info)
	default:
		err = relayHandler(c, info)
	}
	outcome := info.StreamOutcome()
	if err == nil && !outcome.UpstreamFailed && !outcome.DownstreamCancelled && info.ChannelMeta != nil && info.ToolCompatibility != nil {
		info.ToolCompatibility.CommitObservation()
	}
	if outcome.ResponseFailure != "" {
		c.Set("relay_response_failure", outcome.ResponseFailure)
		c.Set("relay_partial_output", outcome.PartialUsage != nil)
		c.Set("relay_output_overrun", outcome.OutputOverrun)
		c.Set("relay_gemini_output_tokens", outcome.GeminiOutputTokens)
	}
	if owner != nil && !riskgate.Rejected(c) {
		var protocol *service.CapabilityProtocolEvent
		if err == nil && !info.IsChannelTest {
			protocol = successfulCapabilityProtocol(c, info, ingress, "relay")
		}
		toolRewrite := info.ChannelMeta != nil && info.ToolCompatibility != nil && !info.ToolCompatibility.NativeOnly
		if toolRewrite {
			capture = nil
		}
		if profile != nil && (info.CapabilityTracking || toolRewrite) {
			observeCapabilityAttempt(c, info, profile, err, capture, protocol)
		} else if protocol != nil && owner.ID != 0 {
			queueProtocolObservation(owner, protocol)
		}
	}
	return err
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if err != nil {
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s", selectGroup, info.OriginModelName, err.Error()), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewError(fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）", selectGroup, info.OriginModelName), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

// emitCommittedRelayError is the single owner of the failed stream's error event.
// An already committed non-stream response or a broken/cancelled connection is closed.
func emitCommittedRelayError(c *gin.Context, format types.RelayFormat, relayErr *types.NewAPIError) {
	if c == nil || c.Writer == nil || c.Request == nil || c.Request.Context().Err() != nil || len(c.Errors) != 0 || c.GetBool("relay_stream_write_failed") {
		return
	}
	if c.GetBool("relay_committed_error_sent") || c.GetBool("relay_stream_error_emitted") || !strings.Contains(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
		return
	}
	c.Set("relay_committed_error_sent", true)
	upstream := relayErr.ToOpenAIError()
	var payload any = gin.H{"error": upstream}
	event := ""
	switch format {
	case types.RelayFormatClaude:
		event = "error"
		payload = gin.H{"type": "error", "error": relayErr.ToClaudeError()}
	case types.RelayFormatOpenAIResponses:
		event = "error"
		var code any
		switch value := upstream.Code.(type) {
		case string:
			code = value
		case float64, float32, int, int32, int64, uint, uint32, uint64, json.Number:
			code = fmt.Sprint(value)
		}
		payload = gin.H{"type": "error", "code": code, "message": upstream.Message, "param": nil}
	case types.RelayFormatGemini:
		status := "UNKNOWN"
		switch relayErr.StatusCode {
		case 400:
			status = "INVALID_ARGUMENT"
		case 401:
			status = "UNAUTHENTICATED"
		case 403:
			status = "PERMISSION_DENIED"
		case 429:
			status = "RESOURCE_EXHAUSTED"
		case 503:
			status = "UNAVAILABLE"
		case 502:
			status = "INTERNAL"
		}
		payload = gin.H{"error": gin.H{"code": relayErr.StatusCode, "status": status, "message": upstream.Message}}
	}
	data, err := common.Marshal(payload)
	if err != nil {
		return
	}
	frame := "data: " + string(data) + "\n\n"
	if event != "" {
		frame = "event: " + event + "\n" + frame
	}
	if n, err := c.Writer.WriteString(frame); err != nil || n != len(frame) {
		c.Set("relay_stream_write_failed", true)
		return
	}
	if err := helper.FlushWriter(c); err != nil {
		c.Set("relay_stream_write_failed", true)
	}
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if c != nil && c.Writer != nil && c.Writer.Written() {
		return false
	}
	if openaiErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		// A garbled/non-JSON upstream body (BadResponseBody) is only truly un-retryable once we
		// have already begun writing a response to the client (e.g. a stream has started) —
		// retrying then would corrupt the client's response. If nothing has been written yet and
		// the HTTP status is otherwise retryable (e.g. a 502/503 returning an HTML error page),
		// fall through to the normal status-code policy so the retryable upstream failure is not
		// silently dropped despite its status code being in the operator's retry list.
		if c != nil && c.Writer != nil && c.Writer.Written() {
			return false
		}
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

// maskMappedModelName hides model redirection from user-visible error text:
// upstream error messages routinely embed the actual (mapped) model name, so
// replace it with the model the user requested. Only whole model-name tokens
// are replaced — a mapped "gpt-5" must not rewrite "gpt-5-nano" into
// "gpt-5-mini-nano".
func maskMappedModelName(c *gin.Context, message string) string {
	upstreamModel := common.GetContextKeyString(c, constant.ContextKeyUpstreamModelName)
	if upstreamModel == "" || message == "" {
		return message
	}
	originModel := c.GetString("original_model")
	if originModel == "" || originModel == upstreamModel {
		return message
	}

	isAlnum := func(b byte) bool {
		return ('0' <= b && b <= '9') || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
	}
	// A match extends into a longer model token when the adjacent character is
	// alphanumeric, or is a name separator (-._) glued to more alphanumerics.
	continuesToken := func(pos int, forward bool) bool {
		if pos < 0 || pos >= len(message) {
			return false
		}
		b := message[pos]
		if isAlnum(b) {
			return true
		}
		if b == '-' || b == '.' || b == '_' {
			next := pos + 1
			if !forward {
				next = pos - 1
			}
			return next >= 0 && next < len(message) && isAlnum(message[next])
		}
		return false
	}

	var sb strings.Builder
	start := 0
	for {
		idx := strings.Index(message[start:], upstreamModel)
		if idx < 0 {
			sb.WriteString(message[start:])
			break
		}
		matchStart := start + idx
		matchEnd := matchStart + len(upstreamModel)
		sb.WriteString(message[start:matchStart])
		if continuesToken(matchStart-1, false) || continuesToken(matchEnd, true) {
			sb.WriteString(upstreamModel)
		} else {
			sb.WriteString(originModel)
		}
		start = matchEnd
	}
	return sb.String()
}

const relayChannelErrorLogsKey = "relay_channel_error_logs"

type relayChannelErrorLog struct {
	context    *gin.Context
	err        *types.NewAPIError
	recordedAt time.Time
}

type relayChannelErrorLogs struct {
	attempts []relayChannelErrorLog
}

func (logs *relayChannelErrorLogs) record(finalError *types.NewAPIError) {
	for i, attempt := range logs.attempts {
		isRetry := i < len(logs.attempts)-1 || attempt.err != finalError
		recordChannelErrorLog(attempt.context, attempt.err, isRetry, attempt.recordedAt)
	}
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	if service.ShouldDisableChannel(err) && channelError.AutoBan {
		// 必须在派发协程前同步取值：响应 defer 会改写 err.Err（SetMessage/
		// ApplyUserMessageOverride），闭包内惰性求值既是数据竞争，也会把
		// 改写后的文案而非原始上游错误记为禁用原因
		reason := err.ErrorWithStatusCode()
		gopool.Go(func() {
			service.DisableChannel(channelError, reason)
		})
	}

	if !constant.ErrorLogEnabled || !types.IsRecordErrorLog(err) {
		return
	}
	if pending, ok := c.Get(relayChannelErrorLogsKey); ok {
		// Classify attempts only after the request finishes. This also handles a
		// retry whose channel selection fails, leaving the last upstream error final.
		// Copy the context now so later attempts cannot replace channel metadata.
		logs := pending.(*relayChannelErrorLogs)
		snapshot := c.Copy()
		delete(snapshot.Keys, relayChannelErrorLogsKey)
		logs.attempts = append(logs.attempts, relayChannelErrorLog{snapshot, err, time.Now()})
		return
	}
	recordChannelErrorLog(c, err, false, time.Now())
}

func recordChannelErrorLog(c *gin.Context, err *types.NewAPIError, isRetry bool, recordedAt time.Time) {
	// 保存错误日志到mysql中
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := c.GetString("original_model")
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	channelId := c.GetInt("channel_id")
	other := make(map[string]interface{})
	if c.Request != nil && c.Request.URL != nil {
		other["request_path"] = c.Request.URL.Path
	}
	other["error_type"] = err.GetErrorType()
	other["error_code"] = err.GetErrorCode()
	other["status_code"] = err.StatusCode
	other["channel_id"] = channelId
	other["channel_name"] = c.GetString("channel_name")
	other["channel_type"] = c.GetInt("channel_type")
	if upstreamModel := common.GetContextKeyString(c, constant.ContextKeyUpstreamModelName); upstreamModel != "" {
		// The log content below is scrubbed of the mapped model name;
		// keep the actual upstream model visible to admins here
		// (formatUserLogs strips these keys for non-admin viewers).
		other["is_model_mapped"] = true
		other["upstream_model_name"] = upstreamModel
	}
	adminInfo := make(map[string]interface{})
	adminInfo["use_channel"] = c.GetStringSlice("use_channel")
	if reason := c.GetString("relay_response_failure"); reason != "" {
		adminInfo["response_failure"] = reason
		adminInfo["partial_output"] = c.GetBool("relay_partial_output")
		if c.GetBool("relay_output_overrun") {
			adminInfo["output_limit_exceeded"] = true
			raw, _ := c.Get("relay_gemini_output_tokens")
			if tokens, _ := raw.(*relaycommon.GeminiOutputTokens); tokens != nil {
				adminInfo["gemini_output_tokens"] = tokens
			}
		}
	}
	if overrideText, tagged := err.UserMessageOverride(); tagged {
		// The user-facing response was replaced with the fixed error text;
		// this log entry keeps the original message for admins, and the
		// user-visible text is stored so user log views can mask consistently.
		adminInfo["error_override_enabled"] = true
		adminInfo["error_override_text"] = overrideText
	}
	isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
	if isMultiKey {
		adminInfo["is_multi_key"] = true
		adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	}
	service.AppendChannelAffinityAdminInfo(c, adminInfo)
	other["admin_info"] = adminInfo
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = recordedAt
	}
	useTimeSeconds := int(recordedAt.Sub(startTime).Seconds())
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName, maskMappedModelName(c, err.MaskSensitiveErrorWithStatusCode()), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other, isRetry, recordedAt)
}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *taskdto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		}
		// MJ 的 mjErr 大多是本站校验/流程错误（额度不足、参数缺失等），必须保留原文；
		// 上游业务失败的原文替换在 RelayMidjourneySubmit 写响应体处按渠道配置处理。
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	var loggedTaskErr *taskdto.TaskError
	var loggedChannelErr *types.NewAPIError
	errorLogs := &relayChannelErrorLogs{}
	c.Set(relayChannelErrorLogsKey, errorLogs)
	defer func() {
		if taskErr == nil || taskErr != loggedTaskErr {
			loggedChannelErr = nil
		}
		errorLogs.record(loggedChannelErr)
		delete(c.Keys, relayChannelErrorLogsKey)
	}()
	defer func() {
		if taskErr != nil && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: common.NormalizeRelayPath(c.Request.URL.Path),
		Retry:       common.GetPointer(0),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					logger.LogError(c, "setup locked channel failed: "+setupErr.Error())
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					if overrideText, ok := service.ChannelErrorOverrideText(c); ok {
						taskErr.UserMessageOverride = overrideText
					}
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				// 无可用渠道类路由错误纳入统一错误信息屏蔽范围
				if overrideText, ok := service.ChannelErrorOverrideText(c); ok {
					taskErr.UserMessageOverride = overrideText
				}
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		if taskErr == nil {
			break
		}

		if !taskErr.LocalError {
			wrappedErr := types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode)
			loggedTaskErr, loggedChannelErr = taskErr, wrappedErr
			// 渠道来源的任务错误仅在命中泄密关键词时替换
			if overrideText, ok := service.ChannelErrorOverrideForError(c, taskErr.Message+" "+taskErr.Code); ok {
				taskErr.UserMessageOverride = overrideText
				wrappedErr.SetUserMessageOverride(overrideText)
			}
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				wrappedErr)
		}

		if !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：结算 + 日志 + 插入任务 ──
	if taskErr == nil {
		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		task.PrivateData.BillingContext = &model.TaskBillingContext{
			ModelPrice:      relayInfo.PriceData.ModelPrice,
			GroupRatio:      relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:      relayInfo.PriceData.ModelRatio,
			OtherRatios:     relayInfo.PriceData.OtherRatios(),
			OriginModelName: relayInfo.OriginModelName,
			PerCallBilling:  common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		}
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if finalizeErr := service.PersistAndSettleTaskSubmission(c, relayInfo, task); finalizeErr != nil {
			common.SysError("finalize task submission error: " + finalizeErr.Error())
			taskErr = service.TaskErrorWrapperLocal(finalizeErr, "finalize_task_submission_failed", http.StatusInternalServerError)
		} else {
			if logErr := service.LogTaskConsumption(c, relayInfo, task); logErr != nil {
				common.SysError("record task consumption error: " + logErr.Error())
			}
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *taskdto.TaskError) {
	common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
	if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	// 任务错误多为上游原文透传，可能含映射后的真实模型名，需替换为请求模型名
	taskErr.Message = maskMappedModelName(c, taskErr.Message)
	// 配置了统一错误信息时，最终展示给用户的文本以配置为准；
	// code 字段同样可能暴露渠道架构（channel_not_found 等），一并中和
	if taskErr.UserMessageOverride != "" {
		taskErr.Message = taskErr.UserMessageOverride
		taskErr.Code = string(types.ErrorTypeUpstreamError)
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *taskdto.TaskError, retryTimes int) bool {
	if taskErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
