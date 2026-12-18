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

func TestModelRequestRateLimitGroupReload(t *testing.T) {
	original := ModelRequestRateLimitGroup2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateModelRequestRateLimitGroupByJSONString(original))
	})

	const previous = `{"a":[4,2],"b":[2,1]}`
	const next = `{"a":[8,3],"c":[5,4]}`
	require.NoError(t, UpdateModelRequestRateLimitGroupByJSONString(previous))
	reloaded := make(chan error, 1)
	go func() {
		reloaded <- UpdateModelRequestRateLimitGroupByJSONString(next)
	}()
	total, success, found := GetGroupRateLimit("a")
	snapshot := ModelRequestRateLimitGroup2JSONString()
	require.NoError(t, <-reloaded)
	assert.True(t, found)
	assert.Contains(t, [][2]int{{4, 2}, {8, 3}}, [2]int{total, success})
	assert.Contains(t, []string{previous, next}, snapshot)
	assert.JSONEq(t, next, ModelRequestRateLimitGroup2JSONString())
}
