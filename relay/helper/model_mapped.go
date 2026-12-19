package helper

import (
	"errors"
	"fmt"

	rootcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

func ModelMappedHelper(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) error {
	if info.ChannelMeta == nil {
		info.ChannelMeta = &relaycommon.ChannelMeta{}
	}
	// Retries reuse the Gin context. Clear any mapped model left by the
	// previous channel before this attempt can return on a no-op or error path.
	c.Set(string(constant.ContextKeyUpstreamModelName), "")

	// map model name
	modelMapping := c.GetString("model_mapping")
	if modelMapping != "" && modelMapping != "{}" {
		modelMap := make(map[string]string)
		err := rootcommon.UnmarshalJsonStr(modelMapping, &modelMap)
		if err != nil {
			return fmt.Errorf("unmarshal_model_mapping_failed")
		}

		currentModel, err := ResolveMappedModel(modelMap, info.OriginModelName)
		if err != nil {
			return err
		}
		if modelMap[info.OriginModelName] == info.OriginModelName && info.OriginModelName != "" {
			info.IsModelMapped = false
			return nil
		}
		if currentModel != info.OriginModelName {
			info.IsModelMapped = true
		}
		if info.IsModelMapped {
			info.UpstreamModelName = currentModel
		}
	}

	// Expose the mapped model for the error path so user-visible error text can
	// be scrubbed (see controller.maskMappedModelName). OriginModelName remains
	// the client-requested model for billing, logs, rankings, and metrics.
	if info.IsModelMapped && info.UpstreamModelName != "" {
		c.Set(string(constant.ContextKeyUpstreamModelName), info.UpstreamModelName)
	}
	if request != nil {
		request.SetModelName(info.UpstreamModelName)
	}
	return nil
}

// ResolveMappedModel follows a channel's alias chain. Callers checking a
// batch of configured models can reuse the same decoded mapping.
func ResolveMappedModel(mapping map[string]string, name string) (string, error) {
	current := name
	visited := map[string]bool{name: true}
	for {
		next := mapping[current]
		if next == "" || next == current {
			return current, nil
		}
		if visited[next] {
			return "", errors.New("model_mapping_contains_cycle")
		}
		visited[next] = true
		current = next
	}
}
