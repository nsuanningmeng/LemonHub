package channel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskgate"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/semaphore"
)

// Keep cold waiters separate from requests already using emulation. A
// validated native or repair request needs neither reservation.
const (
	toolWorkBytes   = 64 << 20
	toolDecodeBytes = 16 << 20
)

var toolWork = semaphore.NewWeighted(toolWorkBytes)
var toolWaiting = semaphore.NewWeighted(toolWorkBytes)
var toolDecoding = semaphore.NewWeighted(toolDecodeBytes)

func (p toolProbe) resolve(c *gin.Context, ctx context.Context, key string, weight int64, promptOnly bool) (service.ToolStrategy, error) {
	// When a client supplies a short deadline leave most of it available
	// for the real completion. Do not apply this limit to the forwarded call.
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/3)
		defer cancel()
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if !promptOnly {
		strategy, hit, err := service.CachedToolStrategy(ctx, key, weight, p.backgroundDetector)
		if err != nil || hit {
			return strategy, err
		}
	}
	if !toolWaiting.TryAcquire(weight) {
		return service.ToolUnknown, service.ErrToolProbeBusy
	}
	defer toolWaiting.Release(weight)
	defer riskgate.ExcludeToolProbeWait(c, time.Now())
	return service.ResolveBackgroundToolStrategy(ctx, key, func() func(context.Context) service.ToolStrategy {
		return p.detachedDetector(promptOnly)
	})
}

func toolCapacityError() *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("tool compatibility is busy, please retry later"), types.ErrorCodeDoRequestFailed,
		http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
}

// Some providers reuse standard request DTOs but have proprietary reply
// formats. Only adapt routes whose native response handlers support tools.
func supportsToolCompatibility(info *relaycommon.RelayInfo, defaults http.Header, resolved map[string]string) bool {
	if info.IsChannelTest && !info.ChannelSetting.ToolCallCompatibilityEnabled || info.ChannelSetting.PassThroughBodyEnabled ||
		info.NativeToolFormat == "" && info.RelayFormat == types.RelayFormatOpenAI && info.RelayMode != relayconstant.RelayModeChatCompletions {
		return false
	}
	// DashScope selects provider tools through a header outside the Chat body.
	if info.ApiType == constant.APITypeAli && (defaults.Get("X-DashScope-Plugin") != "" || resolved["x-dashscope-plugin"] != "") {
		return false
	}
	if info.NativeToolFormat != "" {
		if info.RelayMode == relayconstant.RelayModeResponsesCompact {
			return false
		}
		switch info.ApiType {
		case constant.APITypeAdvancedCustom, constant.APITypeNewAPI, constant.APITypeSub2API:
			return true
		case constant.APITypeAli, constant.APITypeDeepSeek, constant.APITypeMoonshot, constant.APITypeVolcEngine, constant.APITypeZhipuV4:
			return info.NativeToolFormat == types.RelayFormatClaude || info.NativeToolFormat == types.RelayFormatOpenAIResponses
		case constant.APITypeAnthropic, constant.APITypeMiniMax:
			return info.NativeToolFormat == types.RelayFormatClaude
		case constant.APITypeGemini, constant.APITypeVertexAi:
			return info.NativeToolFormat == types.RelayFormatGemini
		case constant.APITypeOpenAI, constant.APITypeOpenRouter, constant.APITypeCloudflare, constant.APITypeXai:
			return info.NativeToolFormat == types.RelayFormatOpenAIResponses
		}
		return false
	}
	switch info.ApiType {
	case constant.APITypeOpenAI, constant.APITypeOpenRouter, constant.APITypeXinference,
		constant.APITypeAdvancedCustom, constant.APITypeNewAPI, constant.APITypeSub2API,
		constant.APITypeAli, constant.APITypeBaiduV2, constant.APITypeDeepSeek,
		constant.APITypeMiniMax, constant.APITypeMoonshot, constant.APITypeMistral,
		constant.APITypeSiliconFlow, constant.APITypeSubmodel, constant.APITypeVertexAi,
		constant.APITypeVolcEngine, constant.APITypeZhipuV4:
		return true
	}
	return false
}

