package chattool

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
)

func TestPlanPathInternals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		p    string
		want bool
	}{
		{"/home/coder/PLAN.md", true}, {"/workspace/project/plan.md", true},
		{"plan.md", false}, {"./plan.md", false}, {"../plan.md", false}, {"", false},
	} {
		require.Equal(t, tc.want, isAbsolutePath(tc.p), tc.p)
	}
	require.True(t, looksLikePlanFileName("plan.md"))
	require.True(t, looksLikePlanFileName("./Plan.md"))
	require.True(t, looksLikePlanFileName("/home/coder/PLAN.md"))
	require.False(t, looksLikePlanFileName("/home/coder/README.md"))

	for _, tc := range []struct {
		p    string
		want bool
	}{
		{"/home/coder/PLAN.md", true}, {"/home/coder/plan.md", true}, {"/home/coder/Plan.md", true},
		{"/home/coder/myproject/plan.md", false}, {"/Users/dev/PLAN.md", false},
		{"/home/coder/.coder/plans/PLAN-123e4567-e89b-12d3-a456-426614174000.md", false}, {"", false},
	} {
		require.Equal(t, tc.want, looksLikeLegacySharedPlanPath(tc.p), tc.p)
	}

	resp, rejected := rejectSharedPlanPath(LegacySharedPlanPath, "/Users/dev", "/Users/dev/.coder/plans/PLAN-chat.md", nil)
	require.True(t, rejected && resp.IsError)
	require.Equal(t, sharedPlanPathMessage(LegacySharedPlanPath, "/Users/dev/.coder/plans/PLAN-chat.md"), resp.Content)
	require.Equal(t, "the plan path /home/coder/plan.md is no longer supported at the home root; use the chat-specific plan path: /home/coder/.coder/plans/PLAN-chat.md", sharedPlanPathMessage("/home/coder/plan.md", "/home/coder/.coder/plans/PLAN-chat.md"))
	require.Equal(t, "the plan path /home/coder/plan.md could not be verified because the workspace is currently unavailable to resolve the chat-specific plan path, try again shortly", planPathVerificationMessage("/home/coder/plan.md"))
}

