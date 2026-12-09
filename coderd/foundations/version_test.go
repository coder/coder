package foundations_test

import (
	"archive/tar"
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/testutil"
)

func TestCheckVersionFiles(t *testing.T) {
	t.Parallel()

	const (
		tarType = "application/x-tar"
		zipType = "application/zip"
	)
	resource := `resource "null_resource" "network" {}` + "\n"
	output := `output "subnet" { value = "10.0.0.0/24" }` + "\n"

	for _, tc := range []struct {
		name string
		file database.File
		// wantVariables are the variables the refusal names, and
		// wantInvalid is true when the files are refused as unreadable.
		// The files are accepted when neither is set. wantReason is what
		// the reason of such a refusal holds.
		wantVariables []string
		wantInvalid   bool
		wantReason    string
	}{
		{
			name: "NoVariable",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"main.tf":    resource,
				"outputs.tf": output,
			})},
		},
		{
			// A variable of a module that the files call is set by the
			// files, not by a caller.
			name: "VariableOfACalledModule",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"main.tf":               `module "zone" { source = "./modules/zone" }` + "\n",
				"modules/zone/main.tf":  resource,
				"modules/zone/input.tf": `variable "name" { type = string }` + "\n",
			})},
		},
		{
			name: "VariableWithDefault",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"main.tf": resource + `variable "region" { default = "eu" }` + "\n",
			})},
			wantVariables: []string{"region"},
		},
		{
			name: "VariableWithoutDefault",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"main.tf": resource + `variable "region" { type = string }` + "\n",
			})},
			wantVariables: []string{"region"},
		},
		{
			// Terraform reads a variable from a JSON file as well.
			name: "VariableInJSON",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"main.tf":           resource,
				"variables.tf.json": `{"variable": {"region": {"default": "eu"}}}` + "\n",
			})},
			wantVariables: []string{"region"},
		},
		{
			name: "VariablesInDeclarationOrder",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"a.tf": `variable "zone" {}` + "\n" + `variable "account" {}` + "\n",
				"b.tf": `variable "region" {}` + "\n",
			})},
			wantVariables: []string{"zone", "account", "region"},
		},
		{
			name: "NotTerraform",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"main.tf": `resource "null_resource" {` + "\n",
			})},
			wantInvalid: true,
		},
		{
			name:        "NotAnArchive",
			file:        database.File{Mimetype: tarType, Data: []byte("not a tar archive")},
			wantInvalid: true,
		},
		{
			name: "VariableInFileWithTwoDots",
			file: database.File{Mimetype: tarType, Data: testutil.CreateTar(t, map[string]string{
				"main.tf":  resource,
				"vars..tf": `variable "region" {}` + "\n",
			})},
			wantInvalid: true,
			wantReason:  `"vars..tf"`,
		},
		{
			name: "VariableBehindTwoDotsZip",
			file: database.File{Mimetype: zipType, Data: testutil.CreateZip(t, map[string]string{
				"main.tf":        resource,
				"sub/../vars.tf": `variable "region" {}` + "\n",
			})},
			wantInvalid: true,
			wantReason:  `"sub/../vars.tf"`,
		},
		{
			name:        "EntryNotLocal",
			file:        database.File{Mimetype: tarType, Data: tarInOrder(t, [2]string{"/main.tf", resource})},
			wantInvalid: true,
			wantReason:  `"/main.tf"`,
		},
		{
			// The unpacking fails at the second entry. The reason names it
			// by its path in the archive.
			name: "FileAndDirectoryOfOneName",
			file: database.File{Mimetype: tarType, Data: tarInOrder(t,
				[2]string{"network", resource},
				[2]string{"network/main.tf", resource},
			)},
			wantInvalid: true,
			wantReason:  " network:",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			cacheDir := t.TempDir()

			err := foundations.CheckVersionFiles(ctx, testutil.Logger(t), cacheDir, tc.file)
			switch {
			case tc.wantInvalid:
				var invalid foundations.VersionFilesInvalidError
				require.ErrorAs(t, err, &invalid)
				require.NotEmpty(t, invalid.Reason)
				require.Contains(t, invalid.Reason, tc.wantReason)
				require.NotContains(t, invalid.Reason, cacheDir)
			case tc.wantVariables != nil:
				var variables foundations.VersionVariablesError
				require.ErrorAs(t, err, &variables)
				require.Equal(t, tc.wantVariables, variables.Names)
			default:
				require.NoError(t, err)
			}

			// The files do not stay behind.
			entries, err := os.ReadDir(cacheDir)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
}

// tarInOrder returns a tar archive of the files, each a name and its
// content, in the given order and with no entries for their directories.
func tarInOrder(t *testing.T, files ...[2]string) []byte {
	t.Helper()

	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for _, file := range files {
		require.NoError(t, writer.WriteHeader(&tar.Header{
			Name: file[0],
			Size: int64(len(file[1])),
			Mode: 0o644,
		}))
		_, err := writer.Write([]byte(file[1]))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	return buffer.Bytes()
}
