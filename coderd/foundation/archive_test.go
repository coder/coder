package foundation_test

import (
	"archive/tar"
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/foundation"
)

type tarEntry struct {
	name     string
	content  string
	typeflag byte
}

func buildTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()

	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		header := &tar.Header{
			Name:     entry.name,
			Mode:     0o644,
			Typeflag: typeflag,
		}
		if typeflag == tar.TypeReg {
			header.Size = int64(len(entry.content))
		}
		require.NoError(t, writer.WriteHeader(header))
		if typeflag == tar.TypeReg {
			_, err := writer.Write([]byte(entry.content))
			require.NoError(t, err)
		}
	}
	require.NoError(t, writer.Close())
	return buf.Bytes()
}

const (
	maxArchiveBytes = 1 << 20
	mainTF          = `
terraform {
  required_providers {
    kubernetes = {
      source = "hashicorp/kubernetes"
    }
  }
}

output "namespace" {
  value = "shared"
}
`
)

func TestValidateArchive(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		entries []tarEntry
		// errPath is the path the error must name. Empty means the archive
		// is valid.
		errPath string
		// errContains must appear in the error when errPath is not enough
		// to tell rejections apart.
		errContains string
	}{
		{
			name: "RootModule",
			entries: []tarEntry{
				{name: "main.tf", content: mainTF},
				{name: ".terraform.lock.hcl", content: "# lock"},
				{name: "outputs.tf.json", content: `{"output": {"cidr": {"value": "10.0.0.0/8"}}}`},
				{name: "README.md", content: "docs"},
			},
		},
		{
			name: "NestedModules",
			entries: []tarEntry{
				{name: "main.tf", content: mainTF},
				{name: "modules/", typeflag: tar.TypeDir},
				{name: "modules/network/", typeflag: tar.TypeDir},
				// Terraform ignores backend blocks and state files outside
				// the root module.
				{name: "modules/network/main.tf", content: `terraform { backend "s3" {} }`},
				{name: "modules/network/terraform.tfstate", content: "{}"},
			},
		},
		{
			name: "LeadingDotSlash",
			entries: []tarEntry{
				{name: "./main.tf", content: mainTF},
			},
		},
		{
			name: "Empty",
		},
		{
			name: "RootState",
			entries: []tarEntry{
				{name: "main.tf", content: mainTF},
				{name: "terraform.tfstate", content: "{}"},
			},
			errPath: "terraform.tfstate",
		},
		{
			name: "RootStateWithDotSlash",
			entries: []tarEntry{
				{name: "./custom.tfstate", content: "{}"},
			},
			errPath: "custom.tfstate",
		},
		{
			name: "RootStateBackup",
			entries: []tarEntry{
				{name: "terraform.tfstate.backup", content: "{}"},
			},
			errPath: "terraform.tfstate.backup",
		},
		{
			name: "TerraformDirectory",
			entries: []tarEntry{
				{name: "main.tf", content: mainTF},
				{name: ".terraform/", typeflag: tar.TypeDir},
			},
			errPath: ".terraform/",
		},
		{
			name: "TerraformDirectoryImpliedByFile",
			entries: []tarEntry{
				{name: ".terraform/terraform.tfstate", content: "{}"},
			},
			errPath: ".terraform/",
		},
		{
			name: "NestedTerraformDirectory",
			entries: []tarEntry{
				{name: "modules/network/.terraform/modules/modules.json", content: "{}"},
			},
			errPath: "modules/network/.terraform/",
		},
		{
			name: "BackendBlock",
			entries: []tarEntry{
				{name: "main.tf", content: mainTF},
				{name: "backend.tf", content: "terraform {\n  backend \"s3\" {\n    bucket = \"state\"\n  }\n}\n"},
			},
			errPath:     "backend.tf",
			errContains: `"backend"`,
		},
		{
			name: "CloudBlock",
			entries: []tarEntry{
				{name: "main.tf", content: "terraform {\n  cloud {\n    organization = \"acme\"\n  }\n}\n"},
			},
			errPath:     "main.tf",
			errContains: `"cloud"`,
		},
		{
			name: "BackendBlockJSON",
			entries: []tarEntry{
				{name: "backend.tf.json", content: `{"terraform": {"backend": {"local": {"path": "state"}}}}`},
			},
			errPath:     "backend.tf.json",
			errContains: `"backend"`,
		},
		{
			name: "BackendBlockInSecondTerraformBlock",
			entries: []tarEntry{
				{name: "main.tf", content: mainTF + "\nterraform {\n  backend \"local\" {}\n}\n"},
			},
			errPath:     "main.tf",
			errContains: `"backend"`,
		},
		{
			name: "UnparsableRootFile",
			entries: []tarEntry{
				{name: "main.tf", content: "terraform {"},
			},
			errPath:     "main.tf",
			errContains: "could not be parsed",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := foundation.ValidateArchive(buildTar(t, tc.entries...), maxArchiveBytes)
			if tc.errPath == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.True(t, foundation.IsArchiveError(err), "error must reject the archive: %v", err)
			var archiveErr *foundation.ArchiveError
			require.ErrorAs(t, err, &archiveErr)
			require.Equal(t, tc.errPath, archiveErr.Path)
			require.Contains(t, err.Error(), tc.errPath)
			if tc.errContains != "" {
				require.Contains(t, err.Error(), tc.errContains)
			}
		})
	}
}

func TestValidateArchiveLimits(t *testing.T) {
	t.Parallel()

	t.Run("NotTar", func(t *testing.T) {
		t.Parallel()

		err := foundation.ValidateArchive(bytes.Repeat([]byte("not a tar archive "), 64), maxArchiveBytes)
		require.True(t, foundation.IsArchiveError(err), "error must reject the archive: %v", err)
		require.Contains(t, err.Error(), "not a valid tar file")
	})

	t.Run("ArchiveTooLarge", func(t *testing.T) {
		t.Parallel()

		data := buildTar(t, tarEntry{name: "main.tf", content: mainTF})
		err := foundation.ValidateArchive(data, int64(len(data)-1))
		require.True(t, foundation.IsArchiveError(err), "error must reject the archive: %v", err)
		require.Contains(t, err.Error(), "byte limit")
	})
}
