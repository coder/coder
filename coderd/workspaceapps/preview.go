package workspaceapps

import (
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/workspaceapps/appurl"
	"github.com/coder/coder/v2/coderd/x/previewhost"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/site"
)

// servePreview serves a request to a preview host. previewhost checks the
// request and wraps the writer, so every response coderd writes carries the
// preview policy, and proxyWorkspaceApp applies the same policy to proxied
// responses, WebSocket upgrades included.
func (s *Server) servePreview(rw http.ResponseWriter, r *http.Request, host string, middlewares []func(http.Handler) http.Handler) {
	// Overwrite any client-supplied X-Forwarded-Host so it never leaks to the
	// previewed server or influences downstream host lookups.
	if len(r.Header.Values(httpapi.XForwardedHostHeader)) > 0 {
		r.Header.Set(httpapi.XForwardedHostHeader, host)
	}

	rw, app, refusal := s.PreviewHosts.Prepare(rw, r, host)
	if refusal != nil {
		writePreviewError(rw, r, s.DashboardURL, refusal.Status, refusal.Description)
		return
	}

	// The smuggled API key sets a cookie on the whole app wildcard, which a
	// preview must never do.
	if r.URL.Query().Has(appurl.SubdomainProxyAPIKeyParam) {
		writePreviewError(rw, r, s.DashboardURL, http.StatusBadRequest, "Previews sign in only from the dashboard.")
		return
	}

	// Prepare already refused page loads, so a sign-in never runs as the
	// top-level document.
	if r.URL.Query().Has(previewhost.SignInParam) {
		s.signInPreview(rw, r, host)
		return
	}

	token, ok := ResolveRequest(rw, r, ResolveRequestOptions{
		Logger:              s.Logger,
		Cookies:             s.cookies,
		CookieCfg:           s.CookiesConfig,
		SignedTokenProvider: s.SignedTokenProvider,
		DashboardURL:        s.DashboardURL,
		PathAppBaseURL:      s.AccessURL,
		AppHostname:         s.Hostname,
		AppRequest: Request{
			AccessMethod:      AccessMethodSubdomain,
			BasePath:          "/",
			UsernameOrID:      app.Username,
			WorkspaceNameOrID: app.WorkspaceName,
			AgentNameOrID:     app.AgentName,
			AppSlugOrPort:     app.AppSlugOrPort,
		},
		AppPath:              r.URL.Path,
		AppQuery:             r.URL.RawQuery,
		PreviewSessionCookie: s.PreviewHosts.SessionCookieName(),
	})
	if !ok {
		return
	}

	// Previews never get the app's CORS handling, so ModifyResponse strips
	// any CORS headers the preview server sends.
	chi.Chain(middlewares...).HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		s.proxyWorkspaceApp(rw, r, *token, r.URL.Path, app)
	}).ServeHTTP(rw, r)
}

// signInPreview trades coderd's sign-in payload for a session cookie
// on this preview host only, then reloads the page without the payload.
func (s *Server) signInPreview(rw http.ResponseWriter, r *http.Request, host string) {
	ctx := r.Context()
	var payload PreviewSignInPayload
	err := jwtutils.Decrypt(ctx, s.APIKeyEncryptionKeycache, r.URL.Query().Get(previewhost.SignInParam), &payload)
	// The whole host is compared: a host:port split would read text after a
	// ":" in the payload's host as a port.
	if err == nil && !strings.EqualFold(payload.Host, host) {
		err = xerrors.Errorf("payload is for host %q", payload.Host)
	}
	if err != nil {
		s.Logger.Debug(ctx, "invalid preview sign-in", slog.Error(err))
		writePreviewError(rw, r, s.DashboardURL, http.StatusBadRequest, "This preview sign-in is invalid or expired. Reopen the preview from Coder.")
		return
	}

	http.SetCookie(rw, s.PreviewHosts.SessionCookie(payload.APIKey, s.CookiesConfig))

	// Like originLocalURL, but RawPath keeps the request's escaping, such as
	// a %2F inside a name, so the preview reloads at exactly its path.
	redirectURL := &url.URL{
		Path:    "/" + strings.TrimLeft(r.URL.Path, `/\`),
		RawPath: "/" + strings.TrimLeft(r.URL.EscapedPath(), `/\`),
	}
	redirectURL.RawQuery, _ = stripQueryParam(r.URL.RawQuery, previewhost.SignInParam)
	rw.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(rw, r, redirectURL.String(), http.StatusSeeOther)
}

func writePreviewError(rw http.ResponseWriter, r *http.Request, dashboardURL *url.URL, status int, description string) {
	site.RenderStaticErrorPage(rw, r, site.ErrorPageData{
		Status:      status,
		Title:       http.StatusText(status),
		Description: description,
		Actions:     []site.Action{{URL: dashboardURL.String(), Text: "Back to site"}},
	})
}

// previewSignInNeeded is what a preview host's signed-out page posts to the
// dashboard that frames it. The dashboard accepts it only from the preview
// frame's origin and window, and then signs the preview in.
const previewSignInNeeded = "coder-preview-sign-in-needed"

// writePreviewSignedOut answers a preview request that has no session.
func writePreviewSignedOut(rw http.ResponseWriter, r *http.Request, dashboardURL *url.URL) {
	// JSEscapeString escapes quotes, <, > and &, so its strings are safe in a
	// quoted script string.
	message := `"` + template.JSEscapeString(previewSignInNeeded) + `"`
	dashboardOrigin := `"` + template.JSEscapeString(dashboardURL.Scheme+"://"+dashboardURL.Host) + `"`
	site.RenderStaticErrorPage(rw, r, site.ErrorPageData{
		Status: http.StatusUnauthorized,
		Title:  http.StatusText(http.StatusUnauthorized),
		Description: "<p>Reopen this preview from Coder to sign in again.</p>" +
			"<script>window.top.postMessage(" + message + ", " + dashboardOrigin + ")</script>",
		RenderDescriptionMarkdown: true,
		Actions:                   []site.Action{{URL: dashboardURL.String(), Text: "Back to site"}},
	})
}

func writeFromOtherPreview(rw http.ResponseWriter, r *http.Request, dashboardURL *url.URL) {
	writePreviewError(rw, r, dashboardURL, previewhost.FromOtherPreviewRefusal.Status, previewhost.FromOtherPreviewRefusal.Description)
}

func writeInvalidPreviewHostname(rw http.ResponseWriter, r *http.Request, dashboardURL *url.URL) {
	site.RenderStaticErrorPage(rw, r, site.ErrorPageData{
		Status:      http.StatusBadRequest,
		Title:       "Invalid Application URL",
		Description: "Could not parse subdomain application URL.",
		Actions:     []site.Action{{URL: dashboardURL.String(), Text: "Back to site"}},
	})
}

// hasPreviewSessionCookie reports whether r carries the preview host's session
// cookie.
func (s *Server) hasPreviewSessionCookie(r *http.Request) bool {
	// On HTTPS deployments only the __Host- name is checked so a sibling
	// subdomain cannot toss an unprefixed Domain cookie to lock out other apps.
	name := "__Host-" + codersdk.PreviewSessionTokenCookie
	if s.PreviewHosts != nil {
		name = s.PreviewHosts.SessionCookieName()
	}
	_, err := r.Cookie(name)
	return err == nil
}
