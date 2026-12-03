package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPErrorDetailLooksUpScopedAttemptsWithoutExposingRawLogs(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Log{}))
	old, dialect := LOG_DB, common.LogDatabaseType()
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { LOG_DB = old; common.SetLogDatabaseType(dialect) })
	rows := []Log{
		{Type: LogTypeError, SiteId: 1, RequestId: "Exact-ID", CreatedAt: 50, ChannelId: 12, IsRetry: true,
			Content: "status_code=400, Invalid value for 'temperature': must be between 0 and 2, body: private-input",
			Other:   `{"error_type":"openai_error","error_code":"invalid_request_error","status_code":400,"admin_info":{"key":"private-credential"}}`},
		{Type: LogTypeError, SiteId: 1, RequestId: "Exact-ID", CreatedAt: 51, ChannelId: 21,
			Content: "status_code=429, Please try again in 2.5 seconds. Authorization: private-key"},
		{Type: LogTypeError, SiteId: 2, RequestId: "Exact-ID", CreatedAt: 50, ChannelId: 70, Content: "private-tenant"},
		{Type: LogTypeConsume, SiteId: 1, RequestId: "Exact-ID", CreatedAt: 51, ChannelId: 99, Content: "private-billing"},
		{Type: LogTypeError, SiteId: 1, CreatedAt: 5, ChannelId: 6, Content: "private-legacy", Other: strings.Repeat("a", 9000)},
	}
	require.NoError(t, db.Create(&rows).Error)
	ctx := t.Context()
	query := MCPUsageFilter{Start: 50, End: 51, SiteScope: 1, RequestID: "Exact-ID", ErrorsOnly: true}
	logs, err := query.Logs(ctx, 0, 5)
	require.NoError(t, err)
	require.Len(t, logs, 2)
	assert.Equal(t, rows[1].Id, logs[0].ID)
	query.RequestID = "exact-id"
	logs, err = query.Logs(ctx, 0, 5)
	require.NoError(t, err)
	assert.Empty(t, logs)
	query.RequestID = "Exact-ID"
	page, err := query.ErrorDetails(ctx, 0)
	require.NoError(t, err)
	require.Len(t, page.Attempts, 2)
	assert.False(t, page.HasMore)
	assert.False(t, page.Attempts[0].IsRetry)
	assert.Contains(t, page.Attempts[0].Message, "2.5 seconds")
	assert.Equal(t, 429, page.Attempts[0].Status)
	assert.True(t, page.Attempts[1].IsRetry)
	assert.Equal(t, "invalid_request_error", page.Attempts[1].ErrorCode)
	assert.Equal(t, "openai_error", page.Attempts[1].ErrorType)
	assert.Contains(t, page.Attempts[1].Message, "temperature")
	assert.Contains(t, page.Attempts[1].Message, "0 to 2")
	encoded, err := common.Marshal(page)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "private")
	assert.NotContains(t, string(encoded), "admin_info")
	query.ChannelID = 12
	page, err = query.ErrorDetails(ctx, 0)
	require.NoError(t, err)
	require.Len(t, page.Attempts, 1)
	assert.Equal(t, rows[0].Id, page.Attempts[0].ID)
	byID := MCPUsageFilter{SiteScope: 1}
	page, err = byID.ErrorDetails(ctx, rows[4].Id)
	require.NoError(t, err)
	require.Len(t, page.Attempts, 1)
	assert.Equal(t, rows[4].Id, page.Attempts[0].ID)
	assert.Equal(t, "No safely identifiable error cause was recorded.", page.Attempts[0].Message)
	for _, excluded := range []int{rows[2].Id, rows[3].Id} {
		page, err = byID.ErrorDetails(ctx, excluded)
		require.NoError(t, err)
		assert.Empty(t, page.Attempts)
	}
	_, err = byID.ErrorDetails(ctx, 0)
	require.ErrorIs(t, err, ErrMCPLogLookup)
	_, err = query.ErrorDetails(ctx, rows[0].Id)
	require.ErrorIs(t, err, ErrMCPLogLookup)
	var retries []Log
	for range 11 {
		retries = append(retries, Log{Type: LogTypeError, SiteId: 1, RequestId: "many-retries", CreatedAt: 50, IsRetry: true})
	}
	require.NoError(t, db.Create(&retries).Error)
	page, err = (MCPUsageFilter{Start: 50, End: 50, SiteScope: 1, RequestID: "many-retries"}).ErrorDetails(ctx, 0)
	require.NoError(t, err)
	require.Len(t, page.Attempts, 10)
	assert.True(t, page.HasMore)
	assert.Equal(t, retries[10].Id, page.Attempts[0].ID)
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	_, err = byID.ErrorDetails(ctx, rows[0].Id)
	require.ErrorIs(t, err, ErrMCPLogLookup)
}

func TestMCPErrorDiagnosticUsesRecordedLimitsAndRejectsPrivatePayloads(t *testing.T) {
	for _, tc := range []struct{ content, other, want string }{
		{"status_code=400, This model's maximum context length is 8192 tokens, however you requested 20000 tokens including private-prompt.", `{}`, "The model's maximum context length is 8192 tokens. The request used 20000 tokens."},
		{"prompt is too long: 5000 tokens > 4000 maximum", "", "The prompt used 5000 tokens, exceeding the limit of 4000 tokens."},
		{"Unsupported value: 'temperature' does not support private-supplied-value with this model. Only the default (1) value is supported.", `{"error_code":"unsupported_value"}`, "unsupported value: temperature. Only the default value 1 is supported."},
		{"unsupported parameter: 'messages.private_field'", "", "No safely identifiable error cause was recorded."},
		{"status_code=429, Rate limit reached for private-model in organization private-org on tokens per min (TPM): Limit 30000, Used 28000, Requested 4000. Please try again in 4 seconds.", "", "The limit was 30000 tokens per minute, with 28000 already used and 4000 requested. The service requested a retry after 4 seconds."},
		{"Post https://private.test:443/private-route?token=private: dial tcp: connection refused", `{"error_code":"do_request_failed"}`, "The upstream TCP connection was refused."},
		{"status_code=502, bad response status code 502, body: maximum context length is 123 tokens", `{"error_code":"sk-private-token","error_type":"private-label"}`, "HTTP 502 (Bad Gateway). Further diagnostic text is unavailable."},
		{"private header\nunsupported parameter: 'max_tokens'", "{}", "No safely identifiable error cause was recorded."},
		{"private diagnostic", `{"status_code":502,"error_code":1002}`, "The recorded provider error code is 1002."},
	} {
		var attempt MCPErrorAttempt
		attempt.diagnose(tc.content, tc.other)
		assert.Equal(t, tc.want, attempt.Message)
		b, err := common.Marshal(attempt)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "private")
	}
}
