package chattool_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	skillspkg "github.com/coder/coder/v2/coderd/x/skills"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

const (
	reviewerGuide     = "roles/reviewer.md"
	markdownReadLimit = 512 << 10
)

func testPinnedSkillMarkdownRefresh(t *testing.T) {
	t.Parallel()

	root, initial := markdownSkillFixture(t, reviewerGuide, 0)
	skill := pinnedMarkdownSkill(t, root, markdownDeclaration(markdownEntry(reviewerGuide, initial)))
	conn := &markdownSkillConn{}
	tool := chattool.ReadSkillFile(chattool.ReadSkillOptions{
		GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
		GetSkills:        func() []chattool.SkillMeta { return []chattool.SkillMeta{skill} },
		ResolveAlias:     lookupSkills(skillSource(skillspkg.SourceWorkspace, skill.Name)),
	})
	readGuide := func() fantasy.ToolResponse {
		t.Helper()
		resp, err := tool.Run(t.Context(), fantasy.ToolCall{
			Name: "read_skill_file", Input: `{"name":"greeting","path":"roles/reviewer.md"}`,
		})
		require.NoError(t, err)
		return resp
	}
	checkContent := func(resp fantasy.ToolResponse, want []byte) {
		t.Helper()
		require.False(t, resp.IsError, resp.Content)
		var payload struct{ Content string }
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &payload))
		require.Equal(t, string(want), payload.Content)
	}
	checkContent(readGuide(), initial)

	filename := filepath.Join(root, reviewerGuide)
	edited := append(initial, []byte("\nGuten Tag.\n")...)
	require.NoError(t, os.WriteFile(filename, edited, 0o600))
	resp := readGuide()
	assert.True(t, resp.IsError, "the unpinned guide must not be returned")
	assert.Contains(t, resp.Content, "Markdown reference hash mismatch")
	assert.NotContains(t, resp.Content, "Guten Tag")

	skill = pinnedMarkdownSkill(t, root, markdownDeclaration(markdownEntry(reviewerGuide, edited)))
	checkContent(readGuide(), edited)
	require.Equal(t, 3, conn.reads)
}

