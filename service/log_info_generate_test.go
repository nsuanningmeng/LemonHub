package service

import (
	"net/http/httptest"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumeLogDurationUsesFirstResponseMillisecondClock(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, IsStream: true}
	other := GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 1, 0, 1)
	assert.NotContains(t, other, "duration_ms")

	info.StartTime = time.Now().Add(-625 * time.Millisecond)
	info.FirstResponseTime = info.StartTime.Add(450 * time.Millisecond)
	other = GenerateTextOtherInfo(ctx, info, 1, 1, 1, 0, 1, 0, 1)
	assert.Equal(t, float64(450), other["frt"])
	elapsed, ok := other["duration_ms"].(int64)
	require.True(t, ok)
	assert.GreaterOrEqual(t, elapsed, int64(625))
	assert.LessOrEqual(t, elapsed, time.Now().UnixMilli()-info.StartTime.UnixMilli())
}
