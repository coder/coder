package templatedocs_test

import (
	"archive/tar"
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/templatedocs"
	"github.com/coder/coder/v2/testutil"
)

const optedInReadme = "---\ncoder_publish_root_markdown: true\n---\n# Template\n"

type tarEntry struct {
	name     string
	content  string
	typeflag byte
	linkname string
}

// createTar preserves entry order and supports non-regular entries, which
// testutil.CreateTar does not.
func createTar(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len(e.content))}
		if e.typeflag != 0 {
			hdr.Typeflag = e.typeflag
			hdr.Linkname = e.linkname
			hdr.Size = 0
		}
		require.NoError(t, w.WriteHeader(hdr))
		if hdr.Typeflag == tar.TypeReg {
			_, err := w.Write([]byte(e.content))
			require.NoError(t, err)
		}
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func readme(content string) tarEntry {
	return tarEntry{name: "README.md", content: content}
}

func doc(name, content string) tarEntry {
	return tarEntry{name: name, content: content}
}

func TestExtract(t *testing.T) {
	t.Parallel()

	t.Run("NotOptedIn", func(t *testing.T) {
		t.Parallel()
		// An ineligible document proves the archive is not inspected
		// further unless README.md opts in.
		symlink := tarEntry{name: "LINK.md", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}
		for name, archive := range map[string][]byte{
			"NoReadme":          createTar(t, doc("RDP.md", "# RDP"), symlink),
			"NoFrontMatter":     createTar(t, readme("# Template"), doc("RDP.md", "# RDP"), symlink),
			"False":             createTar(t, readme("---\ncoder_publish_root_markdown: false\n---\n"), doc("RDP.md", "# RDP"), symlink),
			"StringTrue":        createTar(t, readme("---\ncoder_publish_root_markdown: \"true\"\n---\n"), doc("RDP.md", "# RDP"), symlink),
			"NestedReadme":      createTar(t, tarEntry{name: "docs/README.md", content: optedInReadme}, doc("RDP.md", "# RDP")),
			"SymlinkReadme":     createTar(t, tarEntry{name: "README.md", typeflag: tar.TypeSymlink, linkname: "docs/README.md"}, doc("RDP.md", "# RDP")),
			"AmbiguousReadme":   createTar(t, readme("# Template"), doc("./README.md", optedInReadme), doc("NOTES.md", "# Private")),
			"AliasedReadme":     createTar(t, doc("internal/../README.md", optedInReadme), doc("NOTES.md", "# Private")),
			"UnreadableArchive": []byte("not an archive"),
		} {
			docs, err := templatedocs.Extract("application/x-tar", archive)
			require.NoError(t, err, name)
			require.Empty(t, docs, name)
		}
	})

	t.Run("PublishesRootMarkdown", func(t *testing.T) {
		t.Parallel()
		archive := createTar(t,
			doc("./RDP.md", "# RDP"),
			doc("nested/GUIDE.md", "# Nested"),
			doc(".hidden.md", "# Hidden"),
			doc("main.tf", "resource {}"),
			doc("NOTES.MD", "# Wrong extension"),
			readme(optedInReadme),
			doc("INTERNAL.md", "# Internal"),
			doc("a.md", "# Lowercase"),
		)
		docs, err := templatedocs.Extract("application/x-tar", archive)
		require.NoError(t, err)
		require.Equal(t, []templatedocs.Document{
			{Name: "INTERNAL.md", Content: "# Internal"},
			{Name: "RDP.md", Content: "# RDP"},
			{Name: "a.md", Content: "# Lowercase"},
		}, docs)
	})

	t.Run("Zip", func(t *testing.T) {
		t.Parallel()
		archive := testutil.CreateZip(t, map[string]string{
			"README.md":       optedInReadme,
			"RDP.md":          "# RDP",
			"nested/GUIDE.md": "# Nested",
		})
		docs, err := templatedocs.Extract("application/zip", archive)
		require.NoError(t, err)
		require.Equal(t, []templatedocs.Document{{Name: "RDP.md", Content: "# RDP"}}, docs)
	})

	t.Run("Invalid", func(t *testing.T) {
		t.Parallel()
		tooMany := []tarEntry{readme(optedInReadme)}
		for i := range templatedocs.MaxDocuments + 1 {
			tooMany = append(tooMany, doc(strings.Repeat("d", i+1)+".md", "#"))
		}
		tooLarge := []tarEntry{readme(optedInReadme)}
		for i := range templatedocs.MaxTotalBytes/templatedocs.MaxDocumentBytes + 1 {
			tooLarge = append(tooLarge, doc(strings.Repeat("d", i+1)+".md", strings.Repeat("x", templatedocs.MaxDocumentBytes)))
		}
		for _, tc := range []struct {
			name    string
			entries []tarEntry
			errText string
		}{
			{"Symlink", []tarEntry{readme(optedInReadme), {name: "RDP.md", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}}, "regular file"},
			{"Hardlink", []tarEntry{readme(optedInReadme), {name: "RDP.md", typeflag: tar.TypeLink, linkname: "README.md"}}, "regular file"},
			{"Traversal", []tarEntry{readme(optedInReadme), doc("../RDP.md", "# RDP")}, "not a local path"},
			{"Duplicate", []tarEntry{readme(optedInReadme), doc("RDP.md", "# One"), doc("./RDP.md", "# Two")}, "conflicts"},
			{"CaseCollision", []tarEntry{readme(optedInReadme), doc("RDP.md", "# One"), doc("rdp.md", "# Two")}, "conflicts"},
			{"ReadmeCollision", []tarEntry{readme(optedInReadme), doc("readme.md", "# Other")}, "conflicts"},
			{"ControlCharacterName", []tarEntry{readme(optedInReadme), doc("R\x01DP.md", "# RDP")}, "unsupported character"},
			{"InvalidUTF8", []tarEntry{readme(optedInReadme), doc("RDP.md", "\xff\xfe")}, "UTF-8"},
			{"NULByte", []tarEntry{readme(optedInReadme), doc("RDP.md", "a\x00b")}, "UTF-8"},
			{"DocumentTooLarge", []tarEntry{readme(optedInReadme), doc("RDP.md", strings.Repeat("x", templatedocs.MaxDocumentBytes+1))}, "exceeds"},
			{"TooManyDocuments", tooMany, "more than"},
			{"TotalTooLarge", tooLarge, "in total"},
		} {
			_, err := templatedocs.Extract("application/x-tar", createTar(t, tc.entries...))
			require.ErrorContains(t, err, tc.errText, tc.name)
		}
	})
}
