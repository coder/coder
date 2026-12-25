// Package templatedocs extracts the Markdown documents that a template
// version publishes alongside its README.
//
// Publication is opt-in. A version publishes documents only when the
// front matter of its root README.md sets coder_publish_root_markdown to the
// boolean true. When enabled, every regular root-level file whose name ends
// in ".md", other than README.md and dotfiles, becomes readable by anyone who
// can read the template version.
package templatedocs

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gohugoio/hugo/parser/pageparser"
	"golang.org/x/xerrors"
)

const (
	// PublishFrontMatterKey is the README.md front matter key that enables
	// publication of root-level Markdown documents.
	PublishFrontMatterKey = "coder_publish_root_markdown"
	// ReadmeName is the README file name. Its content is stored on the
	// template version, so it is never returned as a published document.
	ReadmeName = "README.md"
	// MaxDocuments is the maximum number of published documents per
	// template version.
	MaxDocuments = 32
	// MaxDocumentBytes is the maximum size of a single published document.
	MaxDocumentBytes = 1 << 20
	// MaxTotalBytes is the maximum combined size of all published
	// documents in a template version.
	MaxTotalBytes = 4 << 20

	// maxReadmeBytes bounds how much of README.md is read to find its
	// front matter.
	maxReadmeBytes = 1 << 20

	mimeTypeTar = "application/x-tar"
	mimeTypeZip = "application/zip"
)

// Document is a Markdown document published by a template version.
type Document struct {
	Name    string
	Content string
}

type entryKind int

const (
	entryOther entryKind = iota
	entryRegular
	entryDir
)

type entry struct {
	name string
	kind entryKind
	size int64
	open func() (io.Reader, error)
}

// Extract returns the documents that the archive publishes, sorted by name
// in byte order. It returns no documents and no error when README.md does
// not opt in, or when the archive cannot be read, so that existing import
// error reporting is unchanged. Once README.md opts in, every eligible file
// must be publishable, so any returned error describes a problem that the
// template author must fix.
func Extract(mimetype string, data []byte) ([]Document, error) {
	if !publishEnabled(mimetype, data) {
		return nil, nil
	}

	var (
		docs       []Document
		seen       = map[string]string{strings.ToLower(ReadmeName): ReadmeName}
		totalBytes int64
	)
	err := walk(mimetype, data, func(e entry) error {
		if !filepath.IsLocal(e.name) || strings.Contains("/"+e.name+"/", "/../") {
			return xerrors.Errorf("archive entry %q is not a local path", e.name)
		}
		name, ok := documentName(e)
		if !ok {
			return nil
		}
		if e.kind != entryRegular {
			return xerrors.Errorf("%q must be a regular file", name)
		}
		if err := validateName(name); err != nil {
			return err
		}
		if prev, ok := seen[strings.ToLower(name)]; ok {
			return xerrors.Errorf("%q conflicts with %q", name, prev)
		}
		seen[strings.ToLower(name)] = name

		if len(docs) >= MaxDocuments {
			return xerrors.Errorf("more than %d documents", MaxDocuments)
		}
		if e.size > MaxDocumentBytes {
			return xerrors.Errorf("%q exceeds %d bytes", name, MaxDocumentBytes)
		}
		if totalBytes+e.size > MaxTotalBytes {
			return xerrors.Errorf("documents exceed %d bytes in total", MaxTotalBytes)
		}
		content, err := readBounded(e, min(MaxDocumentBytes, MaxTotalBytes-totalBytes))
		if err != nil {
			return xerrors.Errorf("read %q: %w", name, err)
		}
		if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
			return xerrors.Errorf("%q is not valid UTF-8 text", name)
		}
		totalBytes += int64(len(content))
		docs = append(docs, Document{Name: name, Content: string(content)})
		return nil
	})
	if err != nil {
		return nil, err
	}

	slices.SortFunc(docs, func(a, b Document) int {
		return strings.Compare(a.Name, b.Name)
	})
	return docs, nil
}