func TestComputeAffinityScoreAndRecommendation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)

	require.Zero(t, computeAffinityScore(templateRankingSignals{}, now))
	require.InDelta(t, listTemplatesOrgWeight*math.Log1p(3), computeAffinityScore(templateRankingSignals{OrgDevs: 3}, now), 1e-9)
	require.Greater(t, computeAffinityScore(templateRankingSignals{OrgDevs: 3}, now), computeAffinityScore(templateRankingSignals{OrgDevs: 1}, now))
	require.Greater(t, computeAffinityScore(templateRankingSignals{ActiveCount: 2, LastUsedAt: now.Add(-24 * time.Hour)}, now), computeAffinityScore(templateRankingSignals{ActiveCount: 2, LastUsedAt: now.Add(-30 * 24 * time.Hour)}, now))
	last := now.Add(-time.Hour)
	delOnly := computeAffinityScore(templateRankingSignals{DeletedRecentCount: 2, LastUsedAt: last}, now)
	require.Greater(t, computeAffinityScore(templateRankingSignals{ActiveCount: 2, LastUsedAt: last}, now), delOnly)
	require.Greater(t, delOnly, 0.0)
	require.InDelta(t, computeAffinityScore(templateRankingSignals{ActiveCount: 1, LastUsedAt: now}, now), computeAffinityScore(templateRankingSignals{ActiveCount: 1, LastUsedAt: now.Add(time.Hour)}, now), 1e-9)

	loadErr := xerrors.New("signals failed to load")
	top := uuid.New()
	rt := func(id uuid.UUID, q int, aff float64, sig templateRankingSignals) rankedTemplate {
		return rankedTemplate{Template: database.Template{ID: id}, QueryScore: q, AffinityScore: aff, Signals: sig}
	}
	for _, tc := range []struct {
		name     string
		ranked   []rankedTemplate
		total    int
		err      error
		wantID   uuid.UUID
		wantNext string
	}{
		{"NoTemplates", nil, 0, nil, uuid.Nil, NextStepNoTemplates},
		{"QueryFiltersAll", nil, 2, nil, uuid.Nil, NextStepNoMatches},
		{"OnlyAvailable", []rankedTemplate{rt(top, 0, 0, templateRankingSignals{})}, 1, loadErr, top, NextStepUseRecommended},
		{"DecisiveQuery", []rankedTemplate{rt(top, queryScoreExactName, 0, templateRankingSignals{}), rt(uuid.New(), queryScoreDescriptionMatch, 0, templateRankingSignals{})}, 2, nil, top, NextStepUseRecommended},
		{"DecisiveQueryLoadErr", []rankedTemplate{rt(top, queryScoreExactName, 0, templateRankingSignals{}), rt(uuid.New(), queryScoreDescriptionMatch, 0, templateRankingSignals{})}, 2, loadErr, top, NextStepUseRecommended},
		{"QueryTieBrokenByAffinity", []rankedTemplate{rt(top, queryScoreNamePrefix, 10, templateRankingSignals{ActiveCount: 1}), rt(uuid.New(), queryScoreNamePrefix, 0, templateRankingSignals{})}, 2, nil, top, NextStepUseRecommended},
		{"QueryTieSmallGap", []rankedTemplate{rt(uuid.New(), queryScoreNamePrefix, 0.1, templateRankingSignals{}), rt(uuid.New(), queryScoreNamePrefix, 0, templateRankingSignals{})}, 2, nil, uuid.Nil, NextStepAskUser},
		{"QueryTieLoadErr", []rankedTemplate{rt(uuid.New(), queryScoreNamePrefix, 0, templateRankingSignals{}), rt(uuid.New(), queryScoreNamePrefix, 0, templateRankingSignals{})}, 2, loadErr, uuid.Nil, NextStepAskUser},
		{"NoQueryNoSignal", []rankedTemplate{rt(uuid.New(), 0, 0, templateRankingSignals{}), rt(uuid.New(), 0, 0, templateRankingSignals{})}, 2, nil, uuid.Nil, NextStepAskUser},
		{"NoQueryBelowFloor", []rankedTemplate{rt(uuid.New(), 0, math.Log1p(1), templateRankingSignals{OrgDevs: 1}), rt(uuid.New(), 0, 0, templateRankingSignals{})}, 2, nil, uuid.Nil, NextStepAskUser},
		{"NoQueryLeadsRunnerUp", []rankedTemplate{rt(top, 0, math.Log1p(3), templateRankingSignals{OrgDevs: 3}), rt(uuid.New(), 0, math.Log1p(1), templateRankingSignals{OrgDevs: 1})}, 2, nil, top, NextStepUseRecommended},
		{"NoQueryCloseAboveFloor", []rankedTemplate{rt(uuid.New(), 0, 1.20, templateRankingSignals{OrgDevs: 2}), rt(uuid.New(), 0, 1.15, templateRankingSignals{OrgDevs: 2})}, 2, nil, uuid.Nil, NextStepAskUser},
		{"NoQueryLargeGapAboveFloor", []rankedTemplate{rt(top, 0, 2.0, templateRankingSignals{OrgDevs: 6}), rt(uuid.New(), 0, 1.2, templateRankingSignals{OrgDevs: 2})}, 2, nil, top, NextStepUseRecommended},
		{"NoQueryLoadErr", []rankedTemplate{rt(uuid.New(), 0, math.Log1p(3), templateRankingSignals{OrgDevs: 3}), rt(uuid.New(), 0, 0, templateRankingSignals{})}, 2, loadErr, uuid.Nil, NextStepAskUser},
	} {
		id, next := selectTemplateRecommendation(tc.ranked, tc.total, tc.err)
		require.Equal(t, tc.wantID, id, tc.name)
		require.Equal(t, tc.wantNext, next, tc.name)
	}
}

