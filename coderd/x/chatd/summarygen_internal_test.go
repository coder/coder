package chatd

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
)

func TestRenderChatSummaryTranscriptAndBound(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC)
	mk := func(id int64, role database.ChatMessageRole, vis database.ChatMessageVisibility, parts []codersdk.ChatMessagePart, comp bool, at time.Time) database.ChatMessage {
		c, err := chatprompt.MarshalParts(parts)
		require.NoError(t, err)
		return database.ChatMessage{ID: id, Role: role, Visibility: vis, Content: c, ContentVersion: chatprompt.CurrentContentVersion, Compressed: comp, CreatedAt: at}
	}
	txt := func(id int64, role database.ChatMessageRole, vis database.ChatMessageVisibility, s string, comp bool, at time.Time) database.ChatMessage {
		return mk(id, role, vis, []codersdk.ChatMessagePart{codersdk.ChatMessageText(s)}, comp, at)
	}

	transcript := renderChatSummaryTranscript([]database.ChatMessage{
		txt(1, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, "you are a helpful agent", false, base),
		txt(2, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, "earlier work compaction summary", true, base.Add(time.Minute)),
		txt(3, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, "AGENTS.md injected context", false, base.Add(2*time.Minute)),
		txt(4, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, "fix the bug in foo.go", false, base.Add(3*time.Minute)),
		txt(8, database.ChatMessageRoleUser, database.ChatMessageVisibilityUser, "and please keep it simple", false, base.Add(3*time.Minute+30*time.Second)),
		mk(5, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, []codersdk.ChatMessagePart{codersdk.ChatMessageToolCall("call-1", "bash", []byte(`{"cmd":"go test"}`))}, false, base.Add(4*time.Minute)),
		txt(6, database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, "tests passed", false, base.Add(5*time.Minute)),
		txt(7, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, "fixed the bug and added a test", false, base.Add(6*time.Minute)),
	})
	for _, want := range []string{"earlier work compaction summary", "[user]: fix the bug in foo.go", "[user]: and please keep it simple", "[assistant]: fixed the bug and added a test"} {
		require.Contains(t, transcript, want)
	}
	for _, omit := range []string{"you are a helpful agent", "AGENTS.md injected context", "tests passed", "go test"} {
		require.NotContains(t, transcript, omit)
	}

	require.Equal(t, "a\nb\nc", boundTranscriptHeadTail([]string{"a", "b", "c"}, 1000))
	out := boundTranscriptHeadTail([]string{
		"HEAD-FIRST " + strings.Repeat("x", 40),
		strings.Repeat("m", 200), strings.Repeat("n", 200), strings.Repeat("o", 200),
		"TAIL-LAST " + strings.Repeat("y", 40),
	}, 160)
	require.Contains(t, out, "HEAD-FIRST")
	require.Contains(t, out, "TAIL-LAST")
	require.Contains(t, out, "[... earlier turns omitted ...]")
}

func TestShouldGenerateChatSummary(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC)
	u := func(id int64, d time.Duration) database.ChatMessage {
		return database.ChatMessage{ID: id, Role: database.ChatMessageRoleUser, Visibility: database.ChatMessageVisibilityBoth, CreatedAt: base.Add(d)}
	}
	a := func(id int64, d time.Duration) database.ChatMessage {
		return database.ChatMessage{ID: id, Role: database.ChatMessageRoleAssistant, Visibility: database.ChatMessageVisibilityBoth, CreatedAt: base.Add(d)}
	}
	um := func(id int64, d time.Duration) database.ChatMessage {
		return database.ChatMessage{ID: id, Role: database.ChatMessageRoleUser, Visibility: database.ChatMessageVisibilityModel, CreatedAt: base.Add(d)}
	}
	existing := database.Chat{Summary: sql.NullString{String: "existing", Valid: true}, SummaryGeneratedAt: sql.NullTime{Time: base, Valid: true}}

	for _, tc := range []struct {
		name string
		chat database.Chat
		msgs []database.ChatMessage
		want bool
	}{
		{"FirstTurn", database.Chat{}, []database.ChatMessage{u(1, 0), a(2, time.Minute)}, true},
		{"NoTurns", database.Chat{}, nil, false},
		{"MultiStepNoInflate", existing, []database.ChatMessage{u(1, time.Minute), a(2, 2*time.Minute), a(3, 3*time.Minute), a(4, 4*time.Minute)}, false},
		{"ModelOnlyIgnored", existing, []database.ChatMessage{u(1, time.Minute), um(2, 2*time.Minute), u(3, 3*time.Minute)}, false},
		{"RefreshAfterThreshold", existing, []database.ChatMessage{u(1, -time.Minute), u(2, time.Minute), u(3, 2*time.Minute), u(4, 3*time.Minute)}, true},
		{"PreMarkerNotCounted", existing, []database.ChatMessage{u(1, -time.Minute), u(2, time.Minute), u(3, 2*time.Minute)}, false},
	} {
		require.Equal(t, tc.want, shouldGenerateChatSummary(tc.chat, tc.msgs), tc.name)
	}
}

