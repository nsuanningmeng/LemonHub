package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

// ErrorOverrideTextForChannel resolves the fixed user-facing error text for
// the current scope: the channel's own configuration wins, otherwise the
// site-wide global override applies. Callers use this DIRECTLY only for
// channel-ROUTING errors (无可用渠道/获取渠道失败等), which always reveal the
// channel architecture; channel-origin errors must go through
// ErrorOverrideForChannelError so only leak-class messages get masked.
func ErrorOverrideTextForChannel(setting dto.ChannelSettings) (string, bool) {
	if text, ok := setting.ErrorOverrideText(); ok {
		return text, true
	}
	return operation_setting.GlobalErrorOverrideText()
}

// ChannelErrorOverrideText resolves the routing-error override text from the
// channel currently bound to this request context, falling back to the global
// override. It therefore also yields the global text on channel-routing
// failures where no channel could be bound at all (e.g. 无可用渠道).
func ChannelErrorOverrideText(c *gin.Context) (string, bool) {
	setting, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	return ErrorOverrideTextForChannel(setting)
}

// ErrorOverrideMatchesLeakKeyword reports whether an error text reveals
// channel/pool internals per the configured leak keywords (case-insensitive).
func ErrorOverrideMatchesLeakKeyword(text string) bool {
	if text == "" {
		return false
	}
	matched, _ := AcSearch(strings.ToLower(text), operation_setting.ErrorOverrideKeywords, true)
	return matched
}

// ErrorOverrideForChannelError gates channel-origin errors: only messages
// that reveal channel/pool internals (leak keywords) are masked. Other
// upstream errors (content policy, context length, ...) stay visible because
// they are actionable for the user.
func ErrorOverrideForChannelError(setting dto.ChannelSettings, originalText string) (string, bool) {
	text, ok := ErrorOverrideTextForChannel(setting)
	if !ok {
		return "", false
	}
	if !ErrorOverrideMatchesLeakKeyword(originalText) {
		return "", false
	}
	return text, true
}

// ChannelErrorOverrideForError is the request-context variant of
// ErrorOverrideForChannelError.
func ChannelErrorOverrideForError(c *gin.Context, originalText string) (string, bool) {
	setting, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	return ErrorOverrideForChannelError(setting, originalText)
}

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: desc,
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *taskdto.MidjourneyResponseWithStatusCode {
	return &taskdto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := common.PublicErrorMessage(err)
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(fmt.Sprintf("error: %s", text))
			text = "请求上游地址失败"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

// ReadUpstreamErrorBody bounds the error envelope separately from generated
// content. A broken upstream can keep an HTTP error open indefinitely even
// after sending its headers. Never classify a partial envelope as a retry.
func ReadUpstreamErrorBody(resp *http.Response) ([]byte, error) {
	const maxErrorBytes = 1 << 20
	body := resp.Body
	closeBody := sync.OnceFunc(func() { _ = body.Close() })
	defer closeBody()
	if resp.ContentLength > maxErrorBytes {
		return nil, errors.New("upstream error body too large")
	}
	timer := time.AfterFunc(15*time.Second, closeBody)
	data, err := io.ReadAll(io.LimitReader(body, maxErrorBytes+1))
	if !timer.Stop() {
		return nil, context.DeadlineExceeded
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxErrorBytes {
		return nil, errors.New("upstream error body too large")
	}
	return data, nil
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	responseBody, err := ReadUpstreamErrorBody(resp)
	if err != nil {
		newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		return
	}
	var errResponse dto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	err = common.Unmarshal(responseBody, &errResponse)
	if err != nil {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, fmt.Sprintf("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	message := errResponse.ToMessage()
	if message == "" {
		// The body parsed as JSON but carried no usable error message; log the
		// raw body so the upstream failure remains diagnosable.
		logger.LogError(ctx, fmt.Sprintf("bad response status code %d with empty error message, body: %s", resp.StatusCode, responseBodyPreview))
	}
	newApiErr = types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		newApiErr.StatusCode = intCode
	}
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(v)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *taskdto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

func TaskErrorWrapper(err error, code string, statusCode int) *taskdto.TaskError {
	text := common.PublicErrorMessage(err)
	lowerText := strings.ToLower(text)
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		text = common.MaskSensitiveInfo(text)
	}
	//避免暴露内部错误
	taskError := &taskdto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
// 计费预扣费失败是本站错误：必须标记 LocalError，否则会被当作渠道错误处理
// （误入渠道错误日志/自动禁用评估、被统一错误信息掩盖、以及无意义的重试）。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *taskdto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &taskdto.TaskError{
		Code:       common.PublicErrorText(string(apiErr.GetErrorCode())),
		Message:    common.PublicErrorMessage(apiErr.Err),
		StatusCode: apiErr.StatusCode,
		Error:      apiErr.Err,
		LocalError: true,
	}
}
