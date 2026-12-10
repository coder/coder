package testutil

import (
	"testing"

	"github.com/coder/coder/v2/coderd/util/namesgenerator"
)

// GetRandomName returns a random name with a unique suffix, truncated to 32
// characters to fit common name length limits in tests.
func GetRandomName(t testing.TB) string {
	t.Helper()
	return namesgenerator.UniqueName()
}

// GetRandomNameHyphenated is like GetRandomName but uses hyphens instead of
// underscores.
func GetRandomNameHyphenated(t testing.TB) string {
	t.Helper()
	return namesgenerator.UniqueNameWith("-")
}

type NameCaseOpts struct {
	Length      bool
	Periods     bool
	Underscores bool
	Terraform   bool
}

// Common name test cases.
func NameCases(allowed NameCaseOpts) []struct {
	Name  string
	Valid bool
} {
	return []struct {
		Name  string
		Valid bool
	}{
		// Simple alphanumeric.
		{"1", true},
		{"12", true},
		{"123", true},
		{"12345678901234567890", true},
		{"123456789012345678901", true},
		{"a", true},
		{"a1", true},
		{"a1b2", true},
		{"a1b2c3d4e5f6g7h8i9j0", true},
		{"a1b2c3d4e5f6g7h8i9j0k", true},
		{"aa", true},
		{"abc", true},
		{"abcdefghijklmnopqrst", true},
		{"abcdefghijklmnopqrstu", true},

		// Spaces.
		{"", false},
		{" ", false},
		{" a", false},
		{" a ", false},
		{" 1", false},
		{"1 ", false},
		{" aa", false},
		{"aa ", false},
		{" 12", false},
		{"12 ", false},
		{" a1", false},
		{"a1 ", false},
		{"a 1", false},
		{" abcdefghijklmnopqrstu", false},
		{"abcdefghijklmnopqrstu ", false},
		{" 123456789012345678901", false},
		{" a1b2c3d4e5f6g7h8i9j0k", false},
		{"a1b2c3d4e5f6g7h8i9j0k ", false},

		// Newlines, tabs, carriage returns.
		{"\n", false},
		{"\r", false},
		{"\t", false},
		{"\nbar", false},
		{"bar\n", false},
		{"bar\r", false},
		{"bar\t", false},
		{"foo\nbar", false},
		{"foo\rbar", false},
		{"foo\tbar", false},

		// Other non-alphanumeric.
		{"*", false},
		{"*foo", false},
		{"foo*", false},
		{"foo*bar", false},
		{"\\", false},
		{"\\foo", false},
		{"foo\\", false},
		{"foo\\bar", false},
		{"/", false},
		{"/foo", false},
		{"foo/", false},
		{"foo/bar", false},
		{"!", false},
		{"!foo", false},
		{"foo!", false},
		{"foo!bar", false},

		// Dots and dashes.
		{"wow-test", true},
		{"wow-this-test", true},
		{".bananas", false},
		{"bananas.", false},
		{"bananas..wow", false},
		{"-bananas", false},
		{"--bananas", false},
		{"bananas--", false},
		{"bananas--wow", false},

		// Underscores may be found in agent names and legacy workspace names.
		{"bananas_wow", allowed.Underscores},
		{"bananas_wow_wow_wow", allowed.Underscores},

		// Repeating underscores and dashes/underscores at the start/end may be
		// found in Terraform names, specifically agent names in precreated dev
		// containers that are not subject to the usual regex found in the
		// provisioner.
		{"bananas__wow", allowed.Terraform},
		{"_bananas", allowed.Terraform},
		{"__bananas", allowed.Terraform},
		{"bananas_", allowed.Terraform},
		{"bananas__", allowed.Terraform},
		{"bananas-", allowed.Terraform},
		{"bananas-_-wow", allowed.Terraform},

		// Periods may be found in host names.
		{"bananas.wow", allowed.Periods},
		{"dev.bananas.wow.alice", allowed.Periods},
		{"dev.bananas_wow.alice", allowed.Periods && allowed.Underscores},

		// Length > 32.
		{"123456789012345678901234567890123", allowed.Length},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", allowed.Length},
		{"123456789012345678901234567890123123456789012345678901234567890123", allowed.Length},
	}
}
