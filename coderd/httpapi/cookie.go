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

// IsReservedCookieName reports whether a workspace app is forbidden from setting name.
// Unlike request filtering, responses reserve the coder_ and mcp_oauth2_ namespaces.
func IsReservedCookieName(name string) bool {
	name = strings.TrimPrefix(name, "__Host-")
	_, isFlowCookie := strippedFlowCookies[name]
	return strings.HasPrefix(name, "coder_") || strings.HasPrefix(name, "mcp_oauth2_") ||
		name == codersdk.SessionTokenCookie || isFlowCookie
}

// StripCoderCookies removes Coder authentication cookies from a request Cookie header.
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
		_, isFlowCookie := strippedFlowCookies[strings.TrimPrefix(name, "__Host-")]
		if name == codersdk.SessionTokenCookie ||
			isFlowCookie ||
			name == codersdk.PathAppSessionTokenCookie ||
			// This uses a prefix check because the subdomain cookie is unique
			// per workspace proxy and is based on a hash of the workspace proxy
			// subdomain hostname. See the workspaceapps package for more
			// details.
			strings.HasPrefix(name, codersdk.SubdomainAppSessionTokenCookie) ||
			// Preview hosts use the __Host- name over HTTPS and the plain
			// name over HTTP, so strip both.
			strings.TrimPrefix(name, "__Host-") == codersdk.PreviewSessionTokenCookie ||
			name == codersdk.SignedAppTokenCookie {
			continue
		}
		cookies = append(cookies, part)
	}
	return strings.Join(cookies, "; ")
}