// Dynamic routing headers disable probing, learning and emulation. Native
// tool authorization is still enforced against the actual request.
func stableToolRoute(info *relaycommon.RelayInfo, client, upstream *http.Request, resolved map[string]string) bool {
	// An adapter may forward query parameters or version headers without
	// going through the channel's configured header overrides.
	if client.URL.RawQuery != "" && upstream.URL.RawQuery != "" {
		if len(client.URL.RawQuery) > 8192 || len(upstream.URL.RawQuery) > 8192 {
			return false
		}
		query, err := url.ParseQuery(client.URL.RawQuery)
		if err != nil {
			return false
		}
		target, err := url.ParseQuery(upstream.URL.RawQuery)
		if err != nil {
			return false
		}
		for key := range query {
			if !target.Has(key) || key == "alt" && info.NativeToolFormat == types.RelayFormatGemini && target.Get(key) == "sse" ||
				key == "beta" && info.NativeToolFormat == types.RelayFormatClaude && target.Get(key) == "true" ||
				key == "api-version" && info.ChannelType == constant.ChannelTypeAzure {
				continue
			}
			return false
		}
	}
	defaults := upstream.Header
	if client.Header.Get("Anthropic-Beta") != "" && (defaults.Get("Anthropic-Beta") != "" || resolved["anthropic-beta"] != "") {
		return false
	}
	if version := client.Header.Get("Anthropic-Version"); version != "" && version != "2023-06-01" &&
		(defaults.Get("Anthropic-Version") == version || resolved["anthropic-version"] == version) {
		return false
	}
	if len(info.HeadersOverride) > 0 || info.UseRuntimeHeadersOverride {
		static := relaycommon.GetEffectiveHeaderOverride(&relaycommon.RelayInfo{ChannelMeta: info.ChannelMeta})
		if info.UseRuntimeHeadersOverride && !maps.Equal(static, relaycommon.GetEffectiveHeaderOverride(info)) {
			return false
		}
		for _, value := range static {
			if s, ok := value.(string); ok && strings.HasPrefix(s, clientHeaderPlaceholderPrefix) {
				return false
			}
		}
		// Wildcards and regexes can forward provider-specific tenant or
		// deployment headers. Only share evidence for known transport and
		// tracing fields or values already set by the adaptor.
		for name, value := range resolved {
			if _, configured := static[name]; configured || defaults.Get(name) == value {
				continue
			}
			switch name {
			case "accept", "content-type", "user-agent", "idempotency-key", "x-request-id", "traceparent", "tracestate":
				continue
			}
			return false
		}
	}
	return true
}

// Channel checks and user traffic must agree on the final upstream identity.
// Only the current model, selected key and stream mode can share evidence.
func upstreamToolProbe(a Adaptor, c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, chat *dto.GeneralOpenAIRequest) (toolProbe, string, error) {
	probeURL := *req.URL
	var routeAuth *dto.AdvancedCustomRouteAuth
	// A client's arbitrary query must neither leak into synthetic traffic
	// nor create unbounded new probe keys. These routes build their own URL.
	switch info.ChannelType {
	case constant.ChannelTypeAzure:
		if version := c.Query("api-version"); version != "" && version != c.GetString("api_version") && version != constant.AzureDefaultAPIVersion {
			// A caller-selected deployment version is outside this channel's
			// stable configuration and must not create a new billable probe.
			return toolProbe{}, "", nil
		}
	case constant.ChannelTypeAdvancedCustom:
		if config := info.ChannelOtherSettings.AdvancedCustom; config != nil {
			route, _ := config.MatchPathForModel(c.Request.URL.Path, info.OriginModelName)
			routeAuth = route.Auth
		}
	case constant.ChannelTypeCustom, constant.ChannelTypeVertexAi:
	default:
		probeURL.RawQuery, probeURL.ForceQuery = "", false
		if info.NativeToolFormat == types.RelayFormatGemini && info.IsStream {
			probeURL.RawQuery = "alt=sse"
		}
		if info.NativeToolFormat == types.RelayFormatClaude && req.URL.Query().Get("beta") == "true" {
			probeURL.RawQuery = "beta=true"
		}
	}
	model := chat.Model
	if model == "" {
		model = info.UpstreamModelName
	}
	probe := toolProbe{format: info.NativeToolFormat, adaptor: a, info: info, url: probeURL.String(), model: model, stream: chat.Stream != nil && *chat.Stream}
	// Preserve existing Chat cache keys. A shared URL can serve multiple
	// native protocols, each with its own capabilities.
	identityFields := []any{info.ChannelId, info.ChannelType, info.ChannelCreateTime, probe.url, model, probe.stream, info.ApiKey, routeAuth,
		info.HeadersOverride, info.ParamOverride, info.ChannelSetting.SystemPrompt, info.Organization}
	if probe.format != "" {
		identityFields = append(identityFields, probe.format)
	}
	identity, err := common.Marshal(identityFields)
	if err != nil {
		return toolProbe{}, "", err
	}
	key := fmt.Sprintf("%x", sha256.Sum256(identity))
	probe.target = probe.route(key)
	return probe, key, nil
}

