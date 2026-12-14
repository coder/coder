package previewhost

import (
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"

	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/codersdk"
)

// Refusal is why a preview host refuses a request: the status and the
// sentence its error page shows. The caller renders the page.
type Refusal struct {
	Status      int
	Description string
}

// FromOtherPreviewRefusal refuses a request that FromOtherPreview reports.
var FromOtherPreviewRefusal = Refusal{
	Status:      http.StatusForbidden,
	Description: "Preview pages cannot send requests to other apps.",
}

// Prepare checks a request to a preview host of h before the caller resolves
// a ticket for it. It returns the writer that every later response must go
// through, so each one carries h's policy, and the app that host names. When
// it refuses the request, it returns the refusal instead, which the caller
// writes through the returned writer.
func (h *Hosts) Prepare(rw http.ResponseWriter, r *http.Request, host string) (http.ResponseWriter, appurl.ApplicationURL, *Refusal) {
	rw = h.Wrap(rw)

	// A service worker outlives the page that registered it, so it could
	// keep answering on this host after the port or files change. Browsers
	// send this header only for service worker scripts.
	if r.Header.Get("Service-Worker") == "script" {
		return rw, appurl.ApplicationURL{}, &Refusal{Status: http.StatusForbidden, Description: "Preview pages cannot register service workers."}
	}

	if FromOtherPreview(h.pattern, r, host) {
		refusal := FromOtherPreviewRefusal
		return rw, appurl.ApplicationURL{}, &refusal
	}

	app, _, err := h.Parse(host)
	if err != nil {
		return rw, appurl.ApplicationURL{}, &Refusal{Status: http.StatusBadRequest, Description: "This is not a valid preview address."}
	}

	// A preview loaded as the top-level page has no wrapper to keep it on
	// its own host, so it is refused. Fetch metadata is missing from
	// non-browser clients and from plain-HTTP origins other than localhost,
	// so a request without it is treated as a page load. Chromium sends no
	// fetch metadata with a WebSocket handshake, which never loads a page.
	dest := r.Header.Get("Sec-Fetch-Dest")
	if dest == "document" || (dest == "" && !httpapi.IsWebsocketUpgrade(r)) {
		description := "Previews open only inside a Coder chat. Open this preview from its chat."
		if dest == "" && h.scheme == "http" && !isLocalhostName(host) {
			description = "Previews need an HTTPS access URL."
		}
		return rw, appurl.ApplicationURL{}, &Refusal{Status: http.StatusForbidden, Description: description}
	}
	return rw, app, nil
}

// WrapProxy makes proxy apply h's policy to every response it proxies before
// proxy's own ModifyResponse runs. It also strips upstream Set-Cookie headers
// targeting Coder preview or app cookies so a preview server cannot clear or
// replace them. ReverseProxy writes a WebSocket upgrade response to the
// hijacked connection, where the writer from Prepare never sees it. Call
// WrapProxy after setting proxy.ModifyResponse.
func (h *Hosts) WrapProxy(proxy *httputil.ReverseProxy) {
	next := proxy.ModifyResponse
	proxy.ModifyResponse = func(r *http.Response) error {
		h.ApplyPolicy(r.Header)
		stripReservedSetCookies(r.Header, h.SessionCookieName())
		if next == nil {
			return nil
		}
		return next(r)
	}
}

func stripReservedSetCookies(header http.Header, sessionCookieName string) {
	cookies := header.Values("Set-Cookie")
	if len(cookies) == 0 {
		return
	}
	header.Del("Set-Cookie")
	for _, line := range cookies {
		if !isReservedPreviewCookie(line, sessionCookieName) {
			header.Add("Set-Cookie", line)
		}
	}
}

func isReservedPreviewCookie(line, sessionCookieName string) bool {
	pair, _, _ := strings.Cut(line, ";")
	name, _, _ := strings.Cut(pair, "=")
	name = strings.TrimSpace(name)
	return name == sessionCookieName ||
		name == HostSessionCookieName ||
		name == codersdk.PreviewSessionTokenCookie ||
		name == codersdk.SignedAppTokenCookie
}

// FromOtherPreview reports whether r's Origin is a preview host of this server
// other than host. pattern is the server's app wildcard pattern.
//
// A browser sets Origin, so a preview page cannot forge it. The browser also
// adds the user's cookies for the target, so the request would act as the
// user. The preview CSP already blocks these requests. This check also
// refuses them where a browser does not enforce the CSP. Only this server's
// pattern identifies its preview hosts, so previews on other servers, such as
// workspace proxies, rely on their CSP. Callers check every app request, with
// or without preview hosts, because an open preview page keeps running after
// previews are turned off.
func FromOtherPreview(pattern *regexp.Regexp, r *http.Request, host string) bool {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.Host == "" || pattern == nil || appurl.HostnamesMatch(origin.Host, host) {
		return false
	}
	_, _, ok := appurl.ParsePreviewHostname(pattern, origin.Host)
	return ok
}

// isLocalhostName reports whether host, with or without a port, is localhost
// or a subdomain of it, the only plain-HTTP hosts that browsers send fetch
// metadata to. A preview host is never an IP address.
func isLocalhostName(host string) bool {
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	host = strings.ToLower(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}
