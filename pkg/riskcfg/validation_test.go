package riskcfg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublicationRejectsUnsupportedCoverageAndUnsafeSettings(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"unmapped cyber category":         func(c *Config) { c.Policies[0].Mode = "omni" },
		"unverified extension":            func(c *Config) { c.Policies[0].Directions[0].Categories = []string{"nonexistent"} },
		"proxy without acknowledgement":   func(c *Config) { c.Policies[0].Directions[0].Categories = []string{"illicit"} },
		"missing consensus node":          func(c *Config) { c.Policies[0].Directions[0].Provider = "dual"; c.Nodes[1].Enabled = false },
		"bad interpolation":               func(c *Config) { c.Error.Message = "{secret_key}" },
		"bad HTTP status":                 func(c *Config) { c.Error.Status = 200 },
		"invalid thresholds":              func(c *Config) { c.Policies[0].Directions[0].Jev.Penalty = .1 },
		"overlapping levels":              func(c *Config) { c.DisableAt = c.HighAt },
		"zero replenishment":              func(c *Config) { c.Limits.Mode = "single"; c.Limits.Rate = 0 },
		"missing clock budget":            func(c *Config) { c.WaitMS = 0 },
		"empty query":                     func(c *Config) { c.Nodes[0].BaseURL = "https://example.invalid?" },
		"invalid port":                    func(c *Config) { c.Nodes[0].BaseURL = "https://example.invalid:99999" },
		"encoded path":                    func(c *Config) { c.Nodes[0].BaseURL = "https://example.invalid/v1%2Fother" },
		"control character in credential": func(c *Config) { c.Nodes[0].Keys[0] = "before\x00after" },
		"ambiguous group":                 func(c *Config) { c.Nodes[0].Group += " " },
		"blank model":                     func(c *Config) { c.Nodes[0].Model = " " },
		"duplicate category":              func(c *Config) { c.Policies[0].Directions[0].Categories = []string{"sexual", "sexual"} },
		"invalid channel template key":    func(c *Config) { c.ChannelErrors["01"] = c.Error },
		"unverified extension on official host": func(c *Config) {
			c.Nodes[0].BaseURL = "https://api.openai.com."
			c.Nodes[0].Extensions = []string{"custom"}
			c.Policies[0].Directions[0].Categories = []string{"custom"}
		},
		"URL credentials": func(c *Config) { c.Nodes[0].BaseURL = "https://key@invalid.example" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := Default()
			for i := range cfg.Nodes {
				cfg.Nodes[i].Enabled = true
				cfg.Nodes[i].Keys = []string{"synthetic"}
			}
			require.NoError(t, Validate(cfg))
			change(&cfg)
			assert.Error(t, Validate(cfg))
		})
	}
}

func TestProbeValidatesUnpublishedNode(t *testing.T) {
	node := Default().Nodes[0]
	require.False(t, node.Enabled)
	assert.Error(t, ValidateNode(node))
	node.Keys = []string{"synthetic"}
	require.NoError(t, ValidateNode(node))
	node.TimeoutMS = 0
	assert.Error(t, ValidateNode(node))
	node.TimeoutMS = 1000
	node.BaseURL = "https://user@example.invalid/v1"
	assert.Error(t, ValidateNode(node))
}
