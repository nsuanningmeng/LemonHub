package common

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPOAuthRegistration(t *testing.T) {
	secure, origins, secret := SessionCookieSecure, SessionCookieTrustedURLs, SessionSecret
	t.Cleanup(func() { SessionCookieSecure, SessionCookieTrustedURLs, SessionSecret = secure, origins, secret })
	SessionCookieSecure, SessionCookieTrustedURLs, SessionSecret = true, []string{"https://ops.example"}, strings.Repeat("x", 48)
	const callback = "https://bot.example/callback?connector=ops"
	t.Setenv("MCP_OAUTH_ISSUER", "https://OPS.example:443/")
	t.Setenv("MCP_OAUTH_REDIRECT_URI", callback)
	t.Setenv("MCP_OAUTH_CLIENT_ID", "grok-ops")
	t.Setenv("MCP_OAUTH_CLIENT_SECRET", "")
	config, ok := GetMCPOAuthConfig()
	require.True(t, ok)
	assert.Equal(t, "https://ops.example", config.Issuer)
	assert.Equal(t, callback, config.RedirectURI)
	t.Setenv("MCP_OAUTH_CLIENT_SECRET", strings.Repeat("s", 48))
	config, ok = GetMCPOAuthConfig()
	require.True(t, ok)
	encoded, err := Marshal(config)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), config.ClientSecret)
	SessionCookieSecure = false
	_, ok = GetMCPOAuthConfig()
	require.False(t, ok)
	SessionCookieSecure = true
	SessionCookieTrustedURLs = []string{"https://admin.example"}
	_, ok = GetMCPOAuthConfig()
	require.False(t, ok)
	SessionCookieTrustedURLs = []string{"https://ops.example"}
	SessionSecret = "short"
	_, ok = GetMCPOAuthConfig()
	require.False(t, ok)
	SessionSecret = strings.Repeat("x", 48)

	for _, test := range []struct{ field, value string }{
		{"ISSUER", "http://ops.example"},
		{"ISSUER", "https://ops.example/path"},
		{"ISSUER", "https://user@ops.example"},
		{"ISSUER", "https://ops.example:65536"},
		{"ISSUER", "https://ops.example/?"},
		{"REDIRECT_URI", ""},
		{"REDIRECT_URI", "https://bot.example/cb#fragment"},
		{"REDIRECT_URI", "http://bot.example/cb"},
		{"REDIRECT_URI", "https://*.example/cb"},
		{"REDIRECT_URI", "https://bot.example/cb?%73tate=constant"},
		{"REDIRECT_URI", "https://bot.example\\@other.example/cb"},
		{"CLIENT_ID", ""},
		{"CLIENT_SECRET", "weak"},
	} {
		t.Run(test.field+"/"+test.value, func(t *testing.T) {
			t.Setenv("MCP_OAUTH_"+test.field, test.value)
			_, ok := GetMCPOAuthConfig()
			assert.False(t, ok)
		})
	}
}
