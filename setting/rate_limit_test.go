package setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupRateLimitRejectsPartialReplacement(t *testing.T) {
	original := ModelRequestRateLimitGroup2JSONString()
	t.Cleanup(func() { require.NoError(t, UpdateModelRequestRateLimitGroupByJSONString(original)) })
	require.NoError(t, UpdateModelRequestRateLimitGroupByJSONString(`{"vip":[10,8]}`))

	require.Error(t, UpdateModelRequestRateLimitGroupByJSONString(`{"new":[10,8],"other":false}`))
	total, success, found := GetGroupRateLimit("vip")
	assert.True(t, found)
	assert.Equal(t, 10, total)
	assert.Equal(t, 8, success)
	assert.JSONEq(t, `{"vip":[10,8]}`, ModelRequestRateLimitGroup2JSONString())
}