func TestReadmeTextAndStripFrontmatter(t *testing.T) {
	t.Parallel()
	const maxRunes = 1000
	require.Equal(t, "Title\nBody prose.", readmeText("---\nkey: val\n---\n\n# Title\n\nBody prose.\n", maxRunes))
	require.Equal(t, "", readmeText(" \n\t\n", maxRunes))
	require.Equal(t, "", readmeText("---\nkey: val\n---\n", maxRunes))
	over := []rune(readmeText(strings.Repeat("a", maxRunes+50), maxRunes))
	require.Len(t, over, maxRunes)
	require.Equal(t, '…', over[len(over)-1])
	capped := readmeText(strings.Repeat("word ", 40_000), 10_000_000)
	require.NotEmpty(t, capped)
	require.LessOrEqual(t, len(capped), readmeInputMaxBytes)
	css := strings.Repeat("  .x { color: red; }\n", readmeInputMaxBytes/10)
	require.Equal(t, "", readmeText("<style>\n"+css+"</style>\n\nReal prose.\n", maxRunes))
	require.Equal(t, "Real prose.", readmeText("<style>\n.x{}\n</style>\n\nReal prose.\n", maxRunes))

	oversized := strings.Repeat("x", readmeInputMaxBytes+2)
	for _, tc := range []struct{ name, input, want string }{
		{"LeadingFence", "---\ndisplay_name: Foo\ntags: [a, b]\n---\n# Title\n\nBody.\n", "# Title\n\nBody.\n"},
		{"NoFence", "\n# Title\n\nNo frontmatter here.\n", "# Title\n\nNo frontmatter here.\n"},
		{"FrontmatterOnly", "---\ndisplay_name: Foo\n---\n", ""},
		{"LeadingBlankLines", "\n\n---\nkey: val\n---\nBody.\n", "Body.\n"},
		{"CRLF", "---\r\nkey: val\r\n---\r\n# Title\r\n", "# Title\n"},
		{"BOM", "\ufeff---\nkey: val\n---\nBody.\n", "Body.\n"},
		{"TrailingWS", "--- \nkey: val\n---\t\nBody.\n", "Body.\n"},
		{"Unterminated", "---\nkey: val\nno closing fence\n", "---\nkey: val\nno closing fence\n"},
		{"BOMNoFence", "\ufeff# Title\n\nNo frontmatter here.\n", "# Title\n\nNo frontmatter here.\n"},
		{"BOMUnterminated", "\ufeff---\nkey: val\nno closing fence\n", "---\nkey: val\nno closing fence\n"},
		{"HorizontalRule", "# Title\n\n---\n\nMore.\n", "# Title\n\n---\n\nMore.\n"},
		{"BodyBreak", "---\ntitle: Foo\n---\n# Heading\n\n---\n\nSecond section.\n", "# Heading\n\n---\n\nSecond section.\n"},
		{"MultiBodyBreaks", "---\ntitle: Foo\n---\nIntro\n\n---\n\nMid\n\n---\n\nEnd\n", "Intro\n\n---\n\nMid\n\n---\n\nEnd\n"},
		{"IndentedFence", "---\nkey: val\n  ---\nstill: fm\n---\nBody.\n", "Body.\n"},
		{"NoTrailingNL", "---\nk: v\n---\nBody no newline", "Body no newline\n"},
		{"WSOnly", "   \n\t\n", ""},
		{"Empty", "", ""},
		{"IndentedCode", "---\ntitle: Foo\n---\n# Heading\n\n    indented := code\n    more := code\n", "# Heading\n\n    indented := code\n    more := code\n"},
		{"FencedCode", "---\ntitle: Foo\n---\n```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```\n", "```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```\n"},
		{"BreakInCode", "---\ntitle: Foo\n---\n```\n---\n```\nAfter.\n", "```\n---\n```\nAfter.\n"},
		{"Table", "---\ntitle: Foo\n---\n| Col A | Col B |\n| ----- | ----- |\n| 1     | 2     |\n", "| Col A | Col B |\n| ----- | ----- |\n| 1     | 2     |\n"},
		{"Oversized", oversized, oversized},
	} {
		if diff := cmp.Diff(tc.want, stripReadmeFrontmatter(tc.input)); diff != "" {
			t.Errorf("%s diff: %s", tc.name, diff)
		}
	}
}

