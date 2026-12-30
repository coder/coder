package mcpclient_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
)

func TestFilterResults(t *testing.T) {
	t.Parallel()

	const (
		rows  = `[{"id":9007199254740993,"state":"open","user":{"login":"ann","url":"u"},"labels":[{"name":"bug","color":"red"}]},{"id":2,"user":{"login":"bob","url":"u"},"labels":[]}]`
		page  = `{"items":` + rows + `,"next":9007199254740993,"tags":[]}`
		names = `["id","labels","labels.color","labels.name","state","user.login","user.url"]`
	)

	// IDs are not summed, and titles have too many values to count.
	var longRows, longWant []string
	for i := range 12 {
		n, login := 2, "ann"
		if i == 11 {
			n, login = 5, "bob"
		}
		row := fmt.Sprintf(`{"id":7,"n":%d,"number":%d,"repo_id":9,"title":"t%d","user":{"login":%q}`, n, i, i, login)
		longRows = append(longRows, row+`,"body":"long text"}`)
		longWant = append(longWant, row+`}`)
	}
	longList := `[` + strings.Join(longRows, ",") + `]`
	fullPage := `[{"n":1}` + strings.Repeat(`,{"n":2}`, 9) + `]`

	for _, tc := range []struct {
		name   string
		args   string
		result string
		// want is empty when the model must get the result unchanged.
		want string
	}{
		{name: "NotRequested", args: `"select_fields":[],"count_by":""`, result: rows},
		{name: "NotJSON", args: `"select_fields":["id"]`, result: "Found:\n" + rows},
		{name: "NotSmaller", args: `"select_fields":["title"]`, result: `{"id":1}`},

		{name: "FieldsOfList", args: `"select_fields":["id","user.login"]`, result: rows, want: `[{"id":9007199254740993,"user":{"login":"ann"}},{"id":2,"user":{"login":"bob"}}]`},
		{name: "FieldsOfNestedList", args: `"select_fields":["labels.name"]`, result: rows, want: `[{"labels":[{"name":"bug"}]},{"labels":[]}]`},
		{name: "FieldsOfPageKeepCursor", args: `"select_fields":["id"]`, result: page, want: `{"items":[{"id":9007199254740993},{"id":2}],"next":9007199254740993}`},
		{name: "FieldsOfPageByFullPath", args: `"select_fields":["items.id"]`, result: page, want: `{"items":[{"id":9007199254740993},{"id":2}]}`},
		{name: "FieldsOfObject", args: `"select_fields":["title","author.login"]`, result: `{"title":"a","body":"long text","author":null}`, want: `{"author":null,"title":"a"}`},
		{name: "FieldAndItsParent", args: `"select_fields":["user.login","user","user.url"]`, result: rows, want: `[{"user":{"login":"ann","url":"u"}},{"user":{"login":"bob","url":"u"}}]`},
		{name: "SomeFieldsUnknown", args: `"select_fields":["state","title"]`, result: rows, want: `{"available_fields":` + names + `,"result":[{"state":"open"},{}],"unknown_fields":["title"]}`},
		{name: "AllFieldsUnknown", args: `"select_fields":["title"]`, result: rows, want: `{"available_fields":` + names + `,"unknown_fields":["title"]}`},

		{name: "CountList", args: `"count_by":"user.login"`, result: rows, want: `{"items":{"count_by":"user.login","counts":{"ann":1,"bob":1},"rows_on_this_page":2}}`},
		{name: "CountMissingAsNull", args: `"count_by":"state"`, result: rows, want: `{"items":{"count_by":"state","counts":{"null":1,"open":1},"rows_on_this_page":2}}`},
		{name: "CountPageByFullPath", args: `"count_by":"items.user.login"`, result: page, want: `{"items":{"count_by":"user.login","counts":{"ann":1,"bob":1},"rows_on_this_page":2},"next":9007199254740993,"tags":[]}`},
		{name: "CountObjects", args: `"count_by":"user"`, result: rows},
		{name: "CountTwoLists", args: `"count_by":"id"`, result: `{"a":` + rows + `,"b":` + rows + `}`},

		{name: "WhereKeepsMatchingRows", args: `"where":{"user.login":"^a"},"select_fields":["id"]`, result: rows, want: `{"items":[{"id":9007199254740993}],"matched_on_this_page":"1 of 2"}`},
		{name: "WhereAllMustMatch", args: `"where":{"id":"^2$","user.login":"^a"},"select_fields":["id"]`, result: page, want: `{"items":[],"matched_on_this_page":"0 of 2","next":9007199254740993}`},
		{name: "WhereMissingNeverMatches", args: `"where":{"state":""},"count_by":"items.id"`, result: page, want: `{"items":{"count_by":"id","counts":{"9007199254740993":1},"rows_on_this_page":1},"matched_on_this_page":"1 of 2","next":9007199254740993,"tags":[]}`},
		{name: "WhereInNestedList", args: `"where":{"labels.name":"bug"},"select_fields":["id"]`, result: rows, want: `{"items":[{"id":9007199254740993}],"matched_on_this_page":"1 of 2"}`},
		{name: "WhereUnknownField", args: `"where":{"title":"a"}`, result: rows, want: `{"available_fields":` + names + `,"unknown_fields":["title"]}`},
		{name: "WhereInvalidPattern", args: `"where":{"id":"("}`, result: rows, want: `{"error":"where.id: error parsing regexp: missing closing ): ` + "`(`" + `"}`},
		{name: "WhereEmptyList", args: `"where":{"id":"1"}`, result: `{"items":[]}`},

		{name: "SumOnly", args: `"sum_fields":["n"]`, result: `{"total":3,"items":[{"n":9007199254740993},{"n":2},{}]}`, want: `{"sums_on_this_page":{"n":9007199254740995},"total":3}`},
		{name: "SumOfMatchingRowsWithFields", args: `"where":{"f":"go$"},"sum_fields":["n"],"select_fields":["f"]`, result: `[{"f":"a.go","n":1.5},{"f":"b.md","n":4},{"f":"c.go","n":2}]`, want: `{"items":[{"f":"a.go"},{"f":"c.go"}],"matched_on_this_page":"2 of 3","sums_on_this_page":{"n":3.5}}`},
		{name: "SumSkipsText", args: `"sum_fields":["f","n"]`, result: `[{"f":"a","n":1}]`, want: `{"sums_on_this_page":{"n":1}}`},

		{name: "TotalsOfLongList", args: `"select_fields":["id","n","number","repo_id","title","user.login"]`, result: longList, want: `{"counts_on_this_page":{"user.login":{"ann":11,"bob":1}},"items":[` + strings.Join(longWant, ",") + `],"rows_on_this_page":12,"sums_on_this_page":{"n":27}}`},
		{name: "FullPageMayHaveMore", args: `"where":{"n":"1"},"select_fields":["n"]`, result: fullPage, want: `{"items":[{"n":1}],"matched_on_this_page":"1 of 10","more_pages":"This page has exactly 10 rows, so there may be more. Get the next page, with the same page size, before you answer about the whole list."}`},
		{name: "FullPageWithCursor", args: `"where":{"n":"1"},"select_fields":["n"]`, result: `{"items":` + fullPage + `,"next":"x"}`, want: `{"items":[{"n":1}],"matched_on_this_page":"1 of 10","next":"x"}`},
		{name: "TotalsOfMatchingRows", args: `"where":{"user.login":"ann"},"select_fields":["items.n"]`, result: `{"items":` + longList + `}`, want: `{"items":[` + strings.TrimSuffix(strings.Repeat(`{"n":2},`, 11), ",") + `],"matched_on_this_page":"11 of 12","rows_on_this_page":11,"sums_on_this_page":{"n":22}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var sent string
			tool := makeTool("list")
			tool.tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
			tool.handler = func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				sent = string(req.Params.Arguments)
				return textToolResult(tc.result), nil
			}
			wrapped := connectOne(t, tool)
			filterer, ok := wrapped.(mcpclient.ResultFilterer)
			require.True(t, ok)
			require.True(t, filterer.CanFilterResults())
			filterer.FilterResults()

			resp, err := wrapped.Run(t.Context(), fantasy.ToolCall{Input: `{"page":1,` + tc.args + `}`})
			require.NoError(t, err)
			want := tc.want
			if want == "" {
				want = tc.result
			}
			// JSONEq would not notice a rounded ID.
			require.Equal(t, want, resp.Content)
			require.JSONEq(t, `{"page":1}`, sent)
		})
	}
}

func TestCanFilterResults(t *testing.T) {
	t.Parallel()

	require.False(t, connectOne(t, makeTool("create")).(mcpclient.ResultFilterer).CanFilterResults(), "not read-only")

	for _, name := range []string{"select_fields", "where", "sum_fields", "count_by"} {
		tool := makeTool("stats")
		tool.tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
		tool.tool.InputSchema = map[string]any{"type": "object", "properties": map[string]any{name: map[string]any{"type": "integer"}}}
		require.False(t, connectOne(t, tool).(mcpclient.ResultFilterer).CanFilterResults(), "own %s argument", name)
	}
}

func connectOne(t *testing.T, tool testTool) fantasy.AgentTool {
	t.Helper()
	ts := newTestMCPServer(t, tool)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	tools, _, cleanup := mcpclient.ConnectAll(t.Context(), logger, []mcpclient.Server{makeConfig("srv", ts.URL)}, nil, uuid.Nil, nil, nil, testMCPHTTPClient(nil))
	t.Cleanup(cleanup)
	require.Len(t, tools, 1)
	return tools[0]
}
