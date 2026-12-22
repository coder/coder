package dynamicparameters

import (
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/testutil"
	previewtypes "github.com/coder/preview/types"
)

func TestMissingModules(t *testing.T) {
	t.Parallel()

	plan := func(calls string) []byte {
		return []byte(`{"configuration":{"root_module":{"module_calls":` + calls + `}}}`)
	}
	const (
		remoteCall = `{"ide":{"source":"registry.coder.com/coder/jetbrains/coder"}}`
		localCall  = `{"base":{"source":"./modules/base"}}`
		// Terraform installs this as local, but the renderer cannot resolve it
		// without a modules.json entry.
		windowsLocalCall = `{"base":{"source":".\\modules\\base"}}`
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
	// modules.json predates a module the plan now declares.
	unlisted := fstest.MapFS{
		"main.tf":                         file(""),
		".terraform/modules/modules.json": file(`{"Modules":[{"Key":"","Dir":"."}]}`),
	}
	malformed := fstest.MapFS{
		"main.tf":                         file(""),
		".terraform/modules/modules.json": file("not json"),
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
		{name: "remote module not in manifest", fsys: unlisted, plan: plan(remoteCall), expect: true},
		{name: "unreadable manifest", fsys: malformed, plan: plan(remoteCall), expect: true},
		{name: "local modules need no archive", fsys: noArchive, plan: plan(localCall), expect: false},
		{name: "windows separator local module without manifest", fsys: noArchive, plan: plan(windowsLocalCall), expect: true},
		{name: "windows separator local module in manifest", fsys: complete, plan: plan(windowsLocalCall), expect: false},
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

func TestRenderReportsMissingModules(t *testing.T) {
	t.Parallel()

	const parameter = `
data "coder_parameter" "region" {
  name    = "region"
  type    = "string"
  default = "us"
}
`
	tests := []struct {
		name    string
		mainTF  string
		missing bool
		expect  []string
	}{
		{
			// preview sees nothing wrong, so only coderd can report it.
			name:    "missing modules preview cannot see",
			mainTF:  parameter,
			missing: true,
			expect:  []string{"Module files not available"},
		},
		{
			// preview already reports the module, so no second warning.
			name:    "missing modules preview reports",
			mainTF:  parameter + `module "ide" { source = "registry.coder.com/coder/jetbrains/coder" }`,
			missing: true,
			expect:  []string{"Module not loaded. Did you run `terraform init`?"},
		},
		{
			name:   "no missing modules",
			mainTF: parameter,
			expect: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ownerID := uuid.New()
			r := &dynamicRenderer{
				data:           &loader{terraformValues: &database.TemplateVersionTerraformValue{}},
				templateFS:     fstest.MapFS{"main.tf": {Data: []byte(tc.mainTF)}},
				missingModules: tc.missing,
				ownerErrors:    make(map[uuid.UUID]error),
				currentOwner:   &previewtypes.WorkspaceOwner{ID: ownerID.String(), Groups: []string{}},
			}

			output, diags := r.Render(testutil.Context(t, testutil.WaitShort), ownerID, nil)
			require.NotNil(t, output)
			require.Len(t, output.Parameters, 1)

			var got []string
			for _, diag := range diags {
				if previewtypes.ExtractDiagnosticExtra(diag).Code == previewtypes.DiagnosticModuleNotLoaded {
					got = append(got, diag.Summary)
				}
			}
			require.Equal(t, tc.expect, got)
		})
	}
}
