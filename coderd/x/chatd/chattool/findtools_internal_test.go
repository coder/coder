package chattool

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
)

func runFindTools(t *testing.T, tool fantasy.AgentTool, input string) (fantasy.ToolResponse, FindToolsResult) {
	t.Helper()
	resp, err := tool.Run(context.Background(), fantasy.ToolCall{Input: input})
	require.NoError(t, err)
	var out FindToolsResult
	if !resp.IsError {
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &out))
	}
	return resp, out
}

func TestSearchTools(t *testing.T) {
	t.Parallel()
	entries := []FindToolCatalogEntry{
		{Name: "github__create_issue", Description: "Create an issue", ParameterText: "repository title body"},
		{Name: "github__search_issues", Description: "Search issue descriptions", ParameterText: "repository query"},
		{Name: "slack__post_message", Description: "Post a message", ParameterText: "channel text"},
	}

	res, _ := SearchTools(entries, FindToolsArgs{Queries: []string{"issue"}}, SearchBudget{})
	require.Equal(t, []string{"github__create_issue", "github__search_issues"}, []string{res.Matches[0].Name, res.Matches[1].Name})
	res, _ = SearchTools(entries, FindToolsArgs{Queries: []string{"channel"}}, SearchBudget{})
	require.Equal(t, "slack__post_message", res.Matches[0].Name)
	res, _ = SearchTools(entries, FindToolsArgs{Names: []string{"slack__post_message", "missing"}}, SearchBudget{})
	require.Equal(t, []string{"slack__post_message"}, res.Activated)
	res, _ = SearchTools(entries, FindToolsArgs{}, SearchBudget{})
	require.Empty(t, res.Matches)

	// Caps, limits, and names prioritization/bounds.
	many := make([]FindToolCatalogEntry, 25)
	allNames := make([]string, 25)
	for i := range many {
		many[i] = FindToolCatalogEntry{Name: fmt.Sprintf("server__tool_%02d", i), Description: "common"}
		allNames[i] = many[i].Name
	}
	res, _ = SearchTools(many, FindToolsArgs{Queries: []string{"common"}}, SearchBudget{})
	require.Len(t, res.Matches, findToolsDefaultMatches)
	require.Equal(t, "server__tool_00", res.Matches[0].Name)
	res, _ = SearchTools(many, FindToolsArgs{Queries: []string{"common"}, Limit: 15}, SearchBudget{})
	require.Len(t, res.Matches, 15)
	res, _ = SearchTools(many, FindToolsArgs{Queries: []string{"common"}, Limit: 25}, SearchBudget{})
	require.Len(t, res.Matches, findToolsMaxMatches)
	res, _ = SearchTools(many, FindToolsArgs{Queries: []string{"common"}, Limit: -1}, SearchBudget{})
	require.Len(t, res.Matches, findToolsDefaultMatches)

	res, _ = SearchTools(many, FindToolsArgs{Queries: []string{"common"}, Names: []string{"server__tool_24"}}, SearchBudget{})
	require.Equal(t, "server__tool_24", res.Matches[0].Name)
	res, _ = SearchTools(many, FindToolsArgs{Names: allNames}, SearchBudget{})
	require.Len(t, res.Activated, findToolsMaxMatches)
	res, _ = SearchTools(many, FindToolsArgs{Queries: []string{"common"}, Names: allNames[:12], Limit: 5}, SearchBudget{})
	require.Len(t, res.Matches, 12)

	unknown := make([]string, findToolsMaxNames)
	for i := range unknown {
		unknown[i] = fmt.Sprintf("missing_%02d", i)
	}
	target := []FindToolCatalogEntry{{Name: "server__target", Description: "does things"}}
	res, _ = SearchTools(target, FindToolsArgs{Names: append(slices.Clone(unknown), "server__target")}, SearchBudget{})
	require.Empty(t, res.Activated)
	res, _ = SearchTools(target, FindToolsArgs{Names: append(unknown[:findToolsMaxNames-1], "server__target")}, SearchBudget{})
	require.Equal(t, []string{"server__target"}, res.Activated)

	// Server metadata, multi-term coverage, prefix scoping, case/whitespace/colon/folded collisions.
	srvEntries := []FindToolCatalogEntry{
		{Name: "tracker__create", Description: "Create an item", Server: "tracker", ServerDescription: "Project tracking"},
		{Name: "docs__create", Description: "Create a project document", Server: "docs", ServerDescription: "Documentation"},
	}
	res, _ = SearchTools(srvEntries, FindToolsArgs{Queries: []string{"tracking"}}, SearchBudget{})
	require.Equal(t, []string{"tracker__create"}, res.Activated)
	res, _ = SearchTools(srvEntries, FindToolsArgs{Queries: []string{"project"}}, SearchBudget{})
	require.Equal(t, "docs__create", res.Matches[0].Name)

	covEntries := []FindToolCatalogEntry{{Name: "tracker__update", Description: "Assign labels and update status"}, {Name: "labels__tool", Description: "unrelated"}}
	res, _ = SearchTools(covEntries, FindToolsArgs{Queries: []string{"labels status"}}, SearchBudget{})
	require.Equal(t, "tracker__update", res.Matches[0].Name)

	scoped := []FindToolCatalogEntry{{Name: "ci__status", Description: "Pipeline status", Server: "ci"}, {Name: "github__get_commit", Description: "Get commit status", Server: "github"}}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"github: status", []string{"github__get_commit"}},
		{"github:", []string{"github__get_commit"}},
		{"GitHub: status", []string{"github__get_commit"}},
	} {
		r, _ := SearchTools(scoped, FindToolsArgs{Queries: []string{tc.q}}, SearchBudget{})
		require.Equal(t, tc.want, r.Activated, tc.q)
	}
	res, _ = SearchTools(scoped, FindToolsArgs{Queries: []string{"error: status"}}, SearchBudget{})
	require.Len(t, res.Matches, 2)

	caseColl := []FindToolCatalogEntry{
		{Name: "GitHub__enterprise_status", Description: "Enterprise status", Server: "GitHub"},
		{Name: "github__get_commit", Description: "Get commit status", Server: "github"},
	}
	res, _ = SearchTools(caseColl, FindToolsArgs{Queries: []string{"GitHub: status"}}, SearchBudget{})
	require.Equal(t, []string{"GitHub__enterprise_status"}, res.Activated)
	res, _ = SearchTools(caseColl, FindToolsArgs{Queries: []string{"github: status"}}, SearchBudget{})
	require.Equal(t, []string{"github__get_commit"}, res.Activated)
	res, _ = SearchTools(caseColl, FindToolsArgs{Queries: []string{"GITHUB: status"}}, SearchBudget{})
	require.Len(t, res.Activated, 2)

	res, _ = SearchTools([]FindToolCatalogEntry{{Name: "ſerver__tool", Description: "x", Server: "ſerver"}}, FindToolsArgs{Queries: []string{"Server:"}}, SearchBudget{})
	require.Equal(t, []string{"ſerver__tool"}, res.Activated)
	res, _ = SearchTools([]FindToolCatalogEntry{{Name: "server__tool", Description: "x", Server: "server"}}, FindToolsArgs{Queries: []string{"ſerver:"}}, SearchBudget{})
	require.Equal(t, []string{"server__tool"}, res.Activated)

	padded := []FindToolCatalogEntry{{Name: "_everything___ping", Description: "Ping status", Server: " everything "}, {Name: "everything__status", Description: "Get status", Server: "everything"}}
	res, _ = SearchTools(padded, FindToolsArgs{Queries: []string{"everything: status"}}, SearchBudget{})
	require.Equal(t, []string{"everything__status"}, res.Activated)
	res, _ = SearchTools(padded, FindToolsArgs{Queries: []string{" everything : ping"}}, SearchBudget{})
	require.Equal(t, []string{"_everything___ping"}, res.Activated)

	colons := []FindToolCatalogEntry{{Name: "jira_prod__list_issues", Description: "List issues", Server: "jira:prod"}, {Name: "jira__list_issues", Description: "List issues", Server: "jira"}, {Name: "ci__status", Description: "Issue pipeline", Server: "ci"}}
	res, _ = SearchTools(colons, FindToolsArgs{Queries: []string{"jira:prod: issues"}}, SearchBudget{})
	require.Equal(t, []string{"jira_prod__list_issues"}, res.Activated)
	res, _ = SearchTools(colons, FindToolsArgs{Queries: []string{"jira: issues"}}, SearchBudget{})
	require.Equal(t, []string{"jira__list_issues"}, res.Activated)

	// Query token/count bounds, unicode, schema budget, description summary.
	matchEntry := []FindToolCatalogEntry{{Name: "server__match", Description: "Matches the last token", Server: "server"}}
	res, _ = SearchTools(matchEntry, FindToolsArgs{Queries: []string{strings.Repeat("filler ", findToolsMaxQueryTokens) + "matches"}}, SearchBudget{})
	require.Empty(t, res.Activated)
	qs := make([]string, findToolsMaxQueries+1)
	for i := range qs {
		qs[i] = "filler"
	}
	qs[len(qs)-1] = "matches"
	res, _ = SearchTools(matchEntry, FindToolsArgs{Queries: qs}, SearchBudget{})
	require.Empty(t, res.Activated)
	res, _ = SearchTools(matchEntry, FindToolsArgs{Queries: []string{"matches"}}, SearchBudget{})
	require.Equal(t, []string{"server__match"}, res.Activated)

	uni := []FindToolCatalogEntry{{Name: "docs__検索", Description: "ドキュメント検索"}, {Name: "docs__erstellen", Description: "Dokument ERSTELLEN"}}
	res, _ = SearchTools(uni, FindToolsArgs{Queries: []string{"検索"}}, SearchBudget{})
	require.Equal(t, []string{"docs__検索"}, res.Activated)
	res, _ = SearchTools(uni, FindToolsArgs{Queries: []string{"Erstellen"}}, SearchBudget{})
	require.Equal(t, []string{"docs__erstellen"}, res.Activated)

	weighted := []FindToolCatalogEntry{{Name: "server__big_a", Description: "big", SchemaTokens: 60}, {Name: "server__big_b", Description: "big", SchemaTokens: 60}, {Name: "server__huge", Description: "big", SchemaTokens: 500}}
	res, _ = SearchTools(weighted, FindToolsArgs{Queries: []string{"big"}}, SearchBudget{SchemaTokens: 100, AllowFirstOverBudget: true})
	require.Equal(t, []string{"server__big_a"}, res.Activated)
	res, _ = SearchTools(weighted, FindToolsArgs{Names: []string{"server__huge"}}, SearchBudget{SchemaTokens: 100, AllowFirstOverBudget: true})
	require.Equal(t, []string{"server__huge"}, res.Activated)

	res, _ = SearchTools([]FindToolCatalogEntry{{Name: "server__verbose", Description: strings.Repeat("word ", 100)}}, FindToolsArgs{Names: []string{"server__verbose"}}, SearchBudget{})
	require.LessOrEqual(t, len([]rune(res.Matches[0].Description)), 80)
}

