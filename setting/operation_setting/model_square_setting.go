package operation_setting

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// One options row makes changing the mode, metric, time window and pins atomic.
const ModelSquareOrderKey = "ModelSquareOrder"

type ModelSquareSetting struct {
	SortMode   string   `json:"sort_mode"`
	SortMetric string   `json:"sort_metric"`
	SortDays   int      `json:"sort_days"`
	SortModels []string `json:"sort_models"`
}

func ParseModelSquareSetting(raw string) (ModelSquareSetting, error) {
	var order ModelSquareSetting
	invalid := errors.New("Invalid model square order setting")
	if common.UnmarshalJsonStr(raw, &order) != nil ||
		!slices.Contains([]string{"manual", "usage", "mixed"}, order.SortMode) ||
		!slices.Contains([]string{"requests", "tokens"}, order.SortMetric) ||
		!slices.Contains([]int{1, 7, 30}, order.SortDays) || order.SortModels == nil {
		return ModelSquareSetting{}, invalid
	}
	seen := make(map[string]bool, len(order.SortModels))
	for _, name := range order.SortModels {
		if name == "" || strings.TrimSpace(name) != name || seen[name] {
			return ModelSquareSetting{}, invalid
		}
		seen[name] = true
	}
	return order, nil
}

func GetModelSquareSetting() ModelSquareSetting {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[ModelSquareOrderKey]
	common.OptionMapRWMutex.RUnlock()
	if raw != "" {
		if order, err := ParseModelSquareSetting(raw); err == nil {
			return order
		}
	}
	return ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{}}
}
