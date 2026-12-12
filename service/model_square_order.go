package service

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"golang.org/x/sync/singleflight"
)

// ModelSquareOrder lists model names for the model square sorts. Models
// missing from a list follow it by name. It holds no usage figures, because
// the model square can be public while the rankings page is off.
type ModelSquareOrder struct {
	Recommended []string `json:"recommended"`
	Requests    []string `json:"requests"`
	Tokens      []string `json:"tokens"`
}

type modelUsageCacheItem struct {
	expiresAt time.Time
	totals    []model.ModelUsageTotal
	err       error
}

type modelUsageKey struct {
	siteID int
	days   int
}

var (
	modelUsageCacheMu sync.Mutex
	modelUsageCache   = map[modelUsageKey]modelUsageCacheItem{}
	modelUsageQueries singleflight.Group
)

// Collapse concurrent misses so a public catalog request cannot fan out into
// many identical scans of quota_data. A failed scan is retried after a short delay.
func GetModelUsageTotals(siteID, days int) ([]model.ModelUsageTotal, error) {
	common.OptionMapRWMutex.RLock()
	enabled := common.DataExportEnabled
	common.OptionMapRWMutex.RUnlock()
	if !enabled {
		return nil, nil
	}
	key := modelUsageKey{siteID, days}
	result, err, _ := modelUsageQueries.Do(fmt.Sprintf("%d/%d", siteID, days), func() (any, error) {
		now := time.Now()
		modelUsageCacheMu.Lock()
		cached, ok := modelUsageCache[key]
		modelUsageCacheMu.Unlock()
		if ok && now.Before(cached.expiresAt) {
			return cached.totals, cached.err
		}
		totals, err := model.GetModelUsageTotals(siteID, now.AddDate(0, 0, -days).Unix(), now.Unix())
		ttl := rankingCacheTTL
		if err != nil {
			totals = nil
			ttl = 30 * time.Second
			common.SysError(fmt.Sprintf("failed to load model usage for the model square: %v", err))
		}
		modelUsageCacheMu.Lock()
		for k, item := range modelUsageCache {
			if now.After(item.expiresAt) {
				delete(modelUsageCache, k)
			}
		}
		modelUsageCache[key] = modelUsageCacheItem{expiresAt: time.Now().Add(ttl), totals: totals, err: err}
		modelUsageCacheMu.Unlock()
		return totals, err
	})
	if err != nil {
		return nil, err
	}
	return result.([]model.ModelUsageTotal), nil
}

// BuildModelSquareOrder orders the listed models for the model square sorts.
// Names that are not listed are left out.
func BuildModelSquareOrder(siteID int, pricing []model.Pricing) ModelSquareOrder {
	listed := make(map[string]struct{}, len(pricing))
	for _, item := range pricing {
		listed[item.ModelName] = struct{}{}
	}
	setting := operation_setting.GetModelSquareSetting()
	var totals []model.ModelUsageTotal
	if len(pricing) > 0 {
		// Usage is advisory. A query failure must not hide the catalog or manual pins.
		totals, _ = GetModelUsageTotals(siteID, setting.SortDays)
	}
	order := ModelSquareOrder{
		Requests: modelNamesByUsage(totals, "requests", listed),
		Tokens:   modelNamesByUsage(totals, "tokens", listed),
	}
	byMetric := order.Tokens
	if setting.SortMetric == "requests" {
		byMetric = order.Requests
	}
	if setting.SortMode == "usage" {
		order.Recommended = byMetric
		return order
	}

	order.Recommended = make([]string, 0, len(setting.SortModels))
	for _, name := range setting.SortModels {
		if _, ok := listed[name]; ok {
			order.Recommended = append(order.Recommended, name)
			delete(listed, name)
		}
	}
	if setting.SortMode == "mixed" {
		for _, name := range byMetric {
			if _, ok := listed[name]; ok {
				order.Recommended = append(order.Recommended, name)
			}
		}
	}
	return order
}

// modelNamesByUsage lists the listed models that have usage of the metric,
// most used first and equal usage in byte order, as the web console does.
func modelNamesByUsage(totals []model.ModelUsageTotal, metric string, listed map[string]struct{}) []string {
	usage := make(map[string]int64, len(totals))
	names := make([]string, 0, len(totals))
	for _, total := range totals {
		value := total.Tokens
		if metric == "requests" {
			value = total.Requests
		}
		if _, ok := listed[total.ModelName]; ok && value > 0 {
			usage[total.ModelName] = value
			names = append(names, total.ModelName)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(usage[b], usage[a]), strings.Compare(a, b))
	})
	return names
}
