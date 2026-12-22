package appurl

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
)

// SubdomainProxyAPIKeyParam carries the encrypted API key that signs a browser
// in to a subdomain app. This needs to be a super unique query parameter
// because we don't want to conflict with query parameters that users may use.
//
//nolint:gosec // A query parameter name, not a credential.
const SubdomainProxyAPIKeyParam = "coder_application_connect_api_key_35e783"

const (
	// SignInHostnameLabel replaces the wildcard of an app hostname to form the
	// host that signs browsers in to that wildcard's subdomain apps. It
	// contains no "--", so it never parses as an app and no workspace can
	// serve content on it.
	SignInHostnameLabel = "coder-signin"
	// LogoutHostnameLabel is the deprecated logout host. It still redirects
	// to the dashboard.
	LogoutHostnameLabel = "coder-logout"
)

// IsReservedHostnameLabel reports whether label, a wildcard match of an app
// hostname pattern, names a host that Coder serves instead of an app.
func IsReservedHostnameLabel(label string) bool {
	return strings.EqualFold(label, SignInHostnameLabel) || strings.EqualFold(label, LogoutHostnameLabel)
}

// SignInHost returns the sign-in host of a wildcard app hostname, such as
// "coder-signin.apps.example.com:8443" for "*.apps.example.com:8443".
func SignInHost(wildcardHostname string) string {
	return strings.ToLower(strings.Replace(wildcardHostname, "*", SignInHostnameLabel, 1))
}

