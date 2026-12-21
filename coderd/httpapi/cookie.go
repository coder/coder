package httpapi

import (
	"net/textproto"
	"strings"

	"github.com/coder/coder/v2/codersdk"
)

// Names in strippedFlowCookies are matched with and without the __Host- prefix.
var strippedFlowCookies = func() map[string]struct{} {
	m := map[string]struct{}{
		codersdk.OAuthConvertCookie: {},
	}
	for _, name := range codersdk.OAuth2FlowCookies() {
		m[name] = struct{}{}
	}
	return m
}()

// StripCoderCookies removes the session token from the cookie header provided.
func StripCoderCookies(header string) string {
	header = textproto.TrimString(header)
	cookies := []string{}

	var part string
	for len(header) > 0 { // continue since we have rest
		part, header, _ = strings.Cut(header, ";")
		part = textproto.TrimString(part)
		if part == "" {
			continue
		}
		name, _, _ := strings.Cut(part, "=")
		// A browser can still hold __Host- cookies after the host prefix
		// setting is turned off, so match names with and without the prefix.
		trimmed := strings.TrimPrefix(name, "__Host-")
		_, isFlowCookie := strippedFlowCookies[trimmed]
		if trimmed == codersdk.SessionTokenCookie ||
			isFlowCookie ||
			name == codersdk.PathAppSessionTokenCookie ||
			// This uses a prefix check because the subdomain cookie is unique
			// per workspace proxy and is based on a hash of the workspace proxy
			// subdomain hostname. See the workspaceapps package for more
			// details.
			strings.HasPrefix(name, codersdk.SubdomainAppSessionTokenCookie) ||
			// Preview hosts use the __Host- name over HTTPS and the plain
			// name over HTTP, so strip both.
			trimmed == codersdk.PreviewSessionTokenCookie ||
			name == codersdk.SignedAppTokenCookie {
			continue
		}
		cookies = append(cookies, part)
	}
	return strings.Join(cookies, "; ")
}
