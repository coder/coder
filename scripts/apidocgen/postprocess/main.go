package main

import (
	"bufio"
	"bytes"
	"flag"
	"log"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/scripts/atomicwrite"
	"github.com/coder/coder/v2/scripts/docgenenv"
)

const (
	apiSubdir    = "reference/api"
	apiIndexFile = "index.md"
	// apiIndexBody is the index page content below its front matter and the
	// generated-content banner. The front matter comes from the index overlay
	// (see writeDocs) so the index mirrors the manifest like every other
	// generated page.
	apiIndexBody = `Get started with the Coder API:

## Quickstart

Generate a token on your Coder deployment by visiting:

` + "````txt" + `
https://coder.example.com/settings/tokens
` + "````" + `

List your workspaces

` + "````sh" + `
# CLI
curl https://coder.example.com/api/v2/workspaces?q=owner:me \
-H "Coder-Session-Token: <your-token>"
` + "````" + `

## Use cases

See some common [use cases](../../reference/index.md#use-cases) for the REST API.

## Request size limits

An endpoint that accepts a request body reads at most 4 MiB of it, unless it
sets a limit of its own.
An endpoint that sets its own limit declares ` + "`413`" + ` in this reference and
names the limit in the description, so the per-endpoint page is where to look
one up. A few endpoints answer ` + "`413`" + ` for a reason other than the size of
the request body, and their descriptions say so.

A body that exceeds the limit that applies to it is answered with
` + "`413 Payload Too Large`" + `, and the response names the limit it exceeded:

` + "````json" + `
{
  "message": "Request body too large.",
  "detail": "Maximum request body size is 4194304 bytes."
}
` + "````" + `

The limits are fixed. There is no deployment option that raises them.

## Permissions

An endpoint that checks a permission names it in its description, such as "Requires permission to update the workspace."
Built-in roles, organization roles, custom roles, and sharing all grant permissions, so the descriptions don't list the roles that hold each one.
To find the roles that hold a permission, call ` + "`GET /api/v2/users/roles`" + ` for site-wide roles or ` + "`GET /api/v2/organizations/{organization}/members/roles`" + ` for organization roles.
Each role in the response lists its permissions as ` + "`resource_type`" + ` and ` + "`action`" + ` pairs.
Neither response includes the ` + "`member`" + ` role, which every user holds, or the ` + "`organization-member`" + ` and ` + "`organization-service-account`" + ` roles, which organization members and service accounts hold.
[API key scopes](../api-key-scopes.md) lists a subset of the same resources and actions, and [Groups and roles](../../admin/users/groups-roles.md) summarizes what each built-in role allows.

## Sections

<children>
  This page is rendered on https://coder.com/docs/reference/api. Refer to the other documents in the ` + "`api/`" + ` directory.
</children>
`
)

var (
	docsDirectory  string
	inMdFileSingle string
	overlaysFile   string

	sectionSeparator     = []byte("<!-- APIDOCGEN: BEGIN SECTION -->\n")
	nonAlphanumericRegex = regexp.MustCompile(`[^a-z0-9 ]+`)
)

func main() {
	log.Println("Postprocess API docs")

	flag.StringVar(&docsDirectory, "docs-directory", "../../docs", "Path to Coder docs directory")
	flag.StringVar(&inMdFileSingle, "in-md-file-single", "", "Path to single Markdown file, output from widdershins.js")
	flag.StringVar(&overlaysFile, "overlays", "postprocess/overlays.yml", "Path to the overlays file with the page metadata for the REST API index and sections")
	flag.Parse()

	if inMdFileSingle == "" {
		flag.Usage()
		log.Fatal("missing value for in-md-file-single")
	}

	sections, err := loadMarkdownSections()
	if err != nil {
		log.Fatal("can't load markdown sections: ", err)
	}

	overlays, err := docgenenv.LoadOverlays(overlaysFile)
	if err != nil {
		log.Fatal("can't load overlays: ", err)
	}

	err = prepareDocsDirectory()
	if err != nil {
		log.Fatal("can't prepare docs directory: ", err)
	}

	err = writeDocs(sections, overlays)
	if err != nil {
		log.Fatal("can't write docs directory: ", err)
	}

	log.Println("Done")
}

func loadMarkdownSections() ([][]byte, error) {
	log.Printf("Read the md-file-single: %s", inMdFileSingle)
	mdFile, err := os.ReadFile(inMdFileSingle)
	if err != nil {
		return nil, xerrors.Errorf("can't read the md-file-single: %w", err)
	}
	log.Printf("Read %dB", len(mdFile))

	sections := bytes.Split(mdFile, sectionSeparator)
	if len(sections) < 2 {
		return nil, xerrors.Errorf("At least 1 section is expected: %w", err)
	}
	sections = sections[1:] // Skip the first element which is the empty byte array
	log.Printf("Loaded %d sections", len(sections))
	return sections, nil
}

func prepareDocsDirectory() error {
	log.Println("Prepare docs directory")

	apiPath := path.Join(docsDirectory, apiSubdir)

	err := os.RemoveAll(apiPath)
	if err != nil {
		return xerrors.Errorf(`os.RemoveAll failed for "%s": %w`, apiPath, err)
	}

	err = os.MkdirAll(apiPath, 0o755)
	if err != nil {
		return xerrors.Errorf(`os.MkdirAll failed for "%s": %w`, apiPath, err)
	}
	return nil
}