func TestFindToolsContractsAndBudgetReservation(t *testing.T) {
	t.Parallel()

	// Basic call, arg descriptions, serial contract.
	var recorded FindToolsCall
	basic := FindTools(FindToolsOptions{
		Entries: []FindToolCatalogEntry{{Name: "github__create_issue", Description: "Create an issue"}},
		OnCall:  func(_ context.Context, call FindToolsCall) { recorded = call },
	})
	resp, out := runFindTools(t, basic, `{"queries":["issue"]}`)
	require.False(t, resp.IsError)
	require.Equal(t, []string{"github__create_issue"}, out.Activated)
	require.Equal(t, 1, recorded.MatchCount)
	resp, _ = runFindTools(t, basic, `{}`)
	require.True(t, resp.IsError)

	info := basic.Info()
	for _, p := range []string{"queries", "names", "limit"} {
		require.NotEmpty(t, info.Parameters[p].(map[string]any)["description"])
	}
	require.True(t, basic.(interface{ SerialToolCalls() bool }).SerialToolCalls())

	// Direct-call reservation, settlement, refunds, prefix shedding, shared budget.
	newRes := func(budget float64) (fantasy.AgentTool, interface{ ObserveStepToolCalls([]string) }, interface{ ObserveStepToolResults([]string, []bool) }) {
		tl := FindTools(FindToolsOptions{
			Entries:           []FindToolCatalogEntry{{Name: "server__a", SchemaTokens: 60}, {Name: "server__b", SchemaTokens: 50}, {Name: "server__c", SchemaTokens: 30}},
			SchemaTokenBudget: budget,
		})
		return tl, tl.(interface{ ObserveStepToolCalls([]string) }), tl.(interface{ ObserveStepToolResults([]string, []bool) })
	}

	// Direct calls charge once; errored call refunds; successful execution pins reservation.
	tl, obs, set := newRes(100)
	obs.ObserveStepToolCalls([]string{"server__a", "server__a", "unknown", FindToolsName})
	resp, _ = runFindTools(t, tl, `{"names":["server__b"]}`)
	require.True(t, resp.IsError)
	resp, out = runFindTools(t, tl, `{"names":["server__c"]}`)
	require.False(t, resp.IsError)
	require.Equal(t, []string{"server__c"}, out.Activated)

	tl, obs, set = newRes(100)
	obs.ObserveStepToolCalls([]string{"server__a"})
	resp, _ = runFindTools(t, tl, `{"names":["server__b"]}`)
	require.True(t, resp.IsError)
	set.ObserveStepToolResults([]string{"server__a", "unknown"}, []bool{true, true})
	resp, out = runFindTools(t, tl, `{"names":["server__b"]}`)
	require.False(t, resp.IsError)
	require.Equal(t, []string{"server__b"}, out.Activated)

	tl, obs, set = newRes(100)
	obs.ObserveStepToolCalls([]string{"server__a", "server__a"})
	set.ObserveStepToolResults([]string{"server__a", "server__a"}, []bool{false, true})
	resp, _ = runFindTools(t, tl, `{"names":["server__b"]}`)
	require.True(t, resp.IsError)

	// Mixed outcomes admit at first successful call position; aggregate overflow retains prefix; errored prefix promotes next.
	tl, obs, set = newRes(100)
	obs.ObserveStepToolCalls([]string{"server__a", "server__b", "server__a"})
	set.ObserveStepToolResults([]string{"server__a", "server__b", "server__a"}, []bool{true, false, false})
	_, out = runFindTools(t, tl, `{"names":["server__a"]}`)
	require.Empty(t, out.Activated)
	_, out = runFindTools(t, tl, `{"names":["server__b"]}`)
	require.Equal(t, []string{"server__b"}, out.Activated)
	_, out = runFindTools(t, tl, `{"names":["server__c"]}`)
	require.Equal(t, []string{"server__c"}, out.Activated)

	tl, obs, set = newRes(100)
	obs.ObserveStepToolCalls([]string{"server__a", "server__b"})
	set.ObserveStepToolResults([]string{"server__a", "server__b"}, []bool{false, false})
	_, out = runFindTools(t, tl, `{"names":["server__b"]}`)
	require.Empty(t, out.Activated)
	require.Equal(t, 3, out.TotalDeferred)
	_, out = runFindTools(t, tl, `{"names":["server__a"]}`)
	require.Equal(t, []string{"server__a"}, out.Activated)
	_, out = runFindTools(t, tl, `{"names":["server__c"]}`)
	require.Equal(t, []string{"server__c"}, out.Activated)

	tl, obs, set = newRes(100)
	obs.ObserveStepToolCalls([]string{"server__a", "server__b"})
	set.ObserveStepToolResults([]string{"server__a", "server__b"}, []bool{true, false})
	_, out = runFindTools(t, tl, `{"names":["server__b"]}`)
	require.Equal(t, []string{"server__b"}, out.Activated)
	resp, _ = runFindTools(t, tl, `{"names":["server__a"]}`)
	require.True(t, resp.IsError)

	// Over-reserved stays activatable; touched budget skips oversized; repeated claim is free; rejected calls reach OnCall.
	tl, obs, _ = newRes(50)
	obs.ObserveStepToolCalls([]string{"server__a"})
	_, out = runFindTools(t, tl, `{"names":["server__a"]}`)
	require.Equal(t, []string{"server__a"}, out.Activated)
	resp, _ = runFindTools(t, tl, `{"names":["server__c"]}`)
	require.True(t, resp.IsError)

	tl, _, _ = newRes(100)
	_, _ = runFindTools(t, tl, `{"names":["server__a"]}`)
	resp, out = runFindTools(t, tl, `{"names":["server__b","server__c"]}`)
	require.False(t, resp.IsError)
	require.Equal(t, []string{"server__c"}, out.Activated)

	tl, _, _ = newRes(60)
	_, _ = runFindTools(t, tl, `{"names":["server__a"]}`)
	resp, out = runFindTools(t, tl, `{"names":["server__a"]}`)
	require.False(t, resp.IsError)
	require.Equal(t, []string{"server__a"}, out.Activated)
	resp, _ = runFindTools(t, tl, `{"names":["server__c"]}`)
	require.True(t, resp.IsError)

	var calls []FindToolsCall
	rejTool := FindTools(FindToolsOptions{
		Entries:           []FindToolCatalogEntry{{Name: "server__a", SchemaTokens: 60}, {Name: "server__b", SchemaTokens: 50}},
		SchemaTokenBudget: 60,
		OnCall:            func(_ context.Context, call FindToolsCall) { calls = append(calls, call) },
	})
	_, _ = runFindTools(t, rejTool, `{"names":["server__a"]}`)
	_, _ = runFindTools(t, rejTool, `{"names":["server__b"]}`)
	_, _ = runFindTools(t, rejTool, `{}`)
	_, _ = runFindTools(t, rejTool, `{"queries":"github"}`)
	require.Len(t, calls, 4)
	require.Empty(t, calls[0].Rejection)
	require.Equal(t, "budget", calls[1].Rejection)
	require.Equal(t, "arguments", calls[2].Rejection)
	require.Equal(t, "arguments", calls[3].Rejection)

	// Shared schema budget & first over-budget claim.
	shared := FindTools(FindToolsOptions{
		Entries:           []FindToolCatalogEntry{{Name: "server__a", SchemaTokens: 60}, {Name: "server__b", SchemaTokens: 60}, {Name: "server__c", SchemaTokens: 60}, {Name: "server__d", SchemaTokens: 60}},
		SchemaTokenBudget: 200,
	})
	_, out = runFindTools(t, shared, `{"names":["server__a","server__b"]}`)
	require.Equal(t, []string{"server__a", "server__b"}, out.Activated)
	_, out = runFindTools(t, shared, `{"names":["server__c","server__d"]}`)
	require.Equal(t, []string{"server__c"}, out.Activated)
	resp, _ = runFindTools(t, shared, `{"names":["server__d"]}`)
	require.True(t, resp.IsError)

	huge := FindTools(FindToolsOptions{
		Entries:           []FindToolCatalogEntry{{Name: "server__huge", SchemaTokens: 500}, {Name: "server__other", SchemaTokens: 60}},
		SchemaTokenBudget: 200,
	})
	_, out = runFindTools(t, huge, `{"names":["server__huge"]}`)
	require.Equal(t, []string{"server__huge"}, out.Activated)
	resp, _ = runFindTools(t, huge, `{"names":["server__huge"]}`)
	require.False(t, resp.IsError)
	resp, _ = runFindTools(t, huge, `{"names":["server__other"]}`)
	require.True(t, resp.IsError)
}

