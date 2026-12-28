package model

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

var group2model2channels map[string]map[string][]int // enabled channel
var channelsIDM map[int]*Channel                     // all channels include disabled
// channel2advancedCustomConfig caches parsed Advanced Custom (type 58) configs so
// path-aware selection avoids re-parsing JSON per request. Refreshed on full sync.
var channel2advancedCustomConfig map[int]*dto.AdvancedCustomConfig
var channelSyncLock sync.RWMutex

// Serialize full snapshots from the initial read through publication. A periodic
// refresh started before a rename must not republish the old routing table.
var channelRefreshMu sync.Mutex

type channelCacheSnapshot struct {
	groupModels map[string]map[string][]int
	channels    map[int]*Channel
	advanced    map[int]*dto.AdvancedCustomConfig
}

// Read failures never publish partial state or repair the database.
func InitChannelCache() error {
	return InitChannelCacheWithContext(context.Background())
}

func InitChannelCacheWithContext(ctx context.Context) error {
	channelRefreshMu.Lock()
	defer channelRefreshMu.Unlock()
	if !common.MemoryCacheEnabled {
		InvalidatePricingCache()
		return nil
	}
	var channels []*Channel
	db := DB.WithContext(ctx)
	if err := db.Find(&channels).Error; err != nil {
		return fmt.Errorf("read channel cache channels: %w", err)
	}
	var abilities []*Ability
	if err := db.Model(&Ability{}).Distinct("group").Find(&abilities).Error; err != nil {
		return fmt.Errorf("read channel cache abilities: %w", err)
	}
	publishChannelCache(prepareChannelCache(channels, abilities))
	common.SysLog("channels synced from database")
	return nil
}

func prepareChannelCache(channels []*Channel, abilities []*Ability) *channelCacheSnapshot {
	newChannelId2channel := make(map[int]*Channel)
	newChannel2advancedCustomConfig := make(map[int]*dto.AdvancedCustomConfig)
	for _, channel := range channels {
		newChannelId2channel[channel.Id] = channel
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
				newChannel2advancedCustomConfig[channel.Id] = config
			}
		}
	}
	groups := make(map[string]bool)
	for _, ability := range abilities {
		groups[ability.Group] = true
	}
	newGroup2model2channels := make(map[string]map[string][]int)
	for group := range groups {
		newGroup2model2channels[group] = make(map[string][]int)
	}
	for _, channel := range channels {
		if channel.Status != common.ChannelStatusEnabled {
			continue // skip disabled channels
		}
		groups := strings.Split(channel.Group, ",")
		for _, group := range groups {
			if newGroup2model2channels[group] == nil {
				newGroup2model2channels[group] = make(map[string][]int)
			}
			models := strings.Split(channel.Models, ",")
			for _, model := range models {
				ids := newGroup2model2channels[group][model]
				// A repeated CSV entry must not multiply a channel's weight.
				if len(ids) == 0 || ids[len(ids)-1] != channel.Id {
					newGroup2model2channels[group][model] = append(ids, channel.Id)
				}
			}
		}
	}

	// sort by priority
	for group, model2channels := range newGroup2model2channels {
		for model, channels := range model2channels {
			sort.Slice(channels, func(i, j int) bool {
				return newChannelId2channel[channels[i]].GetPriority() > newChannelId2channel[channels[j]].GetPriority()
			})
			newGroup2model2channels[group][model] = channels
		}
	}

	return &channelCacheSnapshot{groupModels: newGroup2model2channels, channels: newChannelId2channel, advanced: newChannel2advancedCustomConfig}
}

func publishChannelCache(snapshot *channelCacheSnapshot) {
	if !common.MemoryCacheEnabled {
		InvalidatePricingCache()
		return
	}
	newChannelId2channel := snapshot.channels
	newGroup2model2channels := snapshot.groupModels
	newChannel2advancedCustomConfig := snapshot.advanced
	channelSyncLock.Lock()
	group2model2channels = newGroup2model2channels
	//channelsIDM = newChannelId2channel
	for i, channel := range newChannelId2channel {
		if channel.ChannelInfo.IsMultiKey {
			channel.Keys = channel.GetKeys()
			if channel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
				if oldChannel, ok := channelsIDM[i]; ok {
					// 存在旧的渠道，如果是多key且轮询，保留轮询索引信息
					if oldChannel.ChannelInfo.IsMultiKey && oldChannel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
						channel.ChannelInfo.MultiKeyPollingIndex = oldChannel.ChannelInfo.MultiKeyPollingIndex
					}
				}
			}
		}
	}
	channelsIDM = newChannelId2channel
	channel2advancedCustomConfig = newChannel2advancedCustomConfig
	channelSyncLock.Unlock()
	// Lock ordering: InvalidatePricingCache acquires updatePricingLock, and
	// GetPricing (holding updatePricingLock) nests channelSyncLock.RLock via
	// loadPricingAdvancedCustomConfigs. channelSyncLock MUST be released before
	// invalidating the pricing cache, otherwise the reversed order deadlocks.
	InvalidatePricingCache()
}

func SyncChannelCache(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		common.SysLog("syncing channels from database")
		if err := InitChannelCache(); err != nil {
			common.SysLog("channel cache sync failed; previous cache retained")
		}
	}
}

func GetRandomSatisfiedChannel(group string, model string, retry int, requestPath string) (*Channel, error) {
	return ChannelSelection{Retry: retry}.Select(group, model, requestPath)
}

