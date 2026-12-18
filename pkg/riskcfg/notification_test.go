package riskcfg

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRiskNotificationValidation(t *testing.T) {
	cfg := Default()
	cfg.Enabled = false
	cfg.WarnAt = 1
	cfg.WarningMessage = "site {site_id}, category {category}, event {event_id}, count {count}, {time}, {appeal_url}"
	require.NoError(t, Validate(cfg))
	cfg.WarnAt = cfg.DisableAt
	assert.Error(t, Validate(cfg))
	cfg.WarnAt = 0
	for _, msg := range []string{"{body}", "{headers}", "{tool_output}", "unbalanced {", strings.Repeat("大", 350)} {
		cfg.DisabledMessage = msg
		assert.Error(t, Validate(cfg))
	}
}
