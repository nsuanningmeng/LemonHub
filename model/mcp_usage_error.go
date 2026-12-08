package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrMCPLogLookup = errors.New("invalid MCP error log lookup")

const mcpErrorContentLimit = 2048

type MCPErrorAttempt struct {
	ID              int    `json:"id,omitempty"`
	RequestID       string `json:"request_id"`
	CreatedAt       int64  `json:"created_at"`
	ChannelID       int    `json:"channel_id"`
	IsRetry         bool   `json:"is_retry"`
	Status          int    `json:"status_code,omitempty"`
	ErrorType       string `json:"error_type,omitempty"`
	ErrorCode       string `json:"error_code,omitempty"`
	Message         string `json:"message"`
	OriginalMessage string `json:"original_message,omitempty"`
}

type MCPErrorAttempts struct {
	Attempts []MCPErrorAttempt `json:"attempts"`
	HasMore  bool              `json:"has_more"`
}

func ValidMCPLogRequestID(id string) bool {
	return id != "" && len(id) <= 64 && utf8.ValidString(id) && strings.IndexFunc(id, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}

func matchMCPLogRequestID(query *gorm.DB, id string) *gorm.DB {
	query = query.Where("request_id = ?", id)
	if common.UsingLogDatabase(common.DatabaseTypeMySQL) {
		// The indexed predicate narrows candidates, the binary comparison
		// preserves exact case under a case-insensitive site collation.
		query = query.Where("BINARY request_id = BINARY ?", id)
	}
	return query
}

func (filter MCPUsageFilter) ErrorDetails(ctx context.Context, logID int) (*MCPErrorAttempts, error) {
	clickhouse := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	query := LOG_DB.WithContext(ctx).Model(&Log{}).Where("type = ?", LogTypeError)
	if filter.SiteScope != SiteScopeAll {
		query = query.Where("site_id = ?", filter.SiteScope)
	}
	switch {
	case logID > 0:
		if clickhouse || filter.RequestID != "" || filter.Start != 0 || filter.End != 0 || filter.ChannelID != 0 {
			return nil, ErrMCPLogLookup
		}
		query = query.Where("id = ?", logID)
	case logID == 0 && ValidMCPLogRequestID(filter.RequestID) && filter.Start > 0 && filter.End >= filter.Start && filter.End-filter.Start <= 31*86400:
		query = matchMCPLogRequestID(query, filter.RequestID).Where("created_at >= ? AND created_at <= ?", filter.Start, filter.End)
		if filter.ChannelID > 0 {
			query = query.Where("channel_id = ?", filter.ChannelID)
		}
	default:
		return nil, ErrMCPLogLookup
	}
	sqlite := common.UsingLogDatabase(common.DatabaseTypeSQLite)
	content, other := "content", "other"
	if sqlite {
		// TEXT SUBSTR truncates legacy SQLite values at the first NUL.
		content, other = "CAST(content AS BLOB)", "CAST(other AS BLOB)"
	}
	columns := "created_at, channel_id, is_retry, " + mcpListTextColumn("request_id", sqlite) +
		fmt.Sprintf(", SUBSTR(%s,1,%d) AS content, SUBSTR(%s,1,8193) AS other", content, mcpErrorContentLimit+1, other)
	order := "created_at DESC, is_retry ASC, channel_id ASC"
	if !clickhouse {
		// ClickHouse's dashboard IDs are display positions, not stable keys.
		columns = "id, " + columns
		order += ", id DESC"
	}
	var rows []Log
	const maxAttempts = 10
	if err := query.Select(columns).Order(order).Limit(maxAttempts + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	page := &MCPErrorAttempts{Attempts: []MCPErrorAttempt{}, HasMore: len(rows) > maxAttempts}
	for _, row := range rows[:min(len(rows), maxAttempts)] {
		if len(row.RequestId) > 1024 {
			return nil, ErrMCPListTextTooLarge
		}
		attempt := MCPErrorAttempt{ID: row.Id, RequestID: row.RequestId, CreatedAt: row.CreatedAt, ChannelID: row.ChannelId, IsRetry: row.IsRetry}
		attempt.diagnose(row.Content, row.Other)
		page.Attempts = append(page.Attempts, attempt)
	}
	return page, nil
}

var (
	mcpNumericErrorCode = regexp.MustCompile(`^[0-9]{1,6}$`)
	mcpLoggedHTTPStatus = regexp.MustCompile(`^status_code=([1-5][0-9]{2})(?:,\s*|$)`)
	mcpContextLimit     = regexp.MustCompile(`(?i)maximum context length (?:is|of) ([0-9]{1,10}) tokens\b`)
	mcpContextRequested = regexp.MustCompile(`(?i)(?:you requested|resulted in) ([0-9]{1,10}) tokens\b`)
	mcpTokenComparison  = regexp.MustCompile(`(?i)prompt is too long:\s*([0-9]{1,10}) tokens\s*>\s*([0-9]{1,10}) maximum\b`)
	mcpParamFault       = regexp.MustCompile(`(?i)\b(unsupported parameter|unknown parameter|missing required parameter|invalid value for|invalid type for|unsupported value)\s*:?\s*['"]?([a-z][a-z0-9_]{0,40})(?:['"]|[ :,]|\.(?:\s|$)|$)`)
	mcpParamRange       = regexp.MustCompile(`(?i)\b(?:must|should) be between (-?[0-9]{1,8}(?:\.[0-9]{1,6})?) and (-?[0-9]{1,8}(?:\.[0-9]{1,6})?)\b`)
	mcpOnlyDefault      = regexp.MustCompile(`(?i)\bonly the default \((-?[0-9]{1,8}(?:\.[0-9]{1,6})?)\) value is supported\b`)
	mcpRateBudget       = regexp.MustCompile(`(?i)\bon (tokens|requests) per min \((?:tpm|rpm)\):\s*limit ([0-9]{1,10}),\s*used ([0-9]{1,10}),\s*requested ([0-9]{1,10})\b`)
	mcpRetryDelay       = regexp.MustCompile(`(?i)\b(?:retry after|try again in)\s+([0-9]{1,6}(?:\.[0-9]{1,3})?)\s*(milliseconds?|ms|seconds?|s|minutes?|m)\b`)
)

// Only complete, bounded diagnostic templates can be sent verbatim. Free-text
// errors may quote a user's input even when they contain no recognizable secret.
const (
	mcpDiagnosticParameter = `(?:temperature|top_p|top_k|max_tokens|max_completion_tokens|max_output_tokens|model|messages|tools|tool_choice|response_format|stream|stream_options|reasoning_effort|frequency_penalty|presence_penalty|logprobs|stop|seed|n|input)`
	mcpDiagnosticNumber    = `-?[0-9]{1,8}(?:\.[0-9]{1,6})?`
	mcpTokenCount          = `[0-9]{1,10}`
	mcpRetryInterval       = `[0-9]{1,6}(?:\.[0-9]{1,3})? ?(?:milliseconds?|ms|seconds?|s|minutes?|m)`
)

var (
	mcpLoggedHTTPMessage          = regexp.MustCompile(`^bad response status code [1-5][0-9]{2}, message: `)
	mcpProviderDiagnosticPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^prompt is too long: ` + mcpTokenCount + ` tokens > ` + mcpTokenCount + ` maximum\.?$`),
		regexp.MustCompile(`(?i)^(?:this model's |the model's )?maximum context length (?:is|of) ` + mcpTokenCount + ` tokens(?:[.,] however,? you requested ` + mcpTokenCount + ` tokens(?: \(` + mcpTokenCount + ` in the messages, ` + mcpTokenCount + ` in the completion\))?)?(?:\. please reduce (?:the length of the messages|your prompt; or completion length))?\.?$`),
		regexp.MustCompile(`(?i)^(?:unsupported parameter|unknown parameter|missing required parameter): ['"]` + mcpDiagnosticParameter + `['"](?: is not supported with this model)?\.?$`),
		regexp.MustCompile(`(?i)^invalid value for ['"]` + mcpDiagnosticParameter + `['"]: (?:must|should) be between ` + mcpDiagnosticNumber + ` and ` + mcpDiagnosticNumber + `\.?$`),
		regexp.MustCompile(`(?i)^unsupported value: ['"]` + mcpDiagnosticParameter + `['"] does not support ` + mcpDiagnosticNumber + ` with this model\. only the default \(` + mcpDiagnosticNumber + `\) value is supported\.?$`),
		regexp.MustCompile(`(?i)^(?:please try again in|retry after) ` + mcpRetryInterval + `\.?$`),
		regexp.MustCompile(`(?i)^rate limit reached on (?:tokens per min \(tpm\)|requests per min \(rpm\)): limit ` + mcpTokenCount + `, used ` + mcpTokenCount + `, requested ` + mcpTokenCount + `(?:\. please try again in ` + mcpRetryInterval + `)?\.?$`),
	}
)

func mcpOriginalErrorMessage(content string, status int) string {
	content = strings.Trim(content, " ")
	if prefix := mcpLoggedHTTPMessage.FindStringIndex(content); prefix != nil {
		// Only RelayErrorHandler's explicit message-then-body form identifies
		// where the diagnostic ends. Never interpret the body as the message.
		var hasBody bool
		content, _, hasBody = strings.Cut(content[prefix[1]:], ", body: ")
		if !hasBody {
			return ""
		}
	}
	if strings.HasPrefix(content, "{") {
		var envelope map[string]json.RawMessage
		if common.UnmarshalUniqueObject(common.StringToByteSlice(content), &envelope) != nil {
			return ""
		}
		var raw json.RawMessage
		for _, field := range []string{"error", "message", "msg", "err", "error_msg", "detail"} {
			if candidate, ok := envelope[field]; ok {
				if raw != nil {
					return ""
				}
				raw = candidate
			}
		}
		if common.GetJsonType(raw) == "object" {
			var upstream struct {
				Message string `json:"message"`
			}
			if common.Unmarshal(raw, &upstream) != nil {
				return ""
			}
			content = upstream.Message
		} else if common.GetJsonType(raw) != "string" || common.Unmarshal(raw, &content) != nil {
			return ""
		}
	}
	phrase := strings.TrimSuffix(strings.ToLower(content), ".")
	if status >= 400 && phrase == strings.ToLower(http.StatusText(status)) && phrase != "" {
		return content
	}
	switch phrase {
	case "invalid api key", "invalid x-api-key", "invalid authentication credentials", "unauthorized",
		"permission denied", "access denied", "account requires verification", "account has been deactivated",
		"no available oauth accounts in pool", "insufficient quota", "insufficient credits", "insufficient balance",
		"you exceeded your current quota, please check your plan and billing details",
		"your credit balance is too low to access the anthropic api. please go to plans & billing to upgrade or purchase credits",
		"rate limit exceeded", "too many requests", "resource exhausted", "overloaded", "upstream request timeout",
		"the upstream service is temporarily unavailable", "the model is overloaded. please try again later",
		"connection refused", "connection reset by peer", "context deadline exceeded", "tls handshake timeout",
		"组织已停用，联系客服恢复计费。", "额度不足", "余额不足", "没有可用渠道":
		return content
	}
	for _, pattern := range mcpProviderDiagnosticPatterns {
		if pattern.MatchString(content) {
			return content
		}
	}
	return ""
}

// These are protocol and gateway codes whose meanings we can disclose. Error
// codes from providers can themselves contain tokens, private labels or prose.
var mcpErrorMessages = map[string]string{
	"context_length_exceeded":         "The request exceeds the model context window.",
	"invalid_request":                 "The gateway rejected the request parameters.",
	"invalid_request_error":           "The provider rejected the request parameters.",
	"unsupported_value":               "The provider does not support the requested parameter value.",
	"unsupported_parameter":           "The provider does not support the requested parameter.",
	"invalid_api_key":                 "The upstream credential was rejected.",
	"authentication_error":            "The upstream could not authenticate the channel.",
	"channel:invalid_key":             "The channel credential is invalid.",
	"channel:no_available_key":        "The channel has no available credential.",
	"channel:header_override_invalid": "The channel header override is invalid.",
	"channel:param_override_invalid":  "The channel parameter override is invalid.",
	"channel:model_mapped_error":      "The channel model mapping failed.",
	"channel:response_time_exceeded":  "The channel exceeded its response-time limit.",
	"get_channel_failed":              "The gateway could not select a channel.",
	"model_not_found":                 "The requested model could not be found.",
	"model_price_error":               "The gateway could not resolve pricing for the model.",
	"insufficient_quota":              "The upstream reported insufficient quota.",
	"insufficient_user_quota":         "The user's available quota is insufficient.",
	"rate_limit_exceeded":             "The upstream rate limit was exceeded.",
	"rate_limit_error":                "The upstream rate limit was exceeded.",
	"too_many_requests":               "The upstream rate limit was exceeded.",
	"overloaded_error":                "The upstream service is overloaded.",
	"server_is_overloaded":            "The upstream service is overloaded.",
	"permission_error":                "The upstream denied permission for the operation.",
	"permission_denied":               "The upstream denied permission for the operation.",
	"access_denied":                   "Access to the operation was denied.",
	"bad_request_body":                "The gateway could not decode the request body.",
	"convert_request_failed":          "The gateway failed to convert the request to the upstream format.",
	"read_request_body_failed":        "The gateway failed to read the request body.",
	"read_response_body_failed":       "The gateway failed to read the upstream response body.",
	"bad_response_status_code":        "The upstream returned an unexpected HTTP status.",
	"bad_response_body":               "The response body did not match the expected format.",
	"bad_response":                    "The upstream returned an invalid response.",
	"empty_response":                  "The upstream returned an empty response.",
	"resource_exhausted":              "The upstream resource quota was exhausted.",
	"invalid_argument":                "An upstream request argument failed validation.",
	"deadline_exceeded":               "The deadline for the upstream operation expired.",
	"unavailable":                     "The upstream service was unavailable.",
	"request_too_large":               "The upstream request exceeded its size limit.",
	"prompt_blocked":                  "The input was blocked by a content policy.",
	"content_policy_violation":        "The input was blocked by a content policy.",
	"sensitive_words_detected":        "The input matched the gateway's configured content filter.",
	"do_request_failed":               "The gateway failed to send the upstream request.",
	"count_token_failed":              "The gateway failed to count input tokens.",
}

// Keep the structured diagnostic summary separate from the recorded message.
func (a *MCPErrorAttempt) diagnose(content, other string) {
	var meta struct {
		Status int             `json:"status_code"`
		Type   string          `json:"error_type"`
		Code   json.RawMessage `json:"error_code"`
	}
	metadataValid := other == "" || (len(other) <= 8192 && common.GetJsonType(common.StringToByteSlice(other)) == "object" && common.UnmarshalJsonStr(other, &meta) == nil)
	if metadataValid {
		if meta.Status >= 100 && meta.Status <= 599 {
			a.Status = meta.Status
		}
		switch meta.Type {
		case "new_api_error", "openai_error", "claude_error", "midjourney_error", "gemini_error", "rerank_error", "upstream_error", "downstream_cancelled":
			a.ErrorType = meta.Type
		}
		code := common.JsonRawMessageToString(meta.Code)
		if _, known := mcpErrorMessages[strings.ToLower(code)]; known || mcpNumericErrorCode.MatchString(code) {
			a.ErrorCode = code
		}
	}
	truncated := len(content) > mcpErrorContentLimit
	if truncated {
		end := mcpErrorContentLimit
		for end > 0 && !utf8.RuneStart(content[end]) {
			end--
		}
		content = content[:end]
	}
	if status := mcpLoggedHTTPStatus.FindStringSubmatch(content); status != nil {
		if a.Status == 0 {
			a.Status, _ = strconv.Atoi(status[1])
		}
		content = content[len(status[0]):]
	}
	if !truncated && metadataValid && utf8.ValidString(content) {
		original := mcpOriginalErrorMessage(content, a.Status)
		if original != "" {
			// Older logs can have incomplete or ambiguous override metadata.
			// Keep their summary, but never present masked text as upstream text.
			var fields map[string]json.RawMessage
			if decodeErrorLogMetadata(other, &fields) {
				override, valid := logUserErrorOverride(fields["admin_info"])
				if valid && original != override && strings.TrimSpace(content) != override {
					a.OriginalMessage = original
				}
			}
		}
	}
	if end := strings.IndexAny(content, "\r\n\x00{<"); end >= 0 {
		content = content[:end]
	}
	lower := strings.ToLower(content)
	for _, marker := range []string{", body:", "response body:", "request body:", "headers:", "authorization:", "cookie:"} {
		if i := strings.Index(lower, marker); i >= 0 {
			lower = lower[:i]
		}
	}
	if m := mcpTokenComparison.FindStringSubmatch(lower); m != nil {
		a.Message = fmt.Sprintf("The prompt used %s tokens, exceeding the limit of %s tokens.", m[1], m[2])
		return
	}
	if m := mcpContextLimit.FindStringSubmatch(lower); m != nil {
		a.Message = fmt.Sprintf("The model's maximum context length is %s tokens.", m[1])
		if requested := mcpContextRequested.FindStringSubmatch(lower); requested != nil {
			a.Message += fmt.Sprintf(" The request used %s tokens.", requested[1])
		}
		return
	}
	if m := mcpParamFault.FindStringSubmatch(lower); m != nil {
		switch m[2] {
		case "temperature", "top_p", "top_k", "max_tokens", "max_completion_tokens", "max_output_tokens", "model", "messages", "tools", "tool_choice", "response_format", "stream", "stream_options", "reasoning_effort", "frequency_penalty", "presence_penalty", "logprobs", "stop", "seed", "n", "input":
			a.Message = fmt.Sprintf("%s: %s.", m[1], m[2])
			if bound := mcpParamRange.FindStringSubmatch(lower); bound != nil {
				a.Message += fmt.Sprintf(" Allowed range: %s to %s.", bound[1], bound[2])
			} else if bound := mcpOnlyDefault.FindStringSubmatch(lower); bound != nil {
				a.Message += fmt.Sprintf(" Only the default value %s is supported.", bound[1])
			}
			return
		}
	}
	if a.Status == 429 || a.Status == 503 {
		if budget := mcpRateBudget.FindStringSubmatch(lower); a.Status == 429 && budget != nil {
			a.Message = fmt.Sprintf("The limit was %s %s per minute, with %s already used and %s requested.", budget[2], budget[1], budget[3], budget[4])
		}
		if delay := mcpRetryDelay.FindStringSubmatch(lower); delay != nil {
			a.Message = strings.TrimSpace(a.Message + fmt.Sprintf(" The service requested a retry after %s %s.", delay[1], delay[2]))
		}
		if a.Message != "" {
			return
		}
	}
	switch {
	case a.ErrorType == "downstream_cancelled":
		a.Message = "The client cancelled the request."
	case strings.Contains(lower, "tls handshake timeout"):
		a.Message = "The upstream TLS handshake timed out."
	case strings.Contains(lower, "certificate signed by unknown authority"):
		a.Message = "The upstream TLS certificate issuer was not trusted."
	case strings.Contains(lower, "no such host"):
		a.Message = "DNS resolution for the upstream host failed."
	case strings.Contains(lower, "connection refused"):
		a.Message = "The upstream TCP connection was refused."
	case strings.Contains(lower, "connection reset by peer"):
		a.Message = "The remote peer reset the connection."
	case strings.Contains(lower, "context deadline exceeded"), strings.Contains(lower, "i/o timeout"):
		a.Message = "The operation exceeded its deadline."
	case mcpErrorMessages[strings.ToLower(a.ErrorCode)] != "":
		a.Message = mcpErrorMessages[strings.ToLower(a.ErrorCode)]
	case a.ErrorCode != "":
		a.Message = "The recorded provider error code is " + a.ErrorCode + "."
	case http.StatusText(a.Status) != "":
		a.Message = fmt.Sprintf("HTTP %d (%s). Further diagnostic text is unavailable.", a.Status, http.StatusText(a.Status))
	default:
		a.Message = "No safely identifiable error cause was recorded."
	}
}
