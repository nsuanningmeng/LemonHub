package router

import (
	"embed"
	"html"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// WebAssets holds the embedded dashboard frontend assets.
type WebAssets struct {
	BuildFS   embed.FS
	IndexPage []byte
	// Embedded HTML before optional operator-configured analytics injection.
	AuthIndexPage []byte
}

// These documents handle passwords, authorization codes or OAuth state.
func isBrowserLoginPath(requestPath string) bool {
	p := strings.ToLower(path.Clean(requestPath))
	switch p {
	case "/sign-in", "/otp", "/sign-up", "/register", "/forgot-password", "/reset", "/user/reset", "/oauth":
		return true
	}
	return strings.HasPrefix(p, "/oauth/")
}

// indexTitleRegexp matches the static <title>…</title> in the embedded index
// HTML; indexMetaTitleRegexp matches the <meta name="title" content="…"> tag.
// Both are rewritten per request so the browser shows the correct site name on
// first paint (see renderIndexHTML).
var (
	indexTitleRegexp = regexp.MustCompile(`(?is)<title>.*?</title>`)
	// Matches the WHOLE <meta name="title" …> tag, including its closing `>`/`/>`,
	// so the replacement emits a complete, well-formed tag (never a dangling
	// `content="…"` fragment) regardless of how the build output self-closes it.
	indexMetaTitleRegexp = regexp.MustCompile(`(?is)<meta\s+name="title"\s+content="[^"]*"\s*/?>`)
)

func SetWebRouter(router *gin.Engine, assets WebAssets) {
	frontendFS := common.EmbedFolder(assets.BuildFS, "web/dist")

	compress := gzip.Gzip(gzip.DefaultCompression)
	router.Use(func(c *gin.Context) {
		if !middleware.IsFrontendBuildAsset(frontendFS, c.Request.URL.Path) {
			compress(c)
		}
	})
	router.Use(middleware.GlobalWebRateLimit(frontendFS))
	router.Use(middleware.Cache())
	router.Use(middleware.ServeFrontendFiles(frontendFS))
	router.NoRoute(func(c *gin.Context) {
		if rejectUnmatchedMCPEndpoint(c) {
			return
		}
		c.Set(middleware.RouteTagKey, "web")
		if strings.HasPrefix(c.Request.RequestURI, "/v1") || strings.HasPrefix(c.Request.RequestURI, "/api") || strings.HasPrefix(c.Request.RequestURI, "/assets") {
			controller.RelayNotFound(c)
			return
		}
		index := assets.IndexPage
		if isBrowserLoginPath(c.Request.URL.Path) {
			c.Header("Cache-Control", "no-store")
			c.Header("Referrer-Policy", "no-referrer")
			index = assets.AuthIndexPage
			if len(index) == 0 {
				c.Status(http.StatusServiceUnavailable)
				return
			}
		} else {
			c.Header("Cache-Control", "no-cache")
		}
		// The injected title is per-Host, so a shared cache must key on Host —
		// otherwise domain A's title HTML could be served to domain B.
		c.Writer.Header().Add("Vary", "Host")
		// The embedded FS routes "/" (and every SPA path) here, so this is the
		// single place every HTML entry point is served — inject the per-domain
		// site name into the title before sending.
		c.Data(http.StatusOK, "text/html; charset=utf-8", renderIndexHTML(c, index))
	})
}

// renderIndexHTML injects the resolved site name into the static index HTML's
// <title> (and matching <meta name="title">) so the browser tab shows the correct
// site name on first paint instead of flashing the build-time default ("LemonHub")
// until client JS fetches /api/status. For a white-label sub-site the site's own
// name is used; otherwise the configured system name. The response is served
// no-cache (see the NoRoute handler), so per-domain titles are never cached across
// domains. Returns the bytes unchanged when no name is available.
func renderIndexHTML(c *gin.Context, index []byte) []byte {
	name := strings.TrimSpace(resolveSiteName(c))
	if name == "" {
		return index
	}
	escaped := html.EscapeString(name)
	titleTag := []byte("<title>" + escaped + "</title>")
	metaTag := []byte(`<meta name="title" content="` + escaped + `" />`)
	// ReplaceAllFunc (vs ReplaceAll) avoids $-template expansion, so a site name
	// containing '$' is injected verbatim.
	out := indexTitleRegexp.ReplaceAllFunc(index, func([]byte) []byte { return titleTag })
	out = indexMetaTitleRegexp.ReplaceAllFunc(out, func([]byte) []byte { return metaTag })
	return out
}

// resolveSiteName returns the white-label sub-site's name for the current request
// (resolved by middleware.SiteResolver from the Host header), falling back to the
// configured system name or the built-in frontend branding.
func resolveSiteName(c *gin.Context) string {
	if site := middleware.GetRequestSite(c); site != nil {
		if name := strings.TrimSpace(site.Name); name != "" {
			return name
		}
	}
	// Match the frontend's stock-brand fallback without changing server settings.
	if strings.TrimSpace(common.SystemName) == common.DefaultSystemName {
		return ""
	}
	return common.SystemName
}
