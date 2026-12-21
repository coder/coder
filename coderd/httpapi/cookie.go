package httpapi

import (
	"net/textproto"
	"strings"

	"github.com/coder/coder/v2/codersdk"
)

// hostPrefixedCookies is matched with and without the __Host- prefix, because
// a browser can still send __Host- cookies after the host prefix setting is
// turned off.
var hostPrefixedCookies = func() map[string]struct{} {
	m := map[string]struct{}{}
	for _, name := range codersdk.HostPrefixedCookies() {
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
		unprefixed := strings.TrimPrefix(name, "__Host-")
		_, isHostPrefixed := hostPrefixedCookies[unprefixed]
		if isHostPrefixed ||
			name == codersdk.PathAppSessionTokenCookie ||
			// This uses a prefix check because the subdomain cookie is unique
			// per workspace proxy and is based on a hash of the workspace proxy
			// subdomain hostname. See the workspaceapps package for more
			// details.
			strings.HasPrefix(name, codersdk.SubdomainAppSessionTokenCookie) ||
			// Preview hosts use the __Host- name over HTTPS and the plain
			// name over HTTP, so strip both.
			unprefixed == codersdk.PreviewSessionTokenCookie ||
			name == codersdk.SignedAppTokenCookie {
			continue
		}
		cookies = append(cookies, part)
	}
	return strings.Join(cookies, "; ")
}