func writeDocs(sections [][]byte, overlays *docgenenv.Overlays) error {
	log.Println("Write docs to destination")

	m, err := docgenenv.LoadManifestSources(docsDirectory)
	if err != nil {
		return err
	}

	// Resolve the REST API route for its title and for the folder whose
	// sidebar file this generator writes.
	restAPI := m.FindRoute("Reference", "REST API")
	if restAPI == nil {
		return xerrors.Errorf("could not find REST API route in the sidebar sources under %q", docsDirectory)
	}
	if restAPI.Folder == "" {
		return xerrors.Errorf("REST API route in the sidebar sources under %q must set folder", docsDirectory)
	}

	apiDir := path.Join(docsDirectory, apiSubdir)

	indexContent := append([]byte(docgenenv.GeneratedHeader(overlays.Index.Route(restAPI.Title))), []byte(apiIndexBody)...)
	if err := atomicwrite.File(path.Join(apiDir, apiIndexFile), indexContent); err != nil {
		return xerrors.Errorf(`can't write the index file: %w`, err)
	}

	// The overlays carry each section's metadata by title.
	sectionOverlays := make(map[string]docgenenv.SectionMetadata, len(overlays.Sections))
	for _, s := range overlays.Sections {
		sectionOverlays[s.Title] = s
	}
	matched := make(map[string]bool, len(overlays.Sections))

	type mdFile struct {
		title string
		path  string
	}
	var mdFiles []mdFile

	// Write .md files for grouped API methods (Templates, Workspaces, etc.)
	for _, section := range sections {
		sectionName, err := extractSectionName(section)
		if err != nil {
			return xerrors.Errorf("can't extract section name: %w", err)
		}
		log.Printf("Write section: %s", sectionName)

		var meta docgenenv.PageMetadata
		if s, ok := sectionOverlays[sectionName]; ok {
			meta = s.PageMetadata
			matched[sectionName] = true
		}

		mdFilename := toMdFilename(sectionName)
		docPath := path.Join(apiDir, mdFilename)
		if err := atomicwrite.File(docPath, prependGeneratedHeader(section, meta.Route(sectionName))); err != nil {
			return xerrors.Errorf(`can't write doc file "%s": %w`, docPath, err)
		}
		mdFiles = append(mdFiles, mdFile{
			title: sectionName,
			path:  "./" + mdFilename,
		})
	}

	for _, s := range overlays.Sections {
		if !matched[s.Title] {
			return xerrors.Errorf("section overlay %q matches no generated REST API section", s.Title)
		}
	}

	// Sort API pages
	// The "General" section is expected to be always first.
	sort.Slice(mdFiles, func(i, j int) bool {
		if mdFiles[i].title == "General" {
			return true // "General" < ... - sorted
		}
		if mdFiles[j].title == "General" {
			return false // ... < "General" - not sorted
		}
		return slices.IsSorted([]string{mdFiles[i].title, mdFiles[j].title})
	})

	// Write the generated routes to the sidebar file in the generated folder,
	// with paths relative to it. The file carries only structure (title and
	// path); each page's metadata lives in its front matter.
	var children []docgenenv.Route
	for _, mdf := range mdFiles {
		children = append(children, docgenenv.Route{
			Title: mdf.title,
			Path:  mdf.path,
		})
	}
	fragment := path.Join(docsDirectory, restAPI.Folder, docgenenv.SidebarFile)
	if err := docgenenv.WriteRouteFragment(fragment, children); err != nil {
		return err
	}
	log.Printf("Write sidebar: %s", fragment)
	return nil
}

func extractSectionName(section []byte) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(section))
	if !scanner.Scan() {
		// Scan returns false on EOF or error. A first line past
		// bufio.Scanner's token limit surfaces only in Err(); report it as a
		// scanning error rather than mislabeling it a missing header.
		if err := scanner.Err(); err != nil {
			return "", xerrors.Errorf("scanning section: %w", err)
		}
		return "", xerrors.Errorf("section header was expected")
	}

	header := scanner.Text()
	name, ok := strings.CutPrefix(header, "# ")
	if !ok {
		return "", xerrors.Errorf("section header %q must start with %q", header, "# ")
	}
	return strings.TrimSpace(name), nil
}

func toMdFilename(sectionName string) string {
	return nonAlphanumericRegex.ReplaceAllLiteralString(strings.ReplaceAll(strings.ToLower(sectionName), " ", ""), "-") + ".md"
}

// prependGeneratedHeader replaces the leading "# {name}" heading of a raw API
// section with r's generated-page header (front matter plus the shared
// generated-content banner). Callers pass sections that have already cleared
// extractSectionName, whose fail-fast on a missing "# " heading is the
// load-bearing guarantee. The prefix check here is a defensive backstop: if a
// section without the heading ever reached this function, it keeps the body
// intact instead of dropping the first real content line.
func prependGeneratedHeader(section []byte, r docgenenv.Route) []byte {
	body := section
	if bytes.HasPrefix(section, []byte("# ")) {
		if _, rest, found := bytes.Cut(section, []byte{'\n'}); found {
			body = rest
		} else {
			body = nil
		}
	}
	body = bytes.TrimLeft(body, "\r\n")
	return append([]byte(docgenenv.GeneratedHeader(r)), body...)
}
