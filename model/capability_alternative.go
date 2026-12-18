package model

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm/clause"
)

// CapabilityAlternativeChannels preserves the policy's priority order and
// checks authorization against the same source as IsChannelEnabledForGroupModel.
// Only load the first few complete channels for the relay's final route checks.
func CapabilityAlternativeChannels(ctx context.Context, group, name string, ids []int) ([]*Channel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if group == "" || name == "" || len(ids) == 0 {
		return nil, nil
	}
	const maxResults = 4
	ids = ids[:min(len(ids), 128)]
	models := []string{name}
	if normalized := ratio_setting.FormatMatchingModelName(name); normalized != "" && normalized != name {
		models = append(models, normalized)
	}
	var channels []*Channel
	if common.MemoryCacheEnabled {
		// This is an optional fallback. Never queue behind a channel cache
		// refresh or scan one group's full list once per candidate.
		if !channelSyncLock.TryRLock() {
			return nil, errors.New("channel cache refresh in progress")
		}
		allowed := make(map[int]bool, len(ids))
		for _, id := range ids {
			if id > 0 {
				allowed[id] = false
			}
		}
		remaining := len(allowed)
		for _, model := range models {
			if remaining == 0 {
				break
			}
			for i, id := range group2model2channels[group][model] {
				if i%256 == 0 && ctx.Err() != nil {
					channelSyncLock.RUnlock()
					return nil, ctx.Err()
				}
				if seen, wanted := allowed[id]; wanted && !seen {
					allowed[id] = true
					remaining--
					if remaining == 0 {
						break
					}
				}
			}
		}
		for _, id := range ids {
			if !allowed[id] {
				continue
			}
			delete(allowed, id)
			if ch := channelsIDM[id]; ch != nil && ch.Status == common.ChannelStatusEnabled {
				channels = append(channels, ch)
				if len(channels) == maxResults {
					break
				}
			}
		}
		channelSyncLock.RUnlock()
		// Polling always locks the channel before the cache. Never wait on
		// a busy key or expose the mutable cache entry to the relay.
		snapshots := channels[:0]
		for _, ch := range channels {
			lock := GetChannelPollingLock(ch.Id)
			if !lock.TryLock() {
				continue
			}
			if !channelSyncLock.TryRLock() {
				lock.Unlock()
				continue
			}
			if channelsIDM[ch.Id] == ch && ch.Status == common.ChannelStatusEnabled {
				snapshot := *ch
				snapshot.capabilitySource = ch
				// Consult live key status only under the polling lock when
				// selecting a key. Never carry shared maps into the request.
				snapshot.ChannelInfo.MultiKeyStatusList = nil
				snapshot.ChannelInfo.MultiKeyDisabledReason = nil
				snapshot.ChannelInfo.MultiKeyDisabledTime = nil
				snapshots = append(snapshots, &snapshot)
			}
			channelSyncLock.RUnlock()
			lock.Unlock()
		}
		return snapshots, nil
	}

	// A single query keeps authorization and status consistent. CASE works
	// across databases and lets LIMIT apply before transferring large keys.
	db := DB.WithContext(ctx)
	allowed := abilityQuery([]string{group}, models).WithContext(ctx).Select("channel_id").
		Where("enabled = ? AND channel_id IN ?", true, ids)
	var order strings.Builder
	order.WriteString("CASE id")
	args := make([]any, 0, len(ids))
	for i, id := range ids {
		order.WriteString(" WHEN ? THEN ")
		order.WriteString(strconv.Itoa(i))
		args = append(args, id)
	}
	order.WriteString(" END")
	err := db.Where("id > 0 AND id IN (?) AND status = ?", allowed, common.ChannelStatusEnabled).
		Clauses(clause.OrderBy{Expression: clause.Expr{SQL: order.String(), Vars: args}}).
		Limit(maxResults).Find(&channels).Error
	return channels, err
}

// Keep the shared polling cursor authoritative even though capability checks
// receive a detached channel. Status publication uses the same lock order.
func (ch *Channel) selectCapabilityKey() (string, int, *types.NewAPIError) {
	lock := GetChannelPollingLock(ch.Id)
	if !lock.TryLock() {
		return "", 0, types.NewError(ErrCapabilityChanged, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	defer lock.Unlock()
	source := ch.capabilitySource
	key, index := ch.Key, 0
	if ch.ChannelInfo.IsMultiKey {
		var err *types.NewAPIError
		key, index, err = ch.nextEnabledKeyLocked(ch.GetKeys(), &source.ChannelInfo)
		if err != nil {
			return "", 0, err
		}
	}
	polling := ch.ChannelInfo.IsMultiKey && ch.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling
	if polling {
		if !channelSyncLock.TryLock() {
			return "", 0, types.NewError(ErrCapabilityChanged, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		defer channelSyncLock.Unlock()
	} else {
		if !channelSyncLock.TryRLock() {
			return "", 0, types.NewError(ErrCapabilityChanged, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		defer channelSyncLock.RUnlock()
	}
	if channelsIDM[ch.Id] != source || source.Status != common.ChannelStatusEnabled || source.Key != ch.Key ||
		source.ChannelInfo.IsMultiKey != ch.ChannelInfo.IsMultiKey || source.ChannelInfo.MultiKeyMode != ch.ChannelInfo.MultiKeyMode {
		return "", 0, types.NewError(ErrCapabilityChanged, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if polling {
		source.ChannelInfo.MultiKeyPollingIndex = ch.ChannelInfo.MultiKeyPollingIndex
	}
	return key, index, nil
}