func TestValidateAndFormatChatSummary(t *testing.T) {
	t.Parallel()
	vb := []string{"Traces the race in `cache.go:212`", "Adds a regression test"}

	for _, tc := range []struct {
		name    string
		summary generatedChatSummary
		wantErr bool
	}{
		{"Valid", generatedChatSummary{Headline: "Defines how chat summaries render.", Bullets: vb}, false},
		{"DottedIdentifiers", generatedChatSummary{Headline: "Refactors pkg.cmd.server and auth.rbac.Policy in main.go.", Bullets: []string{"Updates call sites", "Adds foo_test.go"}}, false},
		{"SingleBullet", generatedChatSummary{Headline: "Controls rendering.", Bullets: []string{"Only one"}}, false},
		{"NoBullets", generatedChatSummary{Headline: "Fixes a typo in `README.md`."}, false},
		{"EmptyHeadline", generatedChatSummary{Bullets: vb}, true},
		{"HeadlineTooLong", generatedChatSummary{Headline: strings.Repeat("a", summaryHeadlineMaxRunes+1), Bullets: vb}, true},
		{"HeadlineTooManyWords", generatedChatSummary{Headline: strings.TrimSpace(strings.Repeat("word ", summaryHeadlineMaxWords+1)), Bullets: vb}, true},
		{"HeadlineTooManySentences", generatedChatSummary{Headline: "One. Two. Three.", Bullets: vb}, true},
		{"TooManyBullets", generatedChatSummary{Headline: "Controls rendering.", Bullets: []string{"1", "2", "3", "4", "5"}}, true},
		{"BulletTooLong", generatedChatSummary{Headline: "Controls rendering.", Bullets: []string{"Fine", strings.Repeat("b", summaryBulletMaxRunes+1)}}, true},
		{"SerializedTooLong", generatedChatSummary{Headline: strings.Repeat("a", summaryHeadlineMaxRunes), Bullets: []string{strings.Repeat("b", summaryBulletMaxRunes), strings.Repeat("c", summaryBulletMaxRunes), strings.Repeat("d", summaryBulletMaxRunes), strings.Repeat("e", summaryBulletMaxRunes)}}, true},
	} {
		err := validateGeneratedChatSummary(tc.summary)
		if tc.wantErr {
			require.Error(t, err, tc.name)
		} else {
			require.NoError(t, err, tc.name)
		}
	}

	require.Equal(t, 2, countSentenceTerminators("Fixed pkg.cmd.server in file.go. Added a test."))
	require.Equal(t, 3, countSentenceTerminators("One. Two! Three?"))
	require.Equal(t, 0, countSentenceTerminators("auth.rbac.Policy"))

	for _, tc := range []struct{ in, want string }{
		{"   ", ""},
		{"Defines how summaries\nrender", "Defines how summaries render"},
		{"Defines   how\t\tsummaries render", "Defines how summaries render"},
		{`"Defines how summaries render"`, "Defines how summaries render"},
		{"Traces the race in `cache.go:212`", "Traces the race in `cache.go:212`"},
	} {
		require.Equal(t, tc.want, normalizeSummaryField(tc.in))
	}
	require.Equal(t, []string{"First bullet", "Second bullet"}, normalizeSummaryBullets([]string{" First\nbullet ", "   ", "Second bullet", ""}))
	require.Empty(t, normalizeSummaryBullets(nil))
	require.Equal(t, "Headline.", formatChatSummaryMarkdown("Headline.", nil))
	require.Equal(t, "Headline.\n\n- A\n- B", formatChatSummaryMarkdown("Headline.", []string{"A", "B"}))
}

func TestSubagentReportSummarySnippet(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, report, want string }{
		{"ProseLead", "Done. Both fixes are pushed as separate commits. Validation passed. Extra detail here.\n\nMore paragraphs follow.", "Done. Both fixes are pushed as separate commits. Validation passed."},
		{"SkipsHeading", "## Summary\n\nFixed the flaky test by pinning the clock.", "Fixed the flaky test by pinning the clock."},
		{"StripsInlineMD", "Fixed **the race** in `cache.go`; see [the PR](https://example.com) for details.", "Fixed the race in cache.go; see the PR for details."},
		{"JoinsWrapped", "Fixed the race\nin the cache layer.\n\nDetails below.", "Fixed the race in the cache layer."},
		{"BulletLead", "- Fixed A.\n- Fixed B.\n- Fixed C.\n- Fixed D.", "Fixed A. Fixed B. Fixed C."},
		{"SkipsLeadingFence", "```\ngo test ./...\n```\n\nAll tests passed.", "All tests passed."},
		{"FenceEndsPara", "Ran the suite:\n```\nok 12 packages\n```\nThen more prose.", "Ran the suite:"},
		{"SkipsTableRule", "| a | b |\n|---|---|\n\n---\n\nRolled out the migration.", "Rolled out the migration."},
		{"PreservesSnakeCase", "Renamed parent_chat_id to root_chat_id in the query.", "Renamed parent_chat_id to root_chat_id in the query."},
		{"TruncatesUnterminated", strings.Repeat("a", subagentReportSummaryMaxRunes+100), strings.Repeat("a", subagentReportSummaryMaxRunes-1) + "…"},
		{"DropsPastCap", "Short lead sentence. " + strings.Repeat("b", subagentReportSummaryMaxRunes) + ".", "Short lead sentence."},
		{"Empty", "  \n\t\n", ""},
		{"OnlyCodeAndHeadings", "## Log\n```\nstack trace\n```\n", ""},
	} {
		require.Equal(t, tc.want, subagentReportSummarySnippet(tc.report), tc.name)
	}
}