func testSkillMarkdownManifest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		file        string
		size        int
		invalidUTF8 bool
		declare     func(string) string
		change      func(*testing.T, string, []byte)
		wantError   string
		wantReads   int
	}{
		{name: "MatchingUppercaseExtension", file: "roles/reviewer.MARKDOWN", wantReads: 1},
		{name: "MatchingHashInvalidUTF8", invalidUTF8: true, wantError: "not valid UTF-8", wantReads: 1},
		{name: "ExactSizeLimit", size: markdownReadLimit, wantReads: 1},
		{name: "OverLimit", size: markdownReadLimit + 1, wantError: "Markdown reference exceeds", wantReads: 1},
		{name: "LineEndingsChanged", change: func(t *testing.T, name string, raw []byte) {
			t.Helper()
			require.NoError(t, os.WriteFile(name, []byte(strings.ReplaceAll(string(raw), "\n", "\r\n")), 0o600))
		}, wantError: "Markdown reference hash mismatch", wantReads: 1},
		{name: "Removed", change: func(t *testing.T, name string, _ []byte) {
			t.Helper()
			require.NoError(t, os.Remove(name))
		}, wantError: "read skill file", wantReads: 1},
		{name: "UnlistedNewMarkdown", declare: func(entry string) string {
			return markdownDeclaration(strings.Replace(entry, reviewerGuide, "roles/other.md", 1))
		}, wantError: "Markdown reference is not listed"},
		{name: "PathCaseMustMatch", declare: func(entry string) string {
			return markdownDeclaration(strings.Replace(entry, reviewerGuide, "roles/Reviewer.md", 1))
		}, wantError: "Markdown reference is not listed"},
		{name: "NoncanonicalPath", declare: func(entry string) string {
			return markdownDeclaration(strings.Replace(entry, reviewerGuide, "roles//reviewer.md", 1))
		}, wantError: "invalid Markdown reference manifest"},
		{name: "NoncanonicalRequest", file: "roles//reviewer.md", declare: func(entry string) string {
			return markdownDeclaration(strings.Replace(entry, "roles//reviewer.md", reviewerGuide, 1))
		}, wantError: "Markdown reference is not listed"},
		{name: "DuplicatePath", declare: func(entry string) string {
			return markdownDeclaration(entry + "\n    " + entry)
		}, wantError: "invalid Markdown reference manifest"},
		{name: "MalformedDigest", declare: func(entry string) string {
			return markdownDeclaration(entry[1:])
		}, wantError: "invalid Markdown reference manifest"},
		{name: "MalformedValue", declare: func(string) string {
			return "metadata:\n  coder-markdown-sha256: [123]\n"
		}, wantError: "invalid Markdown reference manifest"},
		{name: "DuplicateKey", declare: func(entry string) string {
			return markdownDeclaration(entry) + "  coder-markdown-sha256: ''\n"
		}, wantError: "invalid Markdown reference manifest"},
		{name: "NoManifest", declare: func(string) string { return "metadata:\n  note: greeting\n" }, wantReads: 1},
		{name: "NonMarkdownRemainsLive", file: "roles/reviewer.txt", declare: func(entry string) string {
			return markdownDeclaration(strings.Replace(entry, "roles/reviewer.txt", reviewerGuide, 1))
		}, wantReads: 1},
		{name: "SkillMetaIsReserved", file: "SKILL.md", declare: func(entry string) string {
			return markdownDeclaration(strings.Replace(entry, "SKILL.md", reviewerGuide, 1))
		}, wantError: "use read_skill"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			file := tc.file
			if file == "" {
				file = reviewerGuide
			}
			root, raw := markdownSkillFixture(t, file, tc.size)
			if tc.invalidUTF8 {
				raw = append(raw, 0xff)
				require.NoError(t, os.WriteFile(filepath.Join(root, file), raw, 0o600))
			}
			entry := markdownEntry(file, raw)
			declaration := markdownDeclaration(entry)
			if tc.declare != nil {
				declaration = tc.declare(entry)
			}
			skill := pinnedMarkdownSkill(t, root, declaration)
			if tc.change != nil {
				tc.change(t, filepath.Join(root, file), raw)
			}

			conn := &markdownSkillConn{}
			got, err := chattool.LoadSkillFile(t.Context(), conn, skill, file)
			if tc.wantError == "" {
				require.NoError(t, err)
				require.Equal(t, string(raw), got)
			} else {
				assert.ErrorContains(t, err, tc.wantError)
				assert.Zero(t, len(got))
			}
			require.Equal(t, tc.wantReads, conn.reads)
		})
	}
}

func markdownSkillFixture(t *testing.T, file string, size int) (string, []byte) {
	t.Helper()
	raw, err := os.ReadFile("testdata/skill-references/greeting.md")
	require.NoError(t, err)
	if size > len(raw) {
		raw = append(raw, []byte(strings.Repeat("a", size-len(raw)))...)
	}
	root := t.TempDir()
	full := filepath.Join(root, file)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, raw, 0o600))
	read, err := os.ReadFile(full)
	require.NoError(t, err)
	return root, read
}

func pinnedMarkdownSkill(t *testing.T, root, declaration string) chattool.SkillMeta {
	t.Helper()
	content := "---\nname: greeting\ndescription: A greeting\n" + declaration + "---\n\n# Greeting\n\nBonjour.\n"
	name := filepath.Join(root, "SKILL.md")
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
	raw, err := os.ReadFile(name)
	require.NoError(t, err)
	return chattool.SkillMeta{Name: "greeting", Dir: root, Meta: raw}
}

func markdownEntry(path string, raw []byte) string {
	return fmt.Sprintf("%x %s", sha256.Sum256(raw), path)
}

func markdownDeclaration(entries string) string {
	return "metadata:\n  coder-markdown-sha256: |-\n    " + entries + "\n"
}

type markdownSkillConn struct {
	workspacesdk.AgentConn
	reads int
}

func (c *markdownSkillConn) ReadFileInRoot(_ context.Context, root, path string, _, _ int64) (io.ReadCloser, string, error) {
	c.reads++
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, "", err
	}
	defer dir.Close()
	reader, err := dir.Open(filepath.FromSlash(path))
	return reader, "text/markdown", err
}
