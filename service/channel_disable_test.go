package service

import (
	"errors"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
)

func TestShouldDisableChannelIgnoresLocalFailures(t *testing.T) {
	oldEnabled, oldKeywords, oldRanges := common.AutomaticDisableChannelEnabled, operation_setting.AutomaticDisableKeywords, operation_setting.AutomaticDisableStatusCodeRanges
	common.AutomaticDisableChannelEnabled = true
	operation_setting.AutomaticDisableKeywords = []string{"permission denied"}
	operation_setting.AutomaticDisableStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 401, End: 401}}
	t.Cleanup(func() {
		common.AutomaticDisableChannelEnabled, operation_setting.AutomaticDisableKeywords, operation_setting.AutomaticDisableStatusCodeRanges = oldEnabled, oldKeywords, oldRanges
	})
	upstream := types.WithOpenAIError(types.OpenAIError{Message: "invalid key", Code: "invalid_api_key"}, http.StatusUnauthorized)
	denied := errors.New("Permission denied")
	for _, tc := range []struct {
		name string
		err  *types.NewAPIError
		want bool
	}{
		{"local 401", types.NewErrorWithStatusCode(errors.New("bad image"), types.ErrorCodeConvertRequestFailed, http.StatusUnauthorized), false},
		{"client keyword", types.NewError(denied, types.ErrorCodeInvalidRequest), false},
		{"provider key", upstream, true},
		{"wrapped provider key", types.NewErrorWithStatusCode(upstream, types.ErrorCodeInvalidRequest, http.StatusUnauthorized), true},
		{"adaptor response", types.NewError(denied, types.ErrorCodeBadResponseBody), true},
		{"channel config", types.NewError(errors.New("bad mapping"), types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry()), true},
		{"wrapped channel config", types.NewErrorWithStatusCode(types.NewError(errors.New("bad mapping"), types.ErrorCodeChannelModelMappedError), types.ErrorCodeInvalidRequest, http.StatusBadRequest), true},
		{"upstream retry disabled", types.NewError(denied, types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry()), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ShouldDisableChannel(tc.err))
		})
	}
}