var (
	// nameRegex is the same as our UsernameRegex without the ^ and $.
	nameRegex = "[a-zA-Z0-9]+(?:-[a-zA-Z0-9]+)*"
	// Supports apps with and without agent name
	// Format: {PORT/APP_SLUG}[--{AGENT_NAME}]--{WORKSPACE_NAME}--{USERNAME}
	appURL = regexp.MustCompile(fmt.Sprintf(
		`^(?P<AppSlug>%[1]s)(?:--(?P<AgentName>%[1]s))?--(?P<WorkspaceName>%[1]s)--(?P<Username>%[1]s)$`,
		nameRegex))
	// PortRegex should not be able to be greater than 65535. In usage though, if a
	// user tries to use a greater port, the proxy will just block it and not cause
	// any issues. This is a good enough regex check.
	PortRegex = regexp.MustCompile(`^\d{4,5}s?$`)

	validHostnameLabelRegex = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

// SubdomainAppHost returns the URL of the apphost for subdomain based apps.
// It will omit the scheme.
//
// Arguments:
// apphost: Expected to contain a wildcard, example: "*.coder.com"
// accessURL: The access url for the deployment.
//
// Returns:
// 'apphost:port'
//
// For backwards compatibility and for "accessurl=localhost:0" purposes, we need
// to use the port from the accessurl if the apphost doesn't have a port.
// If the user specifies a port in the apphost, we will use that port instead.
func SubdomainAppHost(apphost string, accessURL *url.URL) string {
	if apphost == "" {
		return ""
	}

	if apphost != "" && accessURL.Port() != "" {
		// This should always parse if we prepend a scheme. We should add
		// the access url port if the apphost doesn't have a port specified.
		appHostU, err := url.Parse(fmt.Sprintf("https://%s", apphost))
		if err != nil || (err == nil && appHostU.Port() == "") {
			apphost += fmt.Sprintf(":%s", accessURL.Port())
		}
	}

	return apphost
}

// ApplicationURL is a parsed application URL hostname.
type ApplicationURL struct {
	Prefix        string
	AppSlugOrPort string
	AgentName     string
	WorkspaceName string
	Username      string
}

// String returns the application URL hostname without scheme. You will likely
// want to append a period and the base hostname.
func (a ApplicationURL) String() string {
	var appURL strings.Builder
	_, _ = appURL.WriteString(a.Prefix)
	_, _ = appURL.WriteString(a.AppSlugOrPort)
	if a.AgentName != "" {
		_, _ = appURL.WriteString("--")
		_, _ = appURL.WriteString(a.AgentName)
	}
	_, _ = appURL.WriteString("--")
	_, _ = appURL.WriteString(a.WorkspaceName)
	_, _ = appURL.WriteString("--")
	_, _ = appURL.WriteString(a.Username)
	return appURL.String()
}

// Path is a helper function to get the url path of the app if it is not served
// on a subdomain. In practice this is not really used because we use the chi
// `{variable}` syntax to extract these parts. For testing purposes and for
// completeness of this package, we include it.
func (a ApplicationURL) Path() string {
	if a.AgentName != "" {
		return fmt.Sprintf("/@%s/%s.%s/apps/%s", a.Username, a.WorkspaceName, a.AgentName, a.AppSlugOrPort)
	}
	return fmt.Sprintf("/@%s/%s/apps/%s", a.Username, a.WorkspaceName, a.AppSlugOrPort)
}

// PortInfo returns the port, protocol, and whether the AppSlugOrPort is a port or not.
func (a ApplicationURL) PortInfo() (uint, string, bool) {
	var (
		port     uint64
		protocol string
		isPort   bool
		err      error
	)

	if strings.HasSuffix(a.AppSlugOrPort, "s") {
		trimmed := strings.TrimSuffix(a.AppSlugOrPort, "s")
		port, err = strconv.ParseUint(trimmed, 10, 16)
		if err == nil {
			protocol = "https"
			isPort = true
		}
	} else {
		port, err = strconv.ParseUint(a.AppSlugOrPort, 10, 16)
		if err == nil {
			protocol = "http"
			isPort = true
		}
	}

	return uint(port), protocol, isPort
}

func (a *ApplicationURL) ChangePortProtocol(target string) ApplicationURL {
	newAppURL := *a
	port, protocol, isPort := a.PortInfo()
	if !isPort {
		return newAppURL
	}

	if target == protocol {
		return newAppURL
	}

	if target == "https" {
		newAppURL.AppSlugOrPort = fmt.Sprintf("%ds", port)
	}

	if target == "http" {
		newAppURL.AppSlugOrPort = fmt.Sprintf("%d", port)
	}

	return newAppURL
}

// ParseSubdomainAppURL parses an ApplicationURL from the given subdomain. If
// the subdomain is not a valid application URL hostname, returns a non-nil
// error. If the hostname is not a subdomain of the given base hostname, returns
// a non-nil error.
//
// Subdomains should be in the form:
//
//	({PREFIX}---)?{PORT{s?}/APP_SLUG}[--{AGENT_NAME}]--{WORKSPACE_NAME}--{USERNAME}
//
// Where agent name is:
//   - REQUIRED for ports: 8080--agent--workspace--user, 8080s--agent--workspace--user
//   - REQUIRED for previews: preview--0123abcd--agent--workspace--user, preview--8080--agent--workspace--user
//   - OPTIONAL for app slugs: myapp--workspace--user (agent name omitted)
//
// Examples:
//   - https://8080--main--dev--dean.hi.c8s.io (port with required agent)
//   - https://8080s--main--dev--dean.hi.c8s.io (port with required agent)
//   - https://app--dev--dean.hi.c8s.io (app slug, no agent name required)
//   - https://prefix---8080--main--dev--dean.hi.c8s.io (port with prefix)
//   - https://prefix---app--dev--dean.hi.c8s.io (app slug with prefix)
//
// The optional prefix is permitted to allow customers to put additional URL at
// the beginning of their application URL (i.e. if they want to simulate
// different subdomains on the same app/port).
//
// Prefix requires three hyphens at the end to separate it from the rest of the
// URL so we can add/remove segments in the future from the parsing logic.
func ParseSubdomainAppURL(subdomain string) (ApplicationURL, error) {
	var (
		prefixSegments = strings.Split(subdomain, "---")
		prefix         = ""
	)
	if len(prefixSegments) > 1 {
		prefix = strings.Join(prefixSegments[:len(prefixSegments)-1], "---") + "---"
		subdomain = prefixSegments[len(prefixSegments)-1]
	}

	if rest, ok := strings.CutPrefix(subdomain, PreviewSlugPrefix); ok {
		matches := appURL.FindStringSubmatch(rest)
		if matches != nil {
			slug := PreviewSlugPrefix + matches[appURL.SubexpIndex("AppSlug")]
			agentName := matches[appURL.SubexpIndex("AgentName")]
			if _, ok := ParsePreviewSlug(slug); ok && agentName != "" {
				return ApplicationURL{
					Prefix:        prefix,
					AppSlugOrPort: slug,
					AgentName:     agentName,
					WorkspaceName: matches[appURL.SubexpIndex("WorkspaceName")],
					Username:      matches[appURL.SubexpIndex("Username")],
				}, nil
			}
		}
	}

	matches := appURL.FindStringSubmatch(subdomain)
	if matches == nil {
		return ApplicationURL{}, xerrors.Errorf("invalid application url format: %q", subdomain)
	}

	appSlug := matches[appURL.SubexpIndex("AppSlug")]
	agentName := matches[appURL.SubexpIndex("AgentName")]

	// Agent name is optional for app slugs but required for ports
	if PortRegex.MatchString(appSlug) {
		if agentName == "" {
			return ApplicationURL{}, xerrors.Errorf("agent name is required for port-based URLs: %q", subdomain)
		}
	} else {
		agentName = ""
	}

	return ApplicationURL{
		Prefix:        prefix,
		AppSlugOrPort: appSlug,
		AgentName:     agentName,
		WorkspaceName: matches[appURL.SubexpIndex("WorkspaceName")],
		Username:      matches[appURL.SubexpIndex("Username")],
	}, nil
}

// HostnamesMatch returns true if the hostnames are equal, disregarding
// capitalization, extra leading or trailing periods, and ports.
func HostnamesMatch(a, b string) bool {
	a = strings.Trim(a, ".")
	b = strings.Trim(b, ".")

	aHost, _, err := net.SplitHostPort(a)
	if err != nil {
		aHost = a
	}
	bHost, _, err := net.SplitHostPort(b)
	if err != nil {
		bHost = b
	}

	return strings.EqualFold(aHost, bHost)
}

// ParseOrigin parses origin, an Origin header value, and reports whether it
// is an http or https origin with a host and nothing else: no userinfo, path,
// query, or fragment.
func ParseOrigin(origin string) (*url.URL, bool) {
	originURL, err := url.Parse(origin)
	if err != nil || (originURL.Scheme != "http" && originURL.Scheme != "https") || originURL.Host == "" {
		return nil, false
	}
	if origin != originURL.Scheme+"://"+originURL.Host {
		return nil, false
	}
	return originURL, true
}

// OriginOwnedBy reports whether origin, an Origin header value that
// ParseOrigin accepts, is a subdomain app host under pattern whose owner is
// username. Usernames compare case-insensitively, as they do in the
// database. When ownerID is set, a host that names its owner by ID also
// matches. A username that is itself an ID only matches hosts that use that
// ID. Preview hosts never match, because previews are kept apart from the
// owner's other apps.
func OriginOwnedBy(pattern *regexp.Regexp, origin, username string, ownerID uuid.UUID) bool {
	if pattern == nil {
		return false
	}
	originURL, ok := ParseOrigin(origin)
	if !ok {
		return false
	}
	subdomain, ok := ExecuteHostnamePattern(pattern, strings.ToLower(originURL.Host))
	if !ok {
		return false
	}
	originApp, err := ParseSubdomainAppURL(subdomain)
	if err != nil {
		return false
	}
	if _, ok := ParsePreviewSlug(originApp.AppSlugOrPort); ok {
		return false
	}
	if strings.EqualFold(originApp.Username, username) {
		return true
	}
	id, err := uuid.Parse(originApp.Username)
	return err == nil && ownerID != uuid.Nil && id == ownerID
}

// CompileHostnamePattern compiles a hostname pattern into a regular expression.
// A hostname pattern is a string that may contain a single wildcard character
// at the beginning. The wildcard character matches any number of hostname-safe
// characters excluding periods. The pattern is case-insensitive.
//
// The supplied pattern:
//   - must not start or end with a period
//   - must contain exactly one asterisk at the beginning
//   - must not contain any other wildcard characters
//   - must not contain any other characters that are not hostname-safe (including
//     whitespace)
//   - must contain at least two hostname labels/segments (i.e. "foo" or "*" are
//     not valid patterns, but "foo.bar" and "*.bar" are).
//
// The returned regular expression will match an entire hostname with optional
// trailing periods and whitespace. The first submatch will be the wildcard
// match.
func CompileHostnamePattern(pattern string) (*regexp.Regexp, error) {
	pattern = strings.ToLower(pattern)
	if strings.Contains(pattern, "http:") || strings.Contains(pattern, "https:") {
		return nil, xerrors.Errorf("hostname pattern must not contain a scheme: %q", pattern)
	}

	if strings.HasPrefix(pattern, ".") || strings.HasSuffix(pattern, ".") {
		return nil, xerrors.Errorf("hostname pattern must not start or end with a period: %q", pattern)
	}
	if strings.Count(pattern, ".") < 1 {
		return nil, xerrors.Errorf("hostname pattern must contain at least two labels/segments: %q", pattern)
	}
	if strings.Count(pattern, "*") != 1 {
		return nil, xerrors.Errorf("hostname pattern must contain exactly one asterisk: %q", pattern)
	}
	if !strings.HasPrefix(pattern, "*") {
		return nil, xerrors.Errorf("hostname pattern must only contain an asterisk at the beginning: %q", pattern)
	}

	// If there is a hostname:port, we only care about the hostname. For hostname
	// pattern reasons, we do not actually care what port the client is requesting.
	// Any port provided here is used for generating urls for the ui, not for
	// validation.
	hostname, _, err := net.SplitHostPort(pattern)
	if err == nil {
		pattern = hostname
	}

	for i, label := range strings.Split(pattern, ".") {
		if i == 0 {
			// We have to allow the asterisk to be a valid hostname label, so
			// we strip the asterisk (which is only on the first one).
			label = strings.TrimPrefix(label, "*")
			// Put an "a" at the start to stand in for the asterisk in the regex
			// test below. This makes `*.coder.com` become `a.coder.com` and
			// `*--prod.coder.com` become `a--prod.coder.com`.
			label = "a" + label
		}
		if !validHostnameLabelRegex.MatchString(label) {
			return nil, xerrors.Errorf("hostname pattern contains invalid label %q: %q", label, pattern)
		}
	}

	// Replace periods with escaped periods.
	regexPattern := strings.ReplaceAll(pattern, ".", "\\.")

	// Capture wildcard match.
	regexPattern = strings.Replace(regexPattern, "*", "([^.]+)", 1)

	// Allow trailing period.
	regexPattern += "\\.?"

	// Allow optional port number.
	regexPattern += "(:\\d+)?"

	// Allow leading and trailing whitespace.
	regexPattern = `^\s*` + regexPattern + `\s*$`

	return regexp.Compile(regexPattern)
}

// ExecuteHostnamePattern executes a pattern generated by CompileHostnamePattern
// and returns the wildcard match. If the pattern does not match the hostname,
// returns false.
func ExecuteHostnamePattern(pattern *regexp.Regexp, hostname string) (string, bool) {
	matches := pattern.FindStringSubmatch(hostname)
	if len(matches) < 2 {
		return "", false
	}

	return matches[1], true
}

// ConvertAppHostForCSP converts the wildcard host to a format accepted by CSP.
// For example *--apps.coder.com must become *.coder.com.  If there is no
// wildcard host, or it cannot be converted, return the base host.
func ConvertAppHostForCSP(host, wildcard string) string {
	if wildcard == "" {
		return host
	}
	parts := strings.Split(wildcard, ".")
	for i, part := range parts {
		if strings.Contains(part, "*") {
			// The wildcard can only be in the first section.
			if i != 0 {
				return host
			}
			parts[i] = "*"
		}
	}
	return strings.Join(parts, ".")
}
