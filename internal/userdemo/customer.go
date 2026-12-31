// Package userdemo runs a bounded set of customer requests through the same
// site router, authentication and authorization used by a customer browser.
// Note: .agents/notes/implemented/architecture/2026-12-31-user-demo.md
package userdemo

import (
	"bytes"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/model"
)

const Path = "/demo/request"

type retailEntry struct {
	Origin string `json:"origin"`
	Site   string `json:"site"`
}

func (e retailEntry) valid() bool {
	origin, err := common.NormalizeOrigin(e.Origin)
	return err == nil && origin == e.Origin && strings.HasPrefix(origin, "https://") &&
		e.Site != model.SitePlatform && validSite(domain.Retail, e.Site)
}

// Personal customers sign in on their own origin. The platform may discover
// that site's public address, but cannot send credentials or select a URL.
func serveRetailEntry(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, 128), &in) != nil || in.Action != "retail_entry" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	entry := retailEntry{Origin: common.SessionCookieTrustedURLs[0], Site: common.RetailSiteKey()}
	site, err := model.SiteByPath(model.DB.WithContext(r.Context()), entry.Site)
	if err != nil || !entry.valid() || site.Kind != model.SiteRetail || site.Status != "active" || site.OrganizationID != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	raw, err := common.Marshal(entry)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

type request struct {
	Action string            `json:"action"`
	Site   string            `json:"site"`
	Handle string            `json:"handle"`
	ID     int               `json:"id"`
	Body   common.RawMessage `json:"body"`
}

type delivery struct {
	Request   request
	IP        string
	Language  string
	UserAgent string
	Access    string
}

// The browser chooses an operation, never a URL, request method or headers.
func (r request) route(owner string) (method, path string) {
	if owner != domain.Enterprise {
		return "", ""
	}
	switch r.Action {
	case "encryption":
		return http.MethodGet, "api/user/login/encryption-key"
	case "login":
		return http.MethodPost, "api/user/login"
	case "verify":
		return http.MethodPost, "api/user/login/verify"
	case "activate":
		return http.MethodPost, "api/organization/activate"
	case "logout":
		return http.MethodPost, "api/user/auth/logout"
	case "session":
		return http.MethodGet, "api/user/self"
	case "overview":
		return http.MethodGet, "api/organization/overview"
	case "models":
		return http.MethodGet, "api/user/models"
	case "keys":
		return http.MethodGet, "api/token/?page_size=100"
	case "create":
		return http.MethodPost, "api/token/"
	case "delete":
		if r.ID > 0 {
			return http.MethodDelete, "api/token/" + strconv.Itoa(r.ID)
		}
	}
	return "", ""
}

func (r request) anonymous() bool {
	switch r.Action {
	case "encryption", "login", "verify", "activate":
		return true
	}
	return false
}

func validSite(owner, site string) bool {
	key, err := model.NormalizeSitePath(site)
	if err != nil || key != site {
		return false
	}
	return owner == domain.Retail && key == common.RetailSiteKey() ||
		owner == domain.Enterprise && key != common.RetailSiteKey() && key != model.SitePlatform
}

func Customer(owner string, public http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mesh.Peer(r.Context()) != domain.Platform || len(common.SessionCookieTrustedURLs) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if owner == domain.Retail {
			serveRetailEntry(w, r)
			return
		}
		var d delivery
		if common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, 128<<10), &d) != nil ||
			!validSite(owner, d.Request.Site) || net.ParseIP(d.IP) == nil ||
			d.Request.anonymous() != (d.Access == "") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		method, path := d.Request.route(owner)
		if path == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		origin := common.SessionCookieTrustedURLs[0]
		req, err := http.NewRequestWithContext(r.Context(), method, origin+common.SitePath(d.Request.Site)+path, bytes.NewReader(d.Request.Body))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		req.RequestURI = req.URL.RequestURI()
		req.RemoteAddr = net.JoinHostPort(d.IP, "0")
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", d.UserAgent)
		req.Header.Set("Accept-Language", d.Language)
		if d.Access != "" {
			req.Header.Set("Authorization", "Bearer "+d.Access)
		}
		public.ServeHTTP(w, req)
	})
}
