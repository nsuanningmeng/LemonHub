package middleware

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

var defaultTrustedProxyCIDRs = []string{
	"127.0.0.0/8",
	"::1",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"fc00::/7",
}

func ConfigureTrustedProxies(engine *gin.Engine) error {
	rawTrustedProxies := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES"))
	if rawTrustedProxies == "" {
		log.Print("WARNING: TRUSTED_PROXIES is unset or blank; trusting loopback, RFC 1918, and IPv6 ULA proxy addresses for compatibility. Set TRUSTED_PROXIES=none to trust no proxies, or configure explicit proxy IPs/CIDRs to replace these defaults.")
	}
	networks, err := trustedProxyNetworks(rawTrustedProxies)
	if err != nil {
		return err
	}
	var cidrs []string
	for _, network := range networks {
		cidrs = append(cidrs, network.String())
	}
	return engine.SetTrustedProxies(cidrs)
}

// Parse once when registering the HTTP middleware, never from client-supplied
// headers. The MCP endpoint specifically requires an explicit proxy list for TLS
// termination, while Gin retains its historic fallback for client IP inference.
func trustedProxyNetworks(raw string) ([]*net.IPNet, error) {
	parts := strings.Split(raw, ",")
	if raw == "" {
		parts = defaultTrustedProxyCIDRs
	}
	if strings.EqualFold(raw, "none") {
		return nil, nil
	}
	var networks []*net.IPNet
	for _, part := range parts {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		if strings.EqualFold(entry, "none") {
			return nil, errors.New("TRUSTED_PROXIES=none must be used alone")
		}
		if ip := net.ParseIP(entry); ip != nil {
			ones := 128
			if v4 := ip.To4(); v4 != nil {
				ip, ones = v4, 32
			}
			networks = append(networks, &net.IPNet{IP: ip, Mask: net.CIDRMask(ones, ones)})
			continue
		}
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid TRUSTED_PROXIES: %w", err)
		}
		networks = append(networks, network)
	}
	if len(networks) == 0 {
		return nil, errors.New("TRUSTED_PROXIES does not contain an IP address or CIDR")
	}
	return networks, nil
}
