package codersdk

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
	"unicode"

	"golang.org/x/xerrors"
)

const skillMarkdownHashesKey = "coder-markdown-sha256"

// ParseSkillMarkdownHashes reads the optional metadata.coder-markdown-sha256
// field from a pinned workspace skill. A nil map means the skill declares no
// hashes. A declaration that is present but invalid returns an error.
func ParseSkillMarkdownHashes(content string) (map[string][sha256.Size]byte, error) {
	if content == "" {
		return nil, nil
	}
	if len(content) > MaxSkillContentBytes {
		return nil, ErrSkillTooLarge
	}
	frontmatter, _, err := splitSkillFrontmatter(content)
	if err != nil {
		return nil, err
	}
	metadata, ok := frontmatter["metadata"].(map[string]any)
	if !ok {
		// YAML produces a map with interface keys when any key is non-string.
		// If that map declares the manifest, reject the ambiguous metadata.
		if mixed, ok := frontmatter["metadata"].(map[any]any); ok {
			if _, present := mixed[skillMarkdownHashesKey]; present {
				return nil, xerrors.New("skill metadata must have string keys")
			}
		}
		return nil, nil
	}
	manifest, present, err := frontmatterStringField(metadata, skillMarkdownHashesKey)
	if err != nil || !present {
		return nil, err
	}

	hashes := make(map[string][sha256.Size]byte)
	for i, line := range strings.Split(manifest, "\n") {
		sum, name, ok := strings.Cut(line, " ")
		if !ok || !validMarkdownReferencePath(name) {
			return nil, xerrors.Errorf("invalid path on line %d", i+1)
		}
		if len(sum) != sha256.Size*2 || strings.ToLower(sum) != sum {
			return nil, xerrors.Errorf("invalid SHA-256 digest on line %d", i+1)
		}
		var decoded [sha256.Size]byte
		if _, err := hex.Decode(decoded[:], []byte(sum)); err != nil {
			return nil, xerrors.Errorf("invalid SHA-256 digest on line %d", i+1)
		}
		if _, duplicate := hashes[name]; duplicate {
			return nil, xerrors.Errorf("duplicate path on line %d", i+1)
		}
		hashes[name] = decoded
	}
	return hashes, nil
}

func validMarkdownReferencePath(name string) bool {
	if path.IsAbs(name) || path.Clean(name) != name || strings.TrimSpace(name) != name ||
		strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
		strings.EqualFold(name, "SKILL.md") {
		return false
	}
	for component := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(component, ".") || strings.TrimRight(component, ". ") != component {
			return false
		}
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return true
	}
	return false
}