func doToolRequest(a Adaptor, c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, stableRoute bool) (*http.Response, error) {
	// For native protocols the contract was extracted after overrides.
	// Chat reuses the converted DTO unless overrides changed the wire body.
	original := info.ToolChatRequest
	info.ToolChatRequest = nil
	if req.GetBody == nil || req.ContentLength <= 0 || info.IsChannelTest && !stableRoute {
		return doRequest(c, req, info)
	}
	if info.IsChannelTest {
		return doChannelToolCheck(a, c, info, req, original)
	}
	chat := *original
	weight := min(max(req.ContentLength, 64<<10), toolWorkBytes)
	if info.NativeToolFormat == "" && len(info.ParamOverride) != 0 {
		reader, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		// Limit simultaneous full decodes independently of slow probes and
		// prompt generations, and release before any network I/O.
		decodeWeight := min(weight, toolDecodeBytes)
		if !toolDecoding.TryAcquire(decodeWeight) {
			reader.Close()
			return nil, toolCapacityError()
		}
		chat = dto.GeneralOpenAIRequest{}
		err = common.DecodeJson(reader, &chat)
		toolDecoding.Release(decodeWeight)
		reader.Close()
		if err != nil {
			return doRequest(c, req, info)
		}
	}
	if info.NativeToolFormat == "" && (len(chat.Messages) == 0 || !relaycommon.ChatAllowsToolCompatibility(&chat)) {
		return doRequest(c, req, info)
	}
	if info.ApiType == constant.APITypeMistral || info.ApiType == constant.APITypeZhipuV4 {
		// Both converters omit parallel_tool_calls. Restore the constraint
		// only on the compatibility copy. Mistral's "any" forces a call.
		if info.ApiType == constant.APITypeMistral && chat.ToolChoice == "any" {
			chat.ToolChoice = "required"
		}
		if original, ok := info.Request.(*dto.GeneralOpenAIRequest); ok && chat.ParallelTooCalls == nil {
			chat.ParallelTooCalls = original.ParallelTooCalls
		}
	}
	policy, err := toolcompat.NewPolicy(&chat)
	if err != nil {
		return nil, err
	}
	// Keep response limits even on inconclusive probes and history-only
	// turns. An unverified provider must still honor mandatory calls, but
	// never interpret ordinary text as a call without a validated strategy.
	native := *policy
	native.NativeOnly = true
	info.ToolCompatibility = &native
	if !info.ChannelSetting.ToolCallCompatibilityEnabled || !stableRoute {
		// No strategy lookup, probe, learning, text repair or request mutation.
		return sendToolGeneration(c, req, info, nil)
	}
	if len(policy.Allowed) == 0 && (len(chat.Tools) > 0 || info.EmulatedToolHistory || slices.ContainsFunc(chat.Messages, func(message dto.Message) bool {
		return message.Role == "tool" && strings.HasPrefix(message.ToolCallId, toolcompat.EmulatedCallIDPrefix)
	})) {
		// Explicitly disabled calls must also work on a cold text-only
		// channel. Remove declarations and translate any previous results.
		info.ToolCompatibility = policy
		return doPromptToolRequest(c, info, req, &chat, policy, nil)
	}

	probe, key, err := upstreamToolProbe(a, c, info, req, &chat)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return sendToolGeneration(c, req, info, nil)
	}
	ctx := req.Context()
	lookupCtx, cancelLookup := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancelLookup()
	strategy := service.ToolUnknown
	// Short synthetic challenges never verify long requests. Prefer an
	// observed segment and otherwise inherit the ordinary route's strategy.
	target := probe.target
	// Token accounting may be disabled, and Gemini prompt metadata does
	// not include all instructions and tools. Reuse the bounded DTO meter
	// for segmentation only; never replace the estimate used for billing.
	contextTokens := info.GetEstimatePromptTokens()
	if contextTokens == 0 || req.ContentLength >= 8192 {
		contextTokens = max(contextTokens, service.EstimateToolContextTokens(info.Request, probe.model, info.ChannelSetting))
	}
	for _, floor := range []int{8192, 32768, 131072} {
		if contextTokens >= floor {
			target.ContextFloor = floor
		}
	}
	if target.ContextFloor > 0 {
		target.CacheKey = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d", key, target.ContextFloor))))
		strategy, _, _ = service.CachedToolStrategy(lookupCtx, target.CacheKey, weight, nil)
	}
	if strategy == service.ToolUnknown {
		if len(policy.Allowed) == 0 || target.ContextFloor > 0 {
			// Never spend money probing history-only turns or reuse short
			// synthetic replies as evidence for an individual long segment.
			strategy, _, err = service.CachedToolStrategy(lookupCtx, key, weight, nil)
		} else {
			strategy, err = probe.resolve(c, ctx, key, weight, false)
		}
	}
	key = target.CacheKey
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !errors.Is(err, service.ErrToolProbeBusy) && !errors.Is(err, context.DeadlineExceeded) {
			logger.LogWarn(c, "tool compatibility storage unavailable")
		}
		strategy = service.ToolUnknown
	}

	// A model can support functions while rejecting just a particular
	// tool_choice or parallel_tool_calls option. Reuse the main native
	// capability unless that exact combination has failed before. Never
	// key by client-provided function names or definitions.
	var optionKey string
	locked := strategy != service.ToolUnknown && service.ToolStrategyLocked(lookupCtx, key, weight)
	if !locked && strategy != service.ToolPrompt && len(policy.Allowed) > 0 && (chat.ToolChoice != nil || chat.ParallelTooCalls != nil) {
		choice, _ := chat.ToolChoice.(string)
		if object, ok := chat.ToolChoice.(map[string]any); ok && object["type"] == "function" {
			choice = "function"
		} else if chat.ToolChoice != nil && choice == "" {
			choice = "restricted"
		}
		options, err := common.Marshal([]any{key, choice, policy.Required, chat.ParallelTooCalls})
		if err != nil {
			return nil, err
		}
		optionKey = fmt.Sprintf("%x", sha256.Sum256(options))
		if cached, _, _ := service.CachedToolStrategy(lookupCtx, optionKey, weight, nil); cached == service.ToolPrompt || cached == service.ToolRepair || cached == service.ToolNative {
			strategy, key = cached, optionKey
			target.CacheKey = optionKey
		}
	}

	trialRepair := false
	if !locked && policy.Required && (strategy == service.ToolUnknown || strategy == service.ToolNative) {
		trial := service.ForcedToolTrial(lookupCtx, key, weight)
		if trial != service.ToolUnknown && policy.ValidateTextTools(chat.Tools) != nil {
			trial = service.ToolUnknown
		}
		switch trial {
		case service.ToolPrompt:
			// This turn does not exercise native tools. Neither its success
			// nor its failure counts as another observation of native support.
			cancelLookup()
			info.ToolCompatibility = policy
			return doPromptToolRequest(c, info, req, &chat, policy, nil)
		case service.ToolRepair:
			// Keep native declarations. A second well-formed text call can
			// confirm repair on delivery, a native call breaks the streak.
			trialRepair = true
		}
	}
	cancelLookup()
	// A real failure is evidence even when the probe timed out, the
	// detector was full, or the active test reported native support.
	observe := func(active service.ToolStrategy, route model.ToolCompatibility) func(string) {
		var once sync.Once
		return func(reason string) {
			if len(policy.Allowed) == 0 || ctx.Err() != nil {
				return
			}
			if locked {
				return
			}
			once.Do(func() {
				if trialRepair && reason == "" && policy.RepairedText {
					reason = "text_call"
				}
				if reason == "options_unsupported" && optionKey != "" {
					route.CacheKey = optionKey
				}
				service.ObserveToolStrategy(route, active, reason)
			})
		}
	}
	if strategy == service.ToolRepair {
		if err := policy.ValidateTextTools(chat.Tools); err != nil {
			return nil, err
		}
	}
	var rejected *http.Response
	if strategy != service.ToolPrompt {
		info.ToolCompatibility.OnObservation = observe(strategy, target)
		var rejection toolcompat.Rejection
		resp, err := sendToolGeneration(c, req, info, &rejection)
		if err != nil || len(policy.Allowed) == 0 {
			return resp, err
		}
		if resp.StatusCode == http.StatusOK {
			if strategy == service.ToolRepair || trialRepair {
				policy.Repair = true
				policy.OnObservation = info.ToolCompatibility.OnObservation
				info.ToolCompatibility = policy
			}
			return resp, nil
		}
		// Only an explicit request-level rejection (400/422), before any
		// generation, permits a single replay with a verified prompt.
		if rejection == toolcompat.NoRejection {
			return resp, nil
		}
		reason := "unsupported"
		if rejection == toolcompat.RejectOptions {
			if optionKey == "" {
				return resp, nil
			}
			reason, key, target.CacheKey = "options_unsupported", optionKey, optionKey
		}
		info.ToolCompatibility.OnObservation(reason)
		if locked || target.ContextFloor > 0 || strategy == service.ToolUnknown || service.ToolStrategyLocked(ctx, key, weight) {
			return resp, nil
		}
		if rejection == toolcompat.RejectFunctions {
			if err := service.InvalidateToolStrategy(ctx, key, strategy); err != nil {
				return resp, nil
			}
		} else {
			// This option-specific rejection has no prior validated strategy.
			if err := service.InvalidateToolStrategy(ctx, key, service.ToolUnknown); err != nil {
				return resp, nil
			}
		}
		probe.target = target
		strategy, err = probe.resolve(c, ctx, key, weight, true)
		if err != nil || strategy != service.ToolPrompt {
			return resp, nil
		}
		rejected = resp
	}
	if len(policy.Allowed) > 0 {
		policy.OnObservation = observe(service.ToolPrompt, target)
		info.ToolCompatibility = policy
	}
	return doPromptToolRequest(c, info, req, &chat, policy, rejected)
}

