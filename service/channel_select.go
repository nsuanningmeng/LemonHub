package service

import (
	"errors"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

var errChannelLookup = errors.New("channel lookup unavailable")

type RetryParam struct {
	Ctx          *gin.Context
	TokenGroup   string
	ModelName    string
	RequestPath  string
	Retry        *int
	resetNextTry bool
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

func (p *RetryParam) channelSelection(retry int) model.ChannelSelection {
	selection := model.ChannelSelection{Retry: retry, Affinity: p.Ctx.GetString(ginKeyChannelAffinityGroup) != ""}
	if retry <= 0 && !selection.Affinity {
		return selection
	}
	used := p.Ctx.GetStringSlice("use_channel")
	if len(used) == 0 {
		// Callers without an attempt history still advance by priority.
		selection.Affinity = false
		return selection
	}
	// The counter restarts on group failover. Earlier groups must not
	// consume priority tiers in this one.
	if !selection.Affinity && len(used) > retry {
		used = used[len(used)-retry:]
	}
	selection.Tried = make(map[int]bool, len(used))
	for _, rawID := range used {
		if id, err := strconv.Atoi(rawID); err == nil && id > 0 {
			selection.Tried[id] = true
		}
	}
	return selection
}

// RequestPriorityGroups returns the original token groups and the concrete
// groups eligible for selection, including any token-specific Auto limits.
func RequestPriorityGroups(ctx *gin.Context, fallback string) (rawGroups, priorityGroups []string) {
	userGroup := common.GetContextKeyString(ctx, constant.ContextKeyUserGroup)

	rawGroups = getRawTokenGroups(ctx, fallback)
	containsAuto := slices.Contains(rawGroups, "auto")

	// "auto" 展开使用请求级解析（上游 #6590）：令牌自带的 auto 分组快照优先，
	// 缺失时回退到全局自动分组列表，均按当前用户可选分组过滤。
	var autoGroups []string
	if containsAuto {
		autoGroups = GetRequestAutoGroups(ctx, userGroup)
	}

	// 展开优先级分组序列："auto" 就地展开为解析出的自动分组，其余原样保留，
	// 整体保序去重（语义同 ResolveTokenPriorityGroups，但尊重令牌级 auto 快照）。
	priorityGroups = make([]string, 0, len(rawGroups)+len(autoGroups))
	seen := make(map[string]bool, len(rawGroups)+len(autoGroups))
	for _, g := range rawGroups {
		expanded := []string{g}
		if g == "auto" {
			expanded = autoGroups
		}
		for _, eg := range expanded {
			if eg != "" && !seen[eg] {
				seen[eg] = true
				priorityGroups = append(priorityGroups, eg)
			}
		}
	}

	return rawGroups, priorityGroups
}

// CacheGetRandomSatisfiedChannel tries to get a random channel that satisfies the requirements.
// 尝试获取一个满足要求的随机渠道。
//
// 支持令牌「多分组优先级失败转移」：令牌的分组解析为有序优先级列表
// （见 ResolveTokenPriorityGroups，"auto" 会就地展开为用户的自动分组）。
//
// For an ordered priority group list (length > 1, or a single "auto" that expands):
// 对于有序优先级分组列表（长度 > 1，或单个会被展开的 "auto"）：
//
//   - Each group will exhaust all its priorities before moving to the next group.
//     每个分组会用完所有优先级后才会切换到下一个分组。
//
//   - Uses ContextKeyAutoGroupIndex to track current group index.
//     使用 ContextKeyAutoGroupIndex 跟踪当前分组索引。
//
//   - Uses ContextKeyAutoGroupRetryIndex to track the global Retry count when current group started.
//     使用 ContextKeyAutoGroupRetryIndex 跟踪当前分组开始时的全局重试次数。
//
//   - priorityRetry represents the priority level within current group.
//     priorityRetry 表示当前分组内的优先级级别。
//
//   - When GetRandomSatisfiedChannel returns nil (priorities exhausted), moves to next group.
//     当 GetRandomSatisfiedChannel 返回 nil（优先级用完）时，切换到下一个分组。
//
// 跨分组失败转移（cross-group failover）门控：
//   - 显式多分组令牌（原始列表长度 > 1）始终启用失败转移；
//   - 单个 "auto" 令牌仍由 token.CrossGroupRetry 标志控制（向后兼容）。
//
// Example flow (2 groups, each with 2 priorities, RetryTimes=3):
// 示例流程（2个分组，每个有2个优先级，RetryTimes=3）：
//
//	Retry=0: GroupA, priority0    Retry=1: GroupA, priority1
//	Retry=2: GroupA exhausted → GroupB, priority0    Retry=3: GroupB, priority1
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	affinityRetryOffset := param.Ctx.GetInt(ginKeyChannelAffinityRetryOffset)
	rawGroups, priorityGroups := RequestPriorityGroups(param.Ctx, param.TokenGroup)
	containsAuto := slices.Contains(rawGroups, "auto")
	// 保留原 "auto" 语义：配置了 auto 但解析不到任何自动分组、且没有其他
	// 具体分组可用时直接报错。
	if containsAuto && len(priorityGroups) == 0 {
		return nil, param.TokenGroup, errors.New("auto groups is not enabled")
	}

	// 单一具体分组（无 auto 展开）：走原单分组路径，行为完全不变。
	if len(priorityGroups) <= 1 && !containsAuto {
		group := param.TokenGroup
		if len(priorityGroups) == 1 {
			group = priorityGroups[0]
		}
		channel, err := param.channelSelection(max(param.GetRetry()-affinityRetryOffset, 0)).Select(group, param.ModelName, param.RequestPath)
		if err != nil {
			logger.LogError(param.Ctx, "channel lookup failed: "+err.Error())
			return nil, group, errChannelLookup
		}
		return channel, group, nil
	}

	// 多分组 / auto 展开：按优先级列表遍历 + 逐级失败转移。
	// 显式多分组（原始列表 > 1 项）必失败转移；单 "auto" 仍由 token flag 控制。
	explicitMulti := len(rawGroups) > 1
	crossGroupRetry := explicitMulti || common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

	if group := param.Ctx.GetString(ginKeyChannelAffinityGroup); !crossGroupRetry && param.GetRetry() > 0 && group != "" {
		// Affinity bypasses the initial group scan and can land in any Auto
		// group. Exhausting that group's untried channels must end the retry.
		if !slices.Contains(priorityGroups, group) {
			return nil, group, nil
		}
		channel, err := param.channelSelection(max(param.GetRetry()-affinityRetryOffset, 0)).Select(group, param.ModelName, param.RequestPath)
		if err != nil {
			logger.LogError(param.Ctx, "channel lookup failed: "+err.Error())
			return nil, group, errChannelLookup
		}
		return channel, group, nil
	}

	var lookupErr error

	// startGroupIndex: the group index to start searching from
	// startGroupIndex: 开始搜索的分组索引
	startGroupIndex := 0
	if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
		if idx, ok := lastGroupIndex.(int); ok {
			startGroupIndex = idx
		}
	}

	for i := startGroupIndex; i < len(priorityGroups); i++ {
		group := priorityGroups[i]
		// Calculate priorityRetry for current group
		// 计算当前分组的 priorityRetry
		groupRetry := param.GetRetry()
		// If moved to a new group, reset priorityRetry
		// 如果切换到新分组，重置 priorityRetry
		if i > startGroupIndex {
			groupRetry = 0
		}
		priorityRetry := max(groupRetry-affinityRetryOffset, 0)
		logger.LogDebug(param.Ctx, "Priority selecting group: %s, priorityRetry: %d", group, priorityRetry)

		channel, err := param.channelSelection(priorityRetry).Select(group, param.ModelName, param.RequestPath)
		if err != nil {
			logger.LogError(param.Ctx, "channel lookup failed: "+err.Error())
			lookupErr = errChannelLookup
		}
		if channel == nil || err != nil {
			// Current group has no available channel for this model, try next group
			// 当前分组没有该模型的可用渠道，尝试下一个分组
			logger.LogDebug(param.Ctx, "No available channel in group %s for model %s at priorityRetry %d, trying next group", group, param.ModelName, priorityRetry)
			// 重置状态以尝试下一个分组
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, 0)
			// Reset retry counter so outer loop can continue for next group
			// 重置重试计数器，以便外层循环可以为下一个分组继续
			param.SetRetry(0)
			affinityRetryOffset = 0
			param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
			continue
		}
		// AutoGroup drives billing refreshes; UsingGroup is the canonical selected
		// group exposed to RelayInfo, logs, metrics, and other downstream consumers.
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, group)
		common.SetContextKey(param.Ctx, constant.ContextKeyUsingGroup, group)

		logger.LogDebug(param.Ctx, "Priority selected group: %s", group)

		// Prepare state for next retry
		// 为下一次重试准备状态
		if crossGroupRetry && groupRetry >= common.RetryTimes {
			// Current group has exhausted all retries, prepare to switch to next group
			// This request still uses current group, but next retry will use next group
			// 当前分组已用完所有重试次数，准备切换到下一个分组
			// 本次请求仍使用当前分组，但下次重试将使用下一个分组
			logger.LogDebug(param.Ctx, "Current group %s retries exhausted (groupRetry=%d >= RetryTimes=%d), preparing switch to next group for next retry", group, groupRetry, common.RetryTimes)
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
			// Reset retry counter so outer loop can continue for next group
			// 重置重试计数器，以便外层循环可以为下一个分组继续
			param.SetRetry(0)
			param.ResetRetryNextTry()
			param.Ctx.Set(ginKeyChannelAffinityRetryOffset, 0)
		} else {
			// Stay in current group, save current state
			// 保持在当前分组，保存当前状态
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
		}
		return channel, group, nil
	}
	return nil, param.TokenGroup, lookupErr
}

// getRawTokenGroups 取令牌的原始有序分组列表：优先读 ContextKeyTokenGroupList，
// 缺失时回退到单值 fallback（兼容 playground / 直接传入 group 的调用）。
func getRawTokenGroups(ctx *gin.Context, fallback string) []string {
	if v, ok := common.GetContextKey(ctx, constant.ContextKeyTokenGroupList); ok {
		if list, ok := v.([]string); ok && len(list) > 0 {
			return list
		}
	}
	if fallback == "" {
		return nil
	}
	return []string{fallback}
}