func (selection ChannelSelection) Select(group string, model string, requestPath string) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return selection.selectFromDB(group, model, requestPath)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	channels := filterChannelsByRequestPathAndModel(group2model2channels[group][model], requestPath, model)
	if len(channels) == 0 {
		normalizedModel := ratio_setting.FormatMatchingModelName(model)
		channels = filterChannelsByRequestPathAndModel(group2model2channels[group][normalizedModel], requestPath, model)
	}

	candidates := make([]channelCandidate, 0, len(channels))
	for _, id := range channels {
		channel, ok := channelsIDM[id]
		if !ok {
			return nil, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", id)
		}
		if channel.Status == common.ChannelStatusEnabled {
			candidates = append(candidates, channelCandidate{id: id, priority: channel.GetPriority(), weight: uint64(channel.GetWeight())})
		}
	}
	id, err := selection.pick(candidates, rand.Uint64N)
	if err != nil || id == 0 {
		return nil, err
	}
	return channelsIDM[id], nil
}

// filterChannelsByRequestPathAndModel restricts candidates by request path and
// model. Only Advanced Custom (type 58) channels are path-checked: they are kept
// only when one of their configured routes matches requestPath and model. All
// other channel types always pass. When requestPath is empty, filtering is skipped.
// Caller must hold channelSyncLock (read lock). The cached slice is never mutated.
func filterChannelsByRequestPathAndModel(channels []int, requestPath string, model string) []int {
	if requestPath == "" || len(channels) == 0 {
		return channels
	}
	filtered := make([]int, 0, len(channels))
	for _, channelId := range channels {
		channel, ok := channelsIDM[channelId]
		if !ok {
			// keep it so the downstream consistency error is raised as before
			filtered = append(filtered, channelId)
			continue
		}
		if channel.Type != constant.ChannelTypeAdvancedCustom {
			filtered = append(filtered, channelId)
			continue
		}
		if config := channel2advancedCustomConfig[channelId]; config != nil && config.SupportsPathForModel(requestPath, model) {
			filtered = append(filtered, channelId)
		}
	}
	return filtered
}

func CacheGetChannel(id int) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return GetChannelById(id, true)
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("渠道# %d，已不存在", id)
	}
	return c, nil
}

func CacheGetChannelInfo(id int) (*ChannelInfo, error) {
	if !common.MemoryCacheEnabled {
		channel, err := GetChannelById(id, true)
		if err != nil {
			return nil, err
		}
		return &channel.ChannelInfo, nil
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("渠道# %d，已不存在", id)
	}
	return &c.ChannelInfo, nil
}

func CacheUpdateChannelStatus(id int, status int) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	defer channelSyncLock.Unlock()
	if cached := channelsIDM[id]; cached != nil {
		channel := *cached
		channel.Status = status
		replaceCachedChannelLocked(&channel)
	}
}

// Update the route index together with the channel snapshot. A recovery probe
// can see new credentials, priority, models or groups before the next full sync.
// The caller holds channelSyncLock.
func replaceCachedChannelLocked(channel *Channel) {
	old := channelsIDM[channel.Id]
	channelsIDM[channel.Id] = channel
	if channel2advancedCustomConfig == nil {
		channel2advancedCustomConfig = make(map[int]*dto.AdvancedCustomConfig)
	}
	delete(channel2advancedCustomConfig, channel.Id)
	if channel.Type == constant.ChannelTypeAdvancedCustom {
		if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
			channel2advancedCustomConfig[channel.Id] = config
		}
	}
	if group2model2channels == nil {
		return
	}
	if old != nil {
		models := strings.Split(old.Models, ",")
		for _, group := range strings.Split(old.Group, ",") {
			routes := group2model2channels[group]
			for _, name := range models {
				ids := routes[name]
				if i := slices.Index(ids, channel.Id); i >= 0 {
					routes[name] = slices.Delete(ids, i, i+1)
				}
			}
		}
	}
	if channel.Status != common.ChannelStatusEnabled {
		return
	}
	models := strings.Split(channel.Models, ",")
	for _, group := range strings.Split(channel.Group, ",") {
		routes := group2model2channels[group]
		if routes == nil {
			routes = make(map[string][]int)
			group2model2channels[group] = routes
		}
		for _, name := range models {
			ids := routes[name]
			if slices.Contains(ids, channel.Id) {
				continue
			}
			i := sort.Search(len(ids), func(i int) bool {
				existing := channelsIDM[ids[i]]
				return existing == nil || existing.GetPriority() < channel.GetPriority()
			})
			routes[name] = slices.Insert(ids, i, channel.Id)
		}
	}
}

func CacheUpdateChannel(channel *Channel) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	if channel == nil {
		channelSyncLock.Unlock()
		return
	}

	if channelsIDM == nil {
		channelsIDM = make(map[int]*Channel)
	}
	if oldChannel, ok := channelsIDM[channel.Id]; ok {
		logger.LogDebug(nil, "CacheUpdateChannel before: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, oldChannel.ChannelInfo.MultiKeyPollingIndex)
	}
	replaceCachedChannelLocked(channel)
	logger.LogDebug(nil, "CacheUpdateChannel after: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, channel.ChannelInfo.MultiKeyPollingIndex)
	// Lock ordering: do NOT hold channelSyncLock while calling
	// InvalidatePricingCache. GetPricing acquires updatePricingLock first and then
	// channelSyncLock.RLock (via loadPricingAdvancedCustomConfigs); acquiring
	// updatePricingLock while holding channelSyncLock would be an AB-BA deadlock.
	channelSyncLock.Unlock()
	InvalidatePricingCache()
}