// publishEnabled reports whether the root README.md opts in to publication.
// Never infer publication from an ambiguous or indirect README entry.
func publishEnabled(mimetype string, data []byte) bool {
	var readme []byte
	err := walk(mimetype, data, func(e entry) error {
		if path.Clean(e.name) != ReadmeName {
			return nil
		}
		if readme != nil || e.kind != entryRegular || strings.TrimPrefix(e.name, "./") != ReadmeName {
			return xerrors.New("ambiguous root README.md")
		}
		content, err := readPrefix(e, maxReadmeBytes)
		if err != nil {
			return err
		}
		readme = content
		return nil
	})
	if err != nil || readme == nil {
		return false
	}
	parsed, err := pageparser.ParseFrontMatterAndContent(bytes.NewReader(readme))
	if err != nil {
		return false
	}
	enabled, ok := parsed.FrontMatter[PublishFrontMatterKey].(bool)
	return ok && enabled
}

// documentName returns the cleaned name of a root-level Markdown entry and
// whether the entry is a candidate for publication.
func documentName(e entry) (string, bool) {
	if e.kind == entryDir {
		return "", false
	}
	name := path.Clean(e.name)
	if strings.Contains(name, "/") || strings.HasPrefix(name, ".") {
		return "", false
	}
	if path.Ext(name) != ".md" || name == ReadmeName {
		return "", false
	}
	return name, true
}

func validateName(name string) error {
	if !utf8.ValidString(name) {
		return xerrors.Errorf("%q is not a valid UTF-8 file name", name)
	}
	for _, r := range name {
		if r == '\\' || !unicode.IsPrint(r) {
			return xerrors.Errorf("%q contains an unsupported character", name)
		}
	}
	return nil
}

// readBounded reads an entry that must not exceed limit bytes. Archive
// headers can understate sizes, so the limit is enforced while reading.
func readBounded(e entry, limit int64) ([]byte, error) {
	content, err := readPrefix(e, limit+1)
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > limit {
		return nil, xerrors.Errorf("%q exceeds its size limit", path.Clean(e.name))
	}
	return content, nil
}

func readPrefix(e entry, limit int64) ([]byte, error) {
	r, err := e.open()
	if err != nil {
		return nil, err
	}
	if c, ok := r.(io.Closer); ok {
		defer c.Close()
	}
	return io.ReadAll(io.LimitReader(r, limit))
}

func walk(mimetype string, data []byte, fn func(entry) error) error {
	switch mimetype {
	case mimeTypeTar:
		return walkTar(data, fn)
	case mimeTypeZip:
		return walkZip(data, fn)
	default:
		return nil
	}
}

func walkTar(data []byte, fn func(entry) error) error {
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return xerrors.Errorf("read tar: %w", err)
		}
		kind := entryOther
		switch hdr.Typeflag {
		case tar.TypeReg:
			kind = entryRegular
		case tar.TypeDir:
			kind = entryDir
		}
		err = fn(entry{
			name: hdr.Name,
			kind: kind,
			size: hdr.Size,
			open: func() (io.Reader, error) { return tr, nil },
		})
		if err != nil {
			return err
		}
	}
}

func walkZip(data []byte, fn func(entry) error) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return xerrors.Errorf("read zip: %w", err)
	}
	for _, f := range zr.File {
		mode := f.Mode()
		kind := entryOther
		switch {
		case mode.IsDir():
			kind = entryDir
		case mode.Type() == 0:
			kind = entryRegular
		}
		size := int64(MaxTotalBytes + 1)
		if f.UncompressedSize64 <= uint64(MaxTotalBytes) {
			size = int64(f.UncompressedSize64) //nolint:gosec // Bounded by MaxTotalBytes.
		}
		err := fn(entry{
			name: f.Name,
			kind: kind,
			size: size,
			open: func() (io.Reader, error) { return f.Open() },
		})
		if err != nil {
			return err
		}
	}
	return nil
}
