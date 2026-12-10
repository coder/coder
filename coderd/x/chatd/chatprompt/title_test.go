package chatprompt_test

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
)

func TestTitleHelpers(t *testing.T) {
	t.Parallel()

	p1, p2 := uuid.New(), uuid.New()
	pastePart := func(id uuid.UUID) codersdk.ChatMessagePart {
		return codersdk.ChatMessageFile(id, "text/plain", "pasted-text-2026-01-02-03-04-05.txt")
	}

	for _, tc := range []struct {
		name      string
		parts     []codersdk.ChatMessagePart
		pasteText map[uuid.UUID]string
		want      string
	}{
		{"joins trimmed text", []codersdk.ChatMessagePart{codersdk.ChatMessageText("  fix the flaky test  "), codersdk.ChatMessageReasoning("skip"), codersdk.ChatMessageText(" in coderd ")}, nil, "fix the flaky test in coderd"},
		{"file ref range", []codersdk.ChatMessagePart{codersdk.ChatMessageFileReference("main.go", 3, 7, "fmt.Println(\"hi\")\n")}, nil, "[file-reference] main.go:3-7\n```main.go\nfmt.Println(\"hi\")\n```"},
		{"file ref single line", []codersdk.ChatMessagePart{codersdk.ChatMessageFileReference("main.go", 3, 3, "   ")}, nil, "[file-reference] main.go:3"},
		{"text plus file ref", []codersdk.ChatMessagePart{codersdk.ChatMessageText("explain this"), codersdk.ChatMessageFileReference("app.ts", 1, 1, "")}, nil, "explain this [file-reference] app.ts:1"},
		{"workspace file ref", []codersdk.ChatMessagePart{codersdk.ChatMessageText("Say DONE."), {Type: codersdk.ChatMessagePartTypeWorkspaceFileReference, WorkspaceFilePath: "/a/frozen.zip", WorkspaceFileName: " frozen.zip "}, {Type: codersdk.ChatMessagePartTypeWorkspaceFileReference}}, nil, "Say DONE. frozen.zip"},
		{"skill invocation", []codersdk.ChatMessagePart{codersdk.ChatMessageSkillInvocation(codersdk.ChatSkillSourceProject, "triage"), codersdk.ChatMessageText("the new issues")}, nil, "/project/triage the new issues"},
		{"paste fallback", []codersdk.ChatMessagePart{pastePart(p1)}, map[uuid.UUID]string{p1: "  pasted panic log\nsecond line  "}, "pasted panic log\nsecond line"},
		{"text wins over paste", []codersdk.ChatMessagePart{codersdk.ChatMessageText("typed"), pastePart(p1)}, map[uuid.UUID]string{p1: "pasted"}, "typed"},
		{"joins multiple pastes", []codersdk.ChatMessagePart{pastePart(p1), pastePart(p2)}, map[uuid.UUID]string{p1: "first", p2: "second"}, "first\n\nsecond"},
		{"ignores unresolved file", []codersdk.ChatMessagePart{codersdk.ChatMessageFile(uuid.New(), "image/png", "p.png")}, map[uuid.UUID]string{p1: "x"}, ""},
		{"ignores blank paste", []codersdk.ChatMessagePart{pastePart(p1)}, map[uuid.UUID]string{p1: " \n\t "}, ""},
		{"empty", nil, nil, ""},
	} {
		require.Equal(t, tc.want, chatprompt.TitleText(tc.parts, tc.pasteText), tc.name)
	}

	// Rune-safe paste truncation + TitlePasteText prefix bound.
	const runeBudget = chatprompt.TitlePasteBytePrefix / utf8.UTFMax
	accent := strings.Repeat("é", runeBudget+10)
	gotAccent := chatprompt.TitleText([]codersdk.ChatMessagePart{pastePart(p1)}, map[uuid.UUID]string{p1: accent})
	require.Len(t, []rune(gotAccent), runeBudget)
	require.True(t, strings.HasPrefix(accent, gotAccent))

	require.Equal(t, "hello paste", chatprompt.TitlePasteText([]byte("hello paste")))
	require.Len(t, chatprompt.TitlePasteText(bytes.Repeat([]byte("a"), chatprompt.TitlePasteBytePrefix+4096)), chatprompt.TitlePasteBytePrefix)
	euro := strings.Repeat("€", chatprompt.TitlePasteBytePrefix/3+16)
	bounded := chatprompt.TitleText([]codersdk.ChatMessagePart{pastePart(p1)}, map[uuid.UUID]string{p1: chatprompt.TitlePasteText([]byte(euro))})
	require.Equal(t, chatprompt.TitleText([]codersdk.ChatMessagePart{pastePart(p1)}, map[uuid.UUID]string{p1: euro}), bounded)
	require.Len(t, []rune(bounded), runeBudget)

	// SyntheticPasteFileIDs.
	require.Equal(t, []uuid.UUID{p1, p2}, chatprompt.SyntheticPasteFileIDs([]codersdk.ChatMessagePart{
		codersdk.ChatMessageText("hi"),
		pastePart(p1),
		codersdk.ChatMessageFile(p2, "text/plain; charset=utf-8", "pasted-text-2026-12-31-23-59-59.txt"),
		codersdk.ChatMessageFile(uuid.New(), "text/plain", "notes.txt"),
		codersdk.ChatMessageFile(uuid.New(), "image/png", "pasted-text-2026-01-02-03-04-05.txt"),
		{Type: codersdk.ChatMessagePartTypeFile, MediaType: "text/plain", Name: "pasted-text-2026-01-02-03-04-05.txt"},
	}))

	// FallbackTitle.
	longWord := strings.Repeat("x", 30)
	for _, tc := range []struct{ in, want string }{
		{"  \n ", "New Chat"},
		{"fix the flaky test", "fix the flaky test"},
		{"fix\nthe\tflaky   test", "fix the flaky test"},
		{"one two three four five six seven", "one two three four five six seven"},
		{strings.Repeat(longWord+" ", 7), longWord + " " + longWord + " " + strings.Repeat("x", 17) + "…"},
		{strings.Repeat("y", 80), strings.Repeat("y", 80)},
	} {
		got := chatprompt.FallbackTitle(tc.in)
		require.Equal(t, tc.want, got)
		require.LessOrEqual(t, len([]rune(got)), 80)
	}
}