func TestValidateAskUserQuestionArgs(t *testing.T) {
	t.Parallel()
	opts := func(n int) []askUserQuestionOption {
		all := []askUserQuestionOption{
			{Label: "Backend", Description: "API"}, {Label: "Frontend", Description: "UI"},
			{Label: "Docs", Description: "Docs"}, {Label: "Tests", Description: "Tests"}, {Label: "Research", Description: "Research"},
		}
		return append([]askUserQuestionOption(nil), all[:n]...)
	}
	q := func(h, qu string, o []askUserQuestionOption) askUserQuestion {
		return askUserQuestion{Header: h, Question: qu, Options: o}
	}
	for _, tc := range []struct {
		name    string
		qs      []askUserQuestion
		wantErr string
	}{
		{"QuestionsRequired", nil, "questions is required"},
		{"HeaderRequired", []askUserQuestion{q(" \t ", "What?", opts(2))}, "questions[0].header is required"},
		{"QuestionRequired", []askUserQuestion{q("Scope", "\n\t ", opts(2))}, "questions[0].question is required"},
		{"TooFewOptions", []askUserQuestion{q("Scope", "What?", opts(1))}, "questions[0].options must contain 2-4 items"},
		{"TooManyOptions", []askUserQuestion{q("Scope", "What?", opts(5))}, "questions[0].options must contain 2-4 items"},
		{"OptionLabelRequired", []askUserQuestion{q("Scope", "What?", []askUserQuestionOption{{Label: " ", Description: "A"}, {Label: "B", Description: "B"}})}, "questions[0].options[0].label is required"},
		{"OptionDescRequired", []askUserQuestion{q("Scope", "What?", []askUserQuestionOption{{Label: "A", Description: "\t"}, {Label: "B", Description: "B"}})}, "questions[0].options[0].description is required"},
		{"ValidTwo", []askUserQuestion{q("Scope", "What?", opts(2))}, ""},
		{"ValidFour", []askUserQuestion{q("Scope", "What?", opts(4))}, ""},
		{"SecondInvalid", []askUserQuestion{q("Scope", "What?", opts(2)), q("Timeline", "\t ", opts(2))}, "questions[1].question is required"},
	} {
		err := validateAskUserQuestionArgs(askUserQuestionArgs{Questions: tc.qs})
		if tc.wantErr == "" {
			require.NoError(t, err, tc.name)
		} else {
			require.EqualError(t, err, tc.wantErr, tc.name)
		}
	}
}

func TestTruncateOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		output string
		check  func(t *testing.T, got string)
	}{
		{"Empty", "", func(t *testing.T, got string) { assert.Empty(t, got) }},
		{"Short", "short", func(t *testing.T, got string) { assert.Equal(t, "short", got) }},
		{"AtLimit", strings.Repeat("a", maxOutputToModel), func(t *testing.T, got string) { assert.Equal(t, maxOutputToModel, len(got)) }},
		{"OverLimit", strings.Repeat("b", maxOutputToModel+1024), func(t *testing.T, got string) { assert.Equal(t, maxOutputToModel, len(got)) }},
		{"MultiByteCut", strings.Repeat("x", maxOutputToModel-1) + "☃", func(t *testing.T, got string) {
			assert.LessOrEqual(t, len(got), maxOutputToModel)
			assert.True(t, utf8.ValidString(got))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			conn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			conn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).Return(workspacesdk.StartProcessResponse{ID: "proc-1"}, nil)
			exitCode := 0
			conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", gomock.Any()).Return(workspacesdk.ProcessOutputResponse{ExitCode: &exitCode, Output: tc.output}, nil)
			tool := Execute(ExecuteOptions{GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }})
			resp, err := tool.Run(testutil.Context(t, testutil.WaitMedium), fantasy.ToolCall{ID: "call-1", Name: "execute", Input: `{"command":"echo test"}`})
			require.NoError(t, err)
			var res ExecuteResult
			require.NoError(t, json.Unmarshal([]byte(resp.Content), &res))
			tc.check(t, res.Output)
		})
	}
}
