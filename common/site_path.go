package common

import (
	"net/url"
	"strings"
	"sync/atomic"
)

var registeredRetailPath atomic.Value

// SetRetailSitePath receives the validated, unescaped key from the site registry.
func SetRetailSitePath(path string) {
	registeredRetailPath.Store(path)
}

func RetailSiteKey() string {
	if key, ok := registeredRetailPath.Load().(string); ok && key != "" {
		return key
	}
	return "retail"
}

func RetailSitePath() string {
	return SitePath(RetailSiteKey())
}

func SitePath(key string) string {
	return "/" + url.PathEscape(key) + "/"
}

// SiteURL joins a configured public base, a registered site key and a local
// route. The caller escapes individual route parameters before passing them.
func SiteURL(base, key, route string) string {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(base, "#") || key == "" {
		return ""
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	prefix := SitePath(key)
	path = strings.TrimSuffix(path, strings.TrimSuffix(prefix, "/"))
	u.Path, u.RawPath = "", ""
	return u.String() + path + prefix + strings.TrimLeft(route, "/")
}

func RetailSiteURL(base, route string) string {
	return SiteURL(base, RetailSiteKey(), route)
}
