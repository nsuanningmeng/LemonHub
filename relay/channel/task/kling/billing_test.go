package kling

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKlingFinalUnitDeductionIsNotOutputTokens(t *testing.T) {
	adaptor := &TaskAdaptor{}
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"15.1", 16}, {"0.25", 1}, {"", 0}, {"-1", 0}, {"1e200", 0}, {"NaN", 0}, {"+Inf", 0},
	} {
		result, err := adaptor.ParseTaskResult([]byte(fmt.Sprintf(`{"data":{"task_status":"succeed","final_unit_deduction":%q}}`, tc.value)))
		require.NoError(t, err)
		assert.Equal(t, tc.want, result.TotalTokens, tc.value)
		assert.Zero(t, result.CompletionTokens, tc.value)
	}
}
