package foundation

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/coder/coder/v2/codersdk"
)

// ReferenceScanLimits bounds the archives one output reference scan reads.
// Versions whose archives do not fit are reported as unresolved.
type ReferenceScanLimits struct {
	// MaxArchives is the number of distinct archives read.
	MaxArchives int
	// MaxBytes is the total size of the archives read.
	MaxBytes int64
}

// DefaultReferenceScanLimits keeps an impact request to a bounded amount of
// archive reading, however many template versions consume the foundation.
var DefaultReferenceScanLimits = ReferenceScanLimits{
	MaxArchives: 50,
	MaxBytes:    32 << 20,
}

// ConsumerVersion is a template version that may read a foundation's
// outputs.
type ConsumerVersion struct {
	TemplateID        uuid.UUID
	TemplateVersionID uuid.UUID
	// FileID is the archive the version was imported from, or uuid.Nil when
	// it is unknown.
	FileID uuid.UUID
	// FileSize is the size of the archive in bytes.
	FileSize int64
}

// ArchiveLoader returns the contents of the archive with the given file ID.
type ArchiveLoader func(ctx context.Context, fileID uuid.UUID) ([]byte, error)

// ChangedOutputNames returns the sorted names of the outputs whose planned
// change can break consumers. Removing an output, changing its type, or
// flipping its sensitivity breaks the contract consumers rely on, and an
// updated value, or one not known until Apply, may break consumers that
// depend on it. New outputs cannot break a consumer, so they are left out.
func ChangedOutputNames(changes []codersdk.FoundationOutputChange) []string {
	names := []string{}
	for _, change := range changes {
		breaking := slices.Contains(change.Actions, "delete") || change.TypeChanged || change.SensitivityChanged
		if breaking || change.AfterUnknown || slices.Contains(change.Actions, "update") {
			names = append(names, change.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// FindOutputReferences reports the consumer versions that may use any of the
// changed outputs, as FindMatchingOutputReferences does. It reads no archives
// when nothing changed.
func FindOutputReferences(ctx context.Context, versions []ConsumerVersion, changed []string, limits ReferenceScanLimits, load ArchiveLoader) ([]codersdk.FoundationOutputReference, error) {
	if len(changed) == 0 {
		return []codersdk.FoundationOutputReference{}, nil
	}
	return FindMatchingOutputReferences(ctx, versions, func(name string) bool {
		return slices.Contains(changed, name)
	}, limits, load)
}

// FindMatchingOutputReferences reports the consumer versions that may use an
// output whose name match accepts. It suits callers that cannot list the
// outputs up front, such as every output a foundation lacks. Each archive is
// scanned once, even when several versions share it, and at most limits worth
// of archives are read; versions beyond that, or whose archive cannot be
// loaded, are reported as unresolved without output names. Resolved versions
// that reference no matching output are left out. References keep the order
// of versions.
func FindMatchingOutputReferences(ctx context.Context, versions []ConsumerVersion, match func(name string) bool, limits ReferenceScanLimits, load ArchiveLoader) ([]codersdk.FoundationOutputReference, error) {
	references := []codersdk.FoundationOutputReference{}
	var (
		scanned        = map[uuid.UUID]OutputReferences{}
		seenVersions   = map[uuid.UUID]bool{}
		archivesRead   int
		archiveBytes   int64
		unresolvedScan = OutputReferences{Names: []string{}, Resolved: false}
	)
	for _, version := range versions {
		if seenVersions[version.TemplateVersionID] {
			continue
		}
		seenVersions[version.TemplateVersionID] = true

		result, ok := scanned[version.FileID]
		if !ok {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			switch {
			case version.FileID == uuid.Nil:
				result = unresolvedScan
			case archivesRead >= limits.MaxArchives || archiveBytes+version.FileSize > limits.MaxBytes:
				// The budget only shrinks, so caching this keeps later
				// versions with the same archive unresolved too.
				result = unresolvedScan
			default:
				archivesRead++
				archiveBytes += version.FileSize
				data, err := load(ctx, version.FileID)
				if err != nil {
					if ctxErr := ctx.Err(); ctxErr != nil {
						return nil, ctxErr
					}
					result = unresolvedScan
					break
				}
				result = ScanOutputReferences(data)
			}
			scanned[version.FileID] = result
		}

		names := filterNames(result.Names, match)
		if result.Resolved && len(names) == 0 {
			continue
		}
		references = append(references, codersdk.FoundationOutputReference{
			TemplateID:        version.TemplateID,
			TemplateVersionID: version.TemplateVersionID,
			OutputNames:       names,
			Resolved:          result.Resolved,
		})
	}
	return references, nil
}

// OutputReferences are the foundation outputs a template version's root
// module reads.
type OutputReferences struct {
	// Names are the keys read from the outputs or sensitive_outputs of a
	// coder_foundation data source, sorted.
	Names []string
	// Resolved is false when the module may read outputs that Names does not
	// list.
	Resolved bool
}

// ScanOutputReferences finds the outputs that the root module in a template
// version's tar archive reads from coder_foundation data sources, such as
// data.coder_foundation.current.outputs.namespace or
// data.coder_foundation.current.sensitive_outputs["database_url"]. It
// inspects HCL traversals in root .tf files rather than evaluating anything.
//
// The result is unresolved when the scan cannot rule out other references:
// the archive or a root .tf file cannot be read or parsed, the root module
// has .tf.json files or calls modules, an output is selected with a key that
// is not a literal, or the outputs object or the whole data source is passed
// somewhere else, such as a local, a function, or a for expression.
func ScanOutputReferences(archive []byte) OutputReferences {
	scan := referenceScan{names: map[string]struct{}{}, resolved: true}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			scan.resolved = false
			break
		}
		name, ok := normalizeEntryName(header.Name)
		// Terraform only reads regular files at the root as the root
		// module's configuration.
		if !ok || strings.Contains(name, "/") || header.Typeflag != tar.TypeReg {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".tf.json"):
			// JSON configuration embeds references in strings, which the
			// scan does not interpret.
			scan.resolved = false
		case strings.HasSuffix(name, ".tf"):
			content, err := io.ReadAll(reader)
			if err != nil {
				scan.resolved = false
				continue
			}
			scan.scanFile(name, content)
		}
	}
	return scan.result()
}

type referenceScan struct {
	names    map[string]struct{}
	resolved bool
}

func (s *referenceScan) scanFile(name string, content []byte) {
	file, diags := hclsyntax.ParseConfig(content, name, hcl.InitialPos)
	if diags.HasErrors() {
		s.resolved = false
		return
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		s.resolved = false
		return
	}
	for _, block := range body.Blocks {
		// A module can declare its own coder_foundation data source or
		// receive outputs as inputs, and the scan does not follow modules.
		if block.Type == "module" {
			s.resolved = false
		}
	}
	_ = hclsyntax.VisitAll(body, func(node hclsyntax.Node) hcl.Diagnostics {
		// The parser folds attribute access and literal indexes into the
		// traversal, so data.coder_foundation.x.outputs["key"] is a single
		// traversal. A key that is not a literal makes the traversal end at
		// outputs, inside an index expression.
		if expr, ok := node.(*hclsyntax.ScopeTraversalExpr); ok {
			s.scanTraversal(expr.Traversal)
		}
		return nil
	})
}

func (s *referenceScan) scanTraversal(traversal hcl.Traversal) {
	if len(traversal) < 3 || traversal.RootName() != "data" || traverseAttrName(traversal[1]) != "coder_foundation" {
		return
	}
	if _, ok := traversal[2].(hcl.TraverseAttr); !ok {
		return
	}
	rest := traversal[3:]
	// Skip the instance key of a data source with count or for_each.
	for len(rest) > 0 {
		if _, ok := rest[0].(hcl.TraverseIndex); !ok {
			break
		}
		rest = rest[1:]
	}
	if len(rest) == 0 {
		// The whole data source is passed on, so any output may be read.
		s.resolved = false
		return
	}
	switch traverseAttrName(rest[0]) {
	case "outputs", "sensitive_outputs":
	default:
		// Attributes like id, name, and template_ids do not depend on
		// outputs.
		return
	}
	if len(rest) == 1 {
		// The outputs object is passed on, so any output may be read.
		s.resolved = false
		return
	}
	switch step := rest[1].(type) {
	case hcl.TraverseAttr:
		s.names[step.Name] = struct{}{}
	case hcl.TraverseIndex:
		key := step.Key
		if !key.IsKnown() || key.IsNull() || key.Type() != cty.String {
			s.resolved = false
			return
		}
		s.names[key.AsString()] = struct{}{}
	default:
		s.resolved = false
	}
}

func (s *referenceScan) result() OutputReferences {
	names := slices.Sorted(maps.Keys(s.names))
	if names == nil {
		names = []string{}
	}
	return OutputReferences{Names: names, Resolved: s.resolved}
}

func traverseAttrName(step hcl.Traverser) string {
	switch step := step.(type) {
	case hcl.TraverseRoot:
		return step.Name
	case hcl.TraverseAttr:
		return step.Name
	default:
		return ""
	}
}

// filterNames returns the names that match accepts, sorted and without
// duplicates. It never returns nil.
func filterNames(names []string, match func(name string) bool) []string {
	result := []string{}
	for _, name := range names {
		if match(name) {
			result = append(result, name)
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}
