package tfparse

import (
	"io/fs"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"golang.org/x/exp/maps"
	"golang.org/x/xerrors"
)

// referenceSourcesSchema matches the root module blocks whose expressions a
// workspace tag can reach.
var referenceSourcesSchema = &hcl.BodySchema{
	Blocks: []hcl.BlockHeaderSchema{
		{Type: "data", LabelNames: []string{"type", "name"}},
		{Type: "locals"},
	},
}

// workspaceTagsAttributesSchema matches the attributes of a
// coder_workspace_tags data source that decide which tags it sets.
var workspaceTagsAttributesSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "tags"},
		{Name: "count"},
		{Name: "for_each"},
	},
}

var parameterDefaultSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{{Name: "default"}},
}

// WorkspaceTagDataSourceReferences returns the data sources of type
// dataSourceType that the coder_workspace_tags data sources in the root
// module of fsys reference, sorted, such as "data.coder_foundation.current".
// References are followed through locals and coder_parameter defaults, but
// not into child modules. It inspects HCL traversals rather than evaluating
// anything, so it finds references that only matter for some inputs. Invalid
// files and blocks are skipped: Terraform rejects them, so the module can't
// be imported anyway, and evaluating it reports the errors.
func WorkspaceTagDataSourceReferences(fsys fs.FS, dataSourceType string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, xerrors.Errorf("read root module: %w", err)
	}

	var (
		parser     = hclparse.NewParser()
		locals     = map[string]hcl.Expression{}
		parameters = map[string]hcl.Expression{}
		pending    []hcl.Expression
	)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		var parse func(src []byte, filename string) (*hcl.File, hcl.Diagnostics)
		switch {
		case strings.HasSuffix(name, ".tf"):
			parse = parser.ParseHCL
		case strings.HasSuffix(name, ".tf.json"):
			parse = parser.ParseJSON
		default:
			continue
		}
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, xerrors.Errorf("read %s: %w", name, err)
		}
		file, diags := parse(src, name)
		if diags.HasErrors() {
			continue
		}
		content, _, diags := file.Body.PartialContent(referenceSourcesSchema)
		if diags.HasErrors() {
			continue
		}
		for _, block := range content.Blocks {
			switch block.Type {
			case "locals":
				attrs, diags := block.Body.JustAttributes()
				if diags.HasErrors() {
					continue
				}
				for localName, attr := range attrs {
					locals[localName] = attr.Expr
				}
			case "data":
				switch block.Labels[0] {
				case "coder_workspace_tags":
					tags, _, diags := block.Body.PartialContent(workspaceTagsAttributesSchema)
					if diags.HasErrors() {
						continue
					}
					for _, attr := range tags.Attributes {
						pending = append(pending, attr.Expr)
					}
				case "coder_parameter":
					parameter, _, diags := block.Body.PartialContent(parameterDefaultSchema)
					if diags.HasErrors() {
						continue
					}
					if attr, ok := parameter.Attributes["default"]; ok {
						parameters[block.Labels[1]] = attr.Expr
					}
				}
			}
		}
	}

	var (
		found    = map[string]struct{}{}
		followed = map[string]struct{}{}
	)
	// follow queues the expression a reference resolves to, once, so cycles
	// between locals end.
	follow := func(sources map[string]hcl.Expression, name, reference string) {
		expr, ok := sources[name]
		if !ok {
			return
		}
		if _, ok := followed[reference]; ok {
			return
		}
		followed[reference] = struct{}{}
		pending = append(pending, expr)
	}
	for len(pending) > 0 {
		expr := pending[0]
		pending = pending[1:]
		for _, traversal := range expr.Variables() {
			names := traversalNames(traversal)
			switch {
			case len(names) >= 2 && names[0] == "data" && names[1] == dataSourceType:
				found[strings.Join(names[:min(len(names), 3)], ".")] = struct{}{}
			case len(names) >= 2 && names[0] == "local":
				follow(locals, names[1], strings.Join(names[:2], "."))
			case len(names) >= 3 && names[0] == "data" && names[1] == "coder_parameter":
				follow(parameters, names[2], strings.Join(names[:3], "."))
			}
		}
	}

	references := maps.Keys(found)
	slices.Sort(references)
	return references, nil
}

// traversalNames returns the names a traversal starts with: its root and the
// attributes that directly follow it, up to the first index or splat.
func traversalNames(traversal hcl.Traversal) []string {
	names := make([]string, 0, len(traversal))
	for _, step := range traversal {
		switch step := step.(type) {
		case hcl.TraverseRoot:
			names = append(names, step.Name)
		case hcl.TraverseAttr:
			names = append(names, step.Name)
		default:
			return names
		}
	}
	return names
}