func TestBuildFindToolsDescription(t *testing.T) {
	t.Parallel()
	entries := []FindToolCatalogEntry{
		{Name: "zeta__last", Description: "Last tool. More detail", Server: "zeta", ServerDescription: strings.Repeat("z", 80)},
		{Name: "alpha__second", Description: strings.Repeat("x", 100), Server: "alpha", ServerDescription: "Alpha server"},
		{Name: "alpha__first", Description: "First tool\nmore detail", Server: "alpha", ServerDescription: "Alpha server"},
	}
	desc := buildFindToolsDescription(entries, 0)
	require.Less(t, strings.Index(desc, "## alpha"), strings.Index(desc, "## zeta"))
	require.Less(t, strings.Index(desc, "alpha__first"), strings.Index(desc, "alpha__second"))
	require.Contains(t, desc, "First tool")
	require.NotContains(t, desc, "more detail")
	require.Contains(t, desc, "...")

	many := make([]FindToolCatalogEntry, 300)
	for i := range many {
		many[i] = FindToolCatalogEntry{Name: fmt.Sprintf("server__tool_%03d_%s", i, strings.Repeat("n", 40)), Description: strings.Repeat("description ", 20), Server: "server"}
	}
	degraded := buildFindToolsDescription(many, 0)
	require.Contains(t, degraded, "## server (300 tools)")
	require.NotContains(t, degraded, "server__tool_000")

	manySrvs := make([]FindToolCatalogEntry, 500)
	for i := range manySrvs {
		srv := fmt.Sprintf("server_%03d_%s", i, strings.Repeat("s", 40))
		manySrvs[i] = FindToolCatalogEntry{Name: srv + "__tool", Server: srv}
	}
	exceeded := buildFindToolsDescription(manySrvs, 0)
	require.Contains(t, exceeded, "500 deferred tools across 500 servers.")
	require.NotContains(t, exceeded, "## server_000")
	require.LessOrEqual(t, estimatedFindToolsTokens(exceeded), float64(findToolsCatalogTokens))
	require.NotContains(t, buildFindToolsDescription(entries, 150), "First tool")
}
