// Package foundation holds logic shared by the foundation API handlers and
// the provisioner server: archive validation for foundation versions, the
// encoding of output snapshots, and the rules for foundation builds and their
// Terraform state.
package foundation

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
)

// ArchiveError explains why a foundation archive was rejected. Path names the
// offending file or directory when there is one.
type ArchiveError struct {
	Path   string
	Reason string
}

func (e *ArchiveError) Error() string {
	if e.Path == "" {
		return e.Reason
	}
	return fmt.Sprintf("%s: %s", e.Path, e.Reason)
}

// IsArchiveError reports whether err rejects the archive's contents, as
// opposed to an internal failure.
func IsArchiveError(err error) bool {
	var archiveErr *ArchiveError
	return errors.As(err, &archiveErr)
}

// ValidateArchive checks the tar archive of a foundation version before it is
// saved. Coder owns foundation state, so the archive must not bring its own:
//
//   - Root-level Terraform state (*.tfstate, *.tfstate.backup) would become
//     the starting state of the first Apply.
//   - A .terraform directory anywhere carries cached backend configuration
//     and state.
//   - A backend or cloud block in a root .tf or .tf.json file moves state out
//     of Coder entirely.
//
// Child modules may contain anything, since Terraform ignores their state
// files and backend blocks. maxBytes bounds both the archive and the sum of
// its entries, so a small archive cannot expand without limit.
func ValidateArchive(data []byte, maxBytes int64) error {
	if int64(len(data)) > maxBytes {
		return &ArchiveError{Reason: fmt.Sprintf("archive is %d bytes, more than the %d byte limit", len(data), maxBytes)}
	}

	var expanded int64
	reader := tar.NewReader(bytes.NewReader(data))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return &ArchiveError{Reason: fmt.Sprintf("archive is not a valid tar file: %s", err)}
		}

		expanded += header.Size
		if expanded > maxBytes {
			return &ArchiveError{Reason: fmt.Sprintf("archive expands to more than the %d byte limit", maxBytes)}
		}

		name, ok := normalizeEntryName(header.Name)
		if !ok {
			continue
		}
		if err := checkEntry(name, header, reader, maxBytes); err != nil {
			return err
		}
	}
}

// normalizeEntryName returns the slash separated path that an entry extracts
// to, relative to the archive root. It reports false for entries the
// provisioner skips on extraction.
func normalizeEntryName(name string) (string, bool) {
	// The provisioner does not extract entries that escape the archive root.
	if strings.Contains(name, "..") {
		return "", false
	}
	name = path.Clean(strings.TrimLeft(name, "/"))
	if name == "." || name == "" {
		return "", false
	}
	return name, true
}

func checkEntry(name string, header *tar.Header, reader io.Reader, maxBytes int64) error {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		// Directories are implied by the paths of the files inside them, so
		// check every component and not just directory entries.
		isDir := i < len(parts)-1 || header.Typeflag == tar.TypeDir
		if isDir && strings.EqualFold(part, ".terraform") {
			return &ArchiveError{
				Path:   strings.Join(parts[:i+1], "/") + "/",
				Reason: "archives must not contain a .terraform directory, since Coder manages Terraform state and plugins for foundations",
			}
		}
	}

	// Only regular files at the root are read by Terraform as the root
	// module's configuration and state. The tar reader reports the legacy
	// regular file type as TypeReg, and the provisioner skips other types.
	if len(parts) != 1 || header.Typeflag != tar.TypeReg {
		return nil
	}

	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".tfstate"), strings.HasSuffix(lower, ".tfstate.backup"):
		return &ArchiveError{
			Path:   name,
			Reason: "archives must not contain Terraform state files, since Coder manages state for foundations",
		}
	case strings.HasSuffix(lower, ".tf.json"):
		content, err := io.ReadAll(io.LimitReader(reader, maxBytes))
		if err != nil {
			return &ArchiveError{Path: name, Reason: fmt.Sprintf("could not be read: %s", err)}
		}
		file, diags := hcljson.Parse(content, name)
		return checkBackend(name, file, diags)
	case strings.HasSuffix(lower, ".tf"):
		content, err := io.ReadAll(io.LimitReader(reader, maxBytes))
		if err != nil {
			return &ArchiveError{Path: name, Reason: fmt.Sprintf("could not be read: %s", err)}
		}
		file, diags := hclsyntax.ParseConfig(content, name, hcl.InitialPos)
		return checkBackend(name, file, diags)
	}
	return nil
}

var (
	terraformBlockSchema = &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "terraform"}},
	}
	backendBlockSchema = &hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{
			{Type: "backend", LabelNames: []string{"type"}},
			{Type: "cloud"},
		},
	}
)

// checkBackend rejects a root module file whose terraform block configures a
// backend or HCP Terraform. Files that cannot be parsed are rejected too,
// since their backend configuration cannot be verified and Terraform would
// fail on them anyway.
func checkBackend(name string, file *hcl.File, diags hcl.Diagnostics) error {
	if diags.HasErrors() {
		return &ArchiveError{Path: name, Reason: fmt.Sprintf("could not be parsed: %s", diags.Error())}
	}
	content, _, diags := file.Body.PartialContent(terraformBlockSchema)
	if diags.HasErrors() {
		return &ArchiveError{Path: name, Reason: fmt.Sprintf("could not be parsed: %s", diags.Error())}
	}
	for _, block := range content.Blocks {
		inner, _, diags := block.Body.PartialContent(backendBlockSchema)
		if diags.HasErrors() {
			return &ArchiveError{Path: name, Reason: fmt.Sprintf("could not be parsed: %s", diags.Error())}
		}
		if len(inner.Blocks) > 0 {
			return &ArchiveError{
				Path:   name,
				Reason: fmt.Sprintf("the terraform block must not configure %q, since Coder manages state for foundations", inner.Blocks[0].Type),
			}
		}
	}
	return nil
}
