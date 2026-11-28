package common

import (
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// One operator-registered client. Metadata and redirect targets must never
// depend on an inbound Host, forwarded header or client-supplied URL.
type MCPOAuthConfig struct {
	Issuer       string
	ClientID     string
	RedirectURI  string
	ClientSecret string `json:"-"`
}

var mcpOAuthClientID = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,128}$`)

func GetMCPOAuthConfig() (MCPOAuthConfig, bool) {
	issuer := os.Getenv("MCP_OAUTH_ISSUER")
	callback := os.Getenv("MCP_OAUTH_REDIRECT_URI")
	client := os.Getenv("MCP_OAUTH_CLIENT_ID")
	secret := os.Getenv("MCP_OAUTH_CLIENT_SECRET")
	if !mcpOAuthClientID.MatchString(client) || strings.ContainsAny(issuer, "?#") {
		return MCPOAuthConfig{}, false
	}
	if _, ok := parseMCPOAuthEndpoint(issuer); !ok {
		return MCPOAuthConfig{}, false
	}
	origin, err := NormalizeOrigin(issuer)
	if err != nil || !SessionCookieSecure || !slices.Contains(SessionCookieTrustedURLs, origin) || len(SessionSecret) < 32 {
		return MCPOAuthConfig{}, false
	}
	u, ok := parseMCPOAuthEndpoint(callback)
	if !ok {
		return MCPOAuthConfig{}, false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || query.Has("code") || query.Has("state") || query.Has("error") || query.Has("iss") ||
		query.Has("error_description") || query.Has("error_uri") {
		return MCPOAuthConfig{}, false
	}
	if secret != "" && (len(secret) < 32 || len(secret) > 512 ||
		strings.IndexFunc(secret, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0) {
		return MCPOAuthConfig{}, false
	}
	return MCPOAuthConfig{Issuer: origin, ClientID: client, RedirectURI: callback, ClientSecret: secret}, true
}

func parseMCPOAuthEndpoint(raw string) (*url.URL, bool) {
	if len(raw) == 0 || len(raw) > 2048 || strings.ContainsAny(raw, "\\#*") ||
		strings.IndexFunc(raw, func(r rune) bool { return r < 0x21 || r > 0x7e }) >= 0 {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	if host != "localhost" && net.ParseIP(host) == nil && !IsValidTrustedRedirectDomain(host) {
		return nil, false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return nil, false
		}
	}
	return u, true
}