func doPromptToolRequest(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, chat *dto.GeneralOpenAIRequest, policy *toolcompat.Policy, rejected *http.Response) (*http.Response, error) {
	weight := min(max(req.ContentLength, 64<<10), toolWorkBytes)
	if !toolWork.TryAcquire(weight) {
		if rejected != nil {
			return rejected, nil
		}
		return nil, toolCapacityError()
	}
	defer toolWork.Release(weight)
	if rejected != nil {
		rejected.Body.Close()
	}

	// Keep extension fields and exact numeric values added by channel
	// operations. Only replace messages and the incompatible tool options.
	reader, err := req.GetBody()
	if err != nil {
		return nil, err
	}
	// Read one copy of the original wire JSON. Decoding the whole body
	// into RawMessages and marshaling the message list separately would
	// create several extra full copies of embedded media.
	var wire strings.Builder
	wire.Grow(int(min(req.ContentLength, 128<<20)))
	_, err = io.CopyN(&wire, reader, req.ContentLength)
	reader.Close()
	if err != nil {
		return nil, err
	}
	var data []byte
	if info.NativeToolFormat != "" {
		data, err = policy.NativePrompt(info.NativeToolFormat, wire.String(), chat.Tools)
	} else {
		if err := policy.ApplyPrompt(chat); err != nil {
			return nil, err
		}
		fields := map[string]any{"messages": chat.Messages}
		gjson.Parse(wire.String()).ForEach(func(key, value gjson.Result) bool {
			switch key.Str {
			case "messages", "tools", "tool_choice", "parallel_tool_calls":
			default:
				fields[key.Str] = json.RawMessage(common.StringToByteSlice(value.Raw))
			}
			return true
		})
		data, err = common.Marshal(fields)
	}
	if err != nil {
		return nil, err
	}
	outbound, closer, err := relaycommon.NewOutboundJSONBody(data)
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	forward := req.Clone(req.Context())
	forward.Body, forward.GetBody = io.NopCloser(outbound), nil
	ApplyUpstreamBodyMetadata(forward, outbound)
	return sendToolGeneration(c, forward, info, nil)
}

// Inspect an HTTP error only once. A gateway can report an already generated
// turn as a 4xx or 5xx. Fence both the tool fallback and ordinary relay retry.
// A caller passing nil never requests a replay (native-only or prompt turn).
func sendToolGeneration(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo, rejection *toolcompat.Rejection) (*http.Response, error) {
	resp, err := doRequest(c, req, info)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < http.StatusBadRequest {
		return resp, nil
	}
	raw, readErr := service.ReadUpstreamErrorBody(resp)
	if readErr != nil || toolcompat.HasGenerationEvidence(raw) {
		return nil, info.MarkResponseFailure("abnormal_end", nil)
	}
	requestError := resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity
	if (requestError || resp.StatusCode >= http.StatusInternalServerError) && toolcompat.RequiredCallError(raw, false) {
		if policy := info.ToolCompatibility; policy != nil && policy.Required && policy.OnObservation != nil {
			policy.OnObservation("missing_required")
		}
		return nil, info.MarkResponseFailure("invalid_tool", nil)
	}
	if requestError && rejection != nil {
		*rejection = toolcompat.ClassifyRejection(resp.StatusCode, raw)
	}
	// Preserve unrelated failures for the ordinary relay error mapper.
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	return resp, nil
}
