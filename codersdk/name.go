package codersdk

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/util/namesgenerator"
)

var (
	UsernameValidRegex = regexp.MustCompile("^[a-zA-Z0-9]+(?:-[a-zA-Z0-9]+)*$")
	usernameReplace    = regexp.MustCompile("[^a-zA-Z0-9-]*")

	templateVersionName = regexp.MustCompile(`^[a-zA-Z0-9]+(?:[_.-]{1}[a-zA-Z0-9]+)*$`)
	templateDisplayName = regexp.MustCompile(`^[^\s](.*[^\s])?$`)

	underscoreNameValidRegex = regexp.MustCompile("^[a-zA-Z0-9]+(?:[_-][a-zA-Z0-9]+)*$")

	hostnameValidRegex = regexp.MustCompile("^[a-zA-Z0-9_](.?[a-zA-Z0-9_-])*$")

	agentNameRegex = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]*$`)
)

// UsernameFrom returns a best-effort username from the provided string.
//
// It first attempts to validate the incoming string, which will
// be returned if it is valid. It then will attempt to extract
// the username from an email address. If no success happens during
// these steps, a random username will be returned.
func UsernameFrom(str string) string {
	if valid := NameValid(str); valid == nil {
		return str
	}
	emailAt := strings.LastIndex(str, "@")
	if emailAt >= 0 {
		str = str[:emailAt]
	}
	str = usernameReplace.ReplaceAllString(str, "")
	if valid := NameValid(str); valid == nil {
		return str
	}
	return namesgenerator.NameDigitWith("-")
}

// NameValid returns whether the input string is a valid name.
// It is a generic validator for any name (user, workspace, template, role name, etc.).
func NameValid(str string) error {
	if len(str) > 32 {
		return xerrors.New("must be <= 32 characters")
	}
	if len(str) < 1 {
		return xerrors.New("must be >= 1 character")
	}
	// Avoid conflicts with routes like /templates/new and /groups/create.
	if str == "new" || str == "create" {
		return xerrors.Errorf("cannot use %q as a name", str)
	}
	matched := UsernameValidRegex.MatchString(str)
	if !matched {
		return xerrors.New("must be alphanumeric with hyphens")
	}
	return nil
}

// LegacyNameValid is a superset of NameValid that also allows underscores.
func LegacyNameValid(str string) error {
	if len(str) > 32 {
		return xerrors.New("must be <= 32 characters")
	}
	if len(str) < 1 {
		return xerrors.New("must be >= 1 character")
	}
	// Avoid conflicts with routes like /templates/new and /groups/create.
	if str == "new" || str == "create" {
		return xerrors.Errorf("cannot use %q as a name", str)
	}
	if !underscoreNameValidRegex.MatchString(str) {
		return xerrors.New("must be alphanumeric with hyphens and underscores")
	}
	return nil
}

// AgentNameValid returns whether the input string is a valid agent name.  This
// is less restrictive than the provisioner since precreated devcontainer agents
// retain Terraform labels, including underscores.  The components must exclude
// SSH syntax and doubled-hyphen delimiters.
func AgentNameValid(str string) error {
	if len(str) < 1 {
		return xerrors.New("must be >= 1 character")
	}
	if !agentNameRegex.MatchString(str) {
		return xerrors.New("must be alphanumeric with hyphens and underscores")
	}
	if strings.Contains(str, "--") {
		return xerrors.New("must not contain repeating dashes")
	}
	return nil
}

// HostnameValid is a superset of LegacyNameValid and AgentNameValid that also
// allows dots.
func HostnameValid(str string) error {
	if len(str) < 1 {
		return xerrors.New("must be >= 1 character")
	}
	if !hostnameValidRegex.MatchString(str) {
		return xerrors.New("must be alphanumeric with hyphens, underscores, and dots")
	}
	if strings.Contains(str, "--") {
		return xerrors.New("must not contain repeating dashes")
	}
	return nil
}

// OAuth2AppNameMaxBytes is the maximum UTF-8 byte length of an OAuth2
// application name.
const OAuth2AppNameMaxBytes = 64

// OAuth2AppNameValid returns whether the input string is a valid OAuth2
// application name: a non-empty string of at most OAuth2AppNameMaxBytes UTF-8
// bytes with no leading or trailing whitespace. Unlike NameValid, it allows
// spaces and other characters that appear in dynamically registered client
// names such as "VS Code Coder Extension".
func OAuth2AppNameValid(str string) error {
	if len(str) < 1 {
		return xerrors.New("must be >= 1 character")
	}
	if len(str) > OAuth2AppNameMaxBytes {
		return xerrors.Errorf("must be <= %d bytes", OAuth2AppNameMaxBytes)
	}
	if strings.TrimSpace(str) != str {
		return xerrors.New("must not have leading or trailing whitespace")
	}
	return nil
}

// TemplateVersionNameValid returns whether the input string is a valid template version name.
func TemplateVersionNameValid(str string) error {
	if len(str) > 64 {
		return xerrors.New("must be <= 64 characters")
	}
	matched := templateVersionName.MatchString(str)
	if !matched {
		return xerrors.New("must be alphanumeric with underscores and dots")
	}
	return nil
}

// DisplayNameValid returns whether the input string is a valid template display name.
func DisplayNameValid(str string) error {
	if len(str) == 0 {
		return nil // empty display_name is correct
	}
	if len(str) > 64 {
		return xerrors.New("must be <= 64 characters")
	}
	matched := templateDisplayName.MatchString(str)
	if !matched {
		return xerrors.New("must be alphanumeric with spaces")
	}
	return nil
}

// UserRealNameValid returns whether the input string is a valid real user name.
func UserRealNameValid(str string) error {
	if len(str) > 128 {
		return xerrors.New("must be <= 128 characters")
	}

	if strings.TrimSpace(str) != str {
		return xerrors.New("must not have leading or trailing whitespace")
	}
	return nil
}

// GroupNameValid returns whether the input string is a valid group name.
func GroupNameValid(str string) error {
	// We want to support longer names for groups to allow users to sync their
	// group names with their identity providers without manual mapping. Related
	// to: https://github.com/coder/coder/issues/15184
	limit := 255
	if len(str) > limit {
		return xerrors.New(fmt.Sprintf("must be <= %d characters", limit))
	}
	// Avoid conflicts with routes like /groups/new and /groups/create.
	if str == "new" || str == "create" {
		return xerrors.Errorf("cannot use %q as a name", str)
	}
	matched := UsernameValidRegex.MatchString(str)
	if !matched {
		return xerrors.New("must be alphanumeric with hyphens")
	}
	return nil
}

// NormalizeUserRealName normalizes a user name such that it will pass
// validation by UserRealNameValid. This is done to avoid blocking
// little  Bobby  Whitespace  from using Coder.
func NormalizeRealUsername(str string) string {
	s := strings.TrimSpace(str)
	if len(s) > 128 {
		s = s[:128]
	}
	return s
}
