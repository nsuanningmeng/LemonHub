package model

import (
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelRetryWithNoEnabledAbilities(t *testing.T) {
	channel := setupAutomaticChannelStatusTest(t, common.ChannelStatusEnabled, false, false)
	require.True(t, UpdateChannelStatus(channel.Id, channel.Key, common.ChannelStatusAutoDisabled, "unavailable"))
	next, err := GetRandomSatisfiedChannel(channel.Group, channel.Models, 1, "/v1/chat/completions")
	require.NoError(t, err)
	assert.Nil(t, next)
}

func TestCachedRetryAfterPriorityDisappears(t *testing.T) {
	first := setupAutomaticChannelStatusTest(t, common.ChannelStatusEnabled, false, true)
	require.NoError(t, DB.Model(first).Update("priority", 30).Error)
	for _, priority := range []int64{28, 27} {
		channel := &Channel{Group: first.Group, Models: first.Models, Priority: &priority, Status: common.ChannelStatusEnabled}
		require.NoError(t, channel.Insert())
	}
	require.NoError(t, InitChannelCache())
	require.True(t, UpdateChannelStatus(first.Id, first.Key, common.ChannelStatusAutoDisabled, "unavailable"))
	next, err := ChannelSelection{Retry: 1, Tried: map[int]bool{first.Id: true}}.Select(first.Group, first.Models, "/v1/chat/completions")
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, int64(28), next.GetPriority())
}

func TestChannelWeightTicketBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		weights []uint64
		winners []int
	}{
		{"exact ratio including zero", []uint64{2, 0, 1}, []int{1, 1, 3}},
		{"all zero share evenly", []uint64{0, 0, 0}, []int{1, 2, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidates := make([]channelCandidate, len(tc.weights))
			for i, weight := range tc.weights {
				candidates[i] = channelCandidate{id: i + 1, weight: weight}
			}
			for ticket, expected := range tc.winners {
				id, err := (ChannelSelection{}).pick(candidates, func(limit uint64) uint64 {
					require.Equal(t, uint64(len(tc.winners)), limit)
					return uint64(ticket)
				})
				require.NoError(t, err)
				assert.Equal(t, expected, id)
			}
		})
	}
	_, err := (ChannelSelection{}).pick([]channelCandidate{{id: 1, weight: math.MaxUint64}, {id: 2, weight: 1}}, nil)
	require.Error(t, err)
}

func TestChannelSelectionRespectsPathBeforePriorityAndExplicitZeroWeight(t *testing.T) {
	first := setupAutomaticChannelStatusTest(t, common.ChannelStatusEnabled, false, false)
	advanced := &Channel{
		Type: constant.ChannelTypeAdvancedCustom, Group: first.Group, Models: first.Models, Priority: common.GetPointer(int64(10)),
	}
	advanced.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions",
	}}}})
	require.NoError(t, advanced.Insert())

	tag := "reset-weight"
	backup := &Channel{Group: first.Group, Models: first.Models, Tag: &tag, Weight: common.GetPointer(uint(20))}
	require.NoError(t, backup.Insert())
	require.NoError(t, EditChannelByTag(tag, nil, nil, nil, nil, nil, common.GetPointer(uint(0)), nil, nil))
	var ability Ability
	require.NoError(t, DB.Where("channel_id = ?", backup.Id).First(&ability).Error)
	assert.Zero(t, ability.Weight)

	first.Weight = common.GetPointer(uint(1))
	require.NoError(t, first.Update())
	for _, cached := range []bool{false, true} {
		common.MemoryCacheEnabled = cached
		require.NoError(t, InitChannelCache())
		for _, tc := range []struct {
			path string
			want int
		}{
			{"/pg/chat/completions", advanced.Id},
			{"/v1/responses", first.Id},
		} {
			channel, err := GetRandomSatisfiedChannel(first.Group, first.Models, 0, tc.path)
			require.NoError(t, err)
			require.NotNil(t, channel)
			assert.Equal(t, tc.want, channel.Id, "cached=%t path=%s", cached, tc.path)
		}
	}
}
