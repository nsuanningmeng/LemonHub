package billingexpr_test

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingExpressionCompileBounds(t *testing.T) {
	// A moderate valid expression exercises the guard without exhausting the parser.
	nested := strings.Repeat("(", 300) + "p" + strings.Repeat(")", 300)
	for _, source := range []string{nested, "v1:" + nested, "p" + strings.Repeat(" ", 65536)} {
		_, err := billingexpr.CompileFromCache(source)
		assert.Error(t, err)
		_, err = billingexpr.CompileFromCacheByHash(source, billingexpr.ExprHashString(source))
		assert.Error(t, err)
	}

	// A tier label or a comment is not syntax. Normal versioned prices remain valid.
	source := "v1:tier(\"" + strings.Repeat("(", 300) + "\", p + 5*c) /*" + strings.Repeat("]", 300) + "*/"
	cost, _, err := billingexpr.RunExpr(source, billingexpr.TokenParams{P: 7, C: 11})
	require.NoError(t, err)
	assert.Equal(t, 62.0, cost)
}
