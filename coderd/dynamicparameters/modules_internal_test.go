package dynamicparameters

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestMissingModules(t *testing.T) {
	t.Parallel()

	plan := func(calls string) []byte {
		return []byte(`{"configuration":{"root_module":{"module_calls":` + calls + `}}}`)
	}
	const (
		remoteCall = `{"ide":{"source":"registry.coder.com/coder/jetbrains/coder"}}`
		localCall  = `{"base":{"source":"./modules/base"}}`
		// A local module may call a remote one, which only the archive carries.
		nestedRemote = `{"base":{"source":"./modules/base","module":{"module_calls":{"ide":{"source":"registry.coder.com/coder/jetbrains/coder"}}}}}`
		manifest     = `{"Modules":[{"Key":"","Dir":"."},{"Key":"base","Dir":"modules/base"},{"Key":"ide","Dir":".terraform/modules/ide"},{"Key":"base.ide","Dir":".terraform/modules/base.ide"}]}`
	)
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	complete := fstest.MapFS{
		"main.tf":                             file(""),
		"modules/base/main.tf":                file(""),
		".terraform/modules/modules.json":     file(manifest),
		".terraform/modules/ide/main.tf":      file(""),
		".terraform/modules/base.ide/main.tf": file(""),
		".terraform/coder/lockfiles/lock.hcl": file(""),
	}
	// The module was skipped for size: modules.json lists it, but its
	// directory was never archived.
	skipped := fstest.MapFS{
		"main.tf":                         file(""),
		".terraform/modules/modules.json": file(manifest),
	}
	// No module archive at all, or an archive with only the lock file.
	noArchive := fstest.MapFS{
		"main.tf":              file(""),
		"modules/base/main.tf": file(""),
	}

	tests := []struct {
		name   string
		fsys   fstest.MapFS
		plan   []byte
		expect bool
	}{
		{name: "remote module present", fsys: complete, plan: plan(remoteCall), expect: false},
		{name: "remote module archive missing", fsys: noArchive, plan: plan(remoteCall), expect: true},
		{name: "remote module skipped from archive", fsys: skipped, plan: plan(remoteCall), expect: true},
		{name: "local modules need no archive", fsys: noArchive, plan: plan(localCall), expect: false},
		{name: "remote module nested under local present", fsys: complete, plan: plan(nestedRemote), expect: false},
		{name: "remote module nested under local missing", fsys: noArchive, plan: plan(nestedRemote), expect: true},
		{name: "no plan falls back to diagnostics", fsys: noArchive, plan: nil, expect: false},
		{name: "unreadable plan falls back to diagnostics", fsys: noArchive, plan: []byte("not json"), expect: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.expect, missingModules(tc.fsys, tc.plan))
		})
	}
}
