package workspacesdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestDecodeAgentJSONLimit(t *testing.T) {
	t.Parallel()

	for _, prefix := range []string{`{"name":"`, `{}`} {
		src := &countingReader{prefix: prefix, size: math.MaxInt64}
		body := newLimitedResponseBody(io.NopCloser(src), 1024)
		err := decodeAgentJSON(&http.Response{Body: body}, &struct{}{})
		require.ErrorContains(t, err, "workspace agent response exceeds 1024 bytes")
		require.EqualValues(t, 1025, src.read)
	}
}

// TestDecodeAgentJSONIgnoresContentLength checks that the declared
// Content-Length does not size the read buffer, so a response that
// declares the byte limit and sends nothing allocates almost nothing.
func TestDecodeAgentJSONIgnoresContentLength(t *testing.T) {
	t.Parallel()

	src := &largestReadReader{}
	res := &http.Response{
		ContentLength: agentResponseMaxBytes,
		Body:          newLimitedResponseBody(io.NopCloser(src), agentResponseMaxBytes),
	}
	err := decodeAgentJSON(res, &struct{}{})
	require.ErrorContains(t, err, "unexpected end of JSON input")
	require.Positive(t, src.largest)
	require.LessOrEqual(t, src.largest, 64<<10)
}

// largestReadReader sends no bytes and records the largest buffer that
// it was offered.
type largestReadReader struct {
	largest int
}

func (r *largestReadReader) Read(p []byte) (int, error) {
	r.largest = max(r.largest, len(p))
	return 0, io.EOF
}

// TestScanAgentJSON compares scanAgentJSON with the values, array
// elements, and depth that json.Decoder tokens report.
func TestScanAgentJSON(t *testing.T) {
	t.Parallel()

	docs := []string{
		`null`, `0`, `-1.5e+10`, `"x"`, `true`, `[]`, `{}`, " \n[ ] \n",
		`{"a":1,"b":[true,false,null],"c":{"d":"e"}}`,
		`{"k:ey" : "va\"l:ue", "\\":"\\\\", "u":"\u00e9\u2028é", "s" :[ "a" , "b:" ], "\"":"\":"}`,
		`[[[[]]],[{}],{"x":[{"y":[1,2.5,-3e-2]}]}]`,
		`["a\\", ":", {"\\\"":":"}]`,
	}
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // Deterministic test data.
	for range 200 {
		v := randomJSON(rng, 6)
		data, err := json.Marshal(v)
		require.NoError(t, err)
		indented, err := json.MarshalIndent(v, "", "  ")
		require.NoError(t, err)
		docs = append(docs, string(data), string(indented))
	}
	for _, doc := range docs {
		want := tokenJSONLimits(t, doc)
		data := []byte(doc)
		n, err := scanAgentJSON(data, want)
		require.NoError(t, err, doc)
		require.Empty(t, strings.TrimSpace(doc[n:]), doc)
		fewer := want
		fewer.maxValues--
		_, err = scanAgentJSON(data, fewer)
		require.ErrorContains(t, err, "JSON values", doc)
		if want.maxElements > 0 {
			fewer = want
			fewer.maxElements--
			_, err = scanAgentJSON(data, fewer)
			require.ErrorContains(t, err, "JSON array elements", doc)
		}
		if want.maxDepth > 0 {
			fewer = want
			fewer.maxDepth--
			_, err = scanAgentJSON(data, fewer)
			require.ErrorContains(t, err, "nesting depth", doc)
		}
	}

	// Only the first value counts, since only it is decoded.
	for doc, want := range map[string]int{
		`{"a":[1,2]} [3,4,5]`: len(`{"a":[1,2]}`),
		` 12 [3,4,5]`:         len(` 12`),
		`"a\"" [3,4,5]`:       len(`"a\""`),
	} {
		n, err := scanAgentJSON([]byte(doc), agentJSONLimits{maxValues: 4, maxElements: 2, maxDepth: 2})
		require.NoError(t, err, doc)
		require.Equal(t, want, n, doc)
	}

	// Malformed bodies end the scan without a panic and fail to decode.
	limits := agentJSONLimitsFor(reflect.TypeFor[any]())
	for _, doc := range []string{"", "]", "]{", "}[[", "]]][[[", `"`, `"\`, `{"a":`, `{"a"`, `[1,`, `[}`, ":", ",,,"} {
		n, err := scanAgentJSON([]byte(doc), limits)
		require.NoError(t, err, doc)
		require.LessOrEqual(t, n, len(doc), doc)
		require.Error(t, json.Unmarshal([]byte(doc[:n]), new(any)), doc)
	}
}

func FuzzScanAgentJSON(f *testing.F) {
	for _, seed := range []string{
		`{"a":[1,{"b":"c\""}],"d":null}`, `[[[]],{}]`, `"x"`, ` 1 2`, `]{`, `{"a":`, `["\`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		n, err := scanAgentJSON(data, agentJSONLimits{maxValues: math.MaxInt, maxElements: math.MaxInt, maxDepth: agentResponseMaxDepth})
		if err != nil {
			require.ErrorContains(t, err, "nesting depth")
			return
		}
		require.LessOrEqual(t, n, len(data))
		if !json.Valid(data) {
			return
		}
		require.Empty(t, bytes.TrimSpace(data[n:]))
		_, err = scanAgentJSON(data, tokenJSONLimits(t, string(data)))
		require.NoError(t, err)
	})
}

// tokenJSONLimits returns the values, not including object keys, the
// array elements, and the nesting depth of doc from json.Decoder tokens.
func tokenJSONLimits(t testing.TB, doc string) agentJSONLimits {
	t.Helper()

	var limits agentJSONLimits
	dec := json.NewDecoder(strings.NewReader(doc))
	var objects []bool
	expectKey := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return limits
		}
		require.NoError(t, err, doc)
		if _, ok := tok.(string); ok && expectKey {
			expectKey = false
			continue
		}
		switch tok {
		case json.Delim('}'), json.Delim(']'):
			objects = objects[:len(objects)-1]
		default:
			limits.maxValues++
			if len(objects) > 0 && !objects[len(objects)-1] {
				limits.maxElements++
			}
			if tok == json.Delim('{') || tok == json.Delim('[') {
				objects = append(objects, tok == json.Delim('{'))
				limits.maxDepth = max(limits.maxDepth, len(objects))
			}
		}
		expectKey = len(objects) > 0 && objects[len(objects)-1] && tok != json.Delim('[')
	}
}

func randomJSON(rng *rand.Rand, depth int) any {
	kinds := 8
	if depth == 0 {
		kinds = 5
	}
	switch rng.IntN(kinds) {
	case 0:
		return nil
	case 1:
		return rng.IntN(2) == 0
	case 2:
		return rng.NormFloat64() * 1e6
	case 3, 4:
		return randomJSONString(rng)
	case 5, 6:
		object := map[string]any{}
		for range rng.IntN(5) {
			object[randomJSONString(rng)] = randomJSON(rng, depth-1)
		}
		return object
	default:
		array := make([]any, rng.IntN(5))
		for i := range array {
			array[i] = randomJSON(rng, depth-1)
		}
		return array
	}
}

func randomJSONString(rng *rand.Rand) string {
	chars := []rune("ab:\"\\,{}[] é\n\t\u2028")
	s := make([]rune, rng.IntN(6))
	for i := range s {
		s[i] = chars[rng.IntN(len(chars))]
	}
	return string(s)
}

func TestAgentJSONLimitsFor(t *testing.T) {
	t.Parallel()

	// share is the decoded size that each half of the heap target allows.
	const share = agentResponseHeapTarget / 2 / allocPeakFactor
	type node struct {
		Next *node
		Pad  [56]byte
	}
	for _, tc := range []struct {
		name     string
		typ      reflect.Type
		values   int
		elements int
	}{
		// Struct fields and types that decode themselves allocate at
		// most their bytes.
		{"Fields", reflect.TypeFor[struct {
			A string
			B int
			C json.RawMessage
			D time.Time
		}](), share / minValueCost, share / minValueCost},
		{"Slice", reflect.TypeFor[struct{ A [][100]byte }](), share / minValueCost, share / 100},
		// Pointer targets are charged to the array element that holds
		// them.
		{"PointerElements", reflect.TypeFor[[]*[100]byte](), share / minValueCost, share / (8 + 100)},
		{"PointerFields", reflect.TypeFor[[]struct {
			A *[100]byte
			B [2]*[50]byte
		}](), share / minValueCost, share / (24 + 100 + 2*50)},
		// A map is charged to the element that holds it, with its first
		// group, and each entry is charged as a value.
		{"Maps", reflect.TypeFor[[]map[string]int64](), share / (16 + 8 + mapEntryOverhead), share / (8 + mapBaseCost + mapGroupSlots*(16+8))},
		{"Interface", reflect.TypeFor[any](), share / anyValueCost, share / anyValueCost},
		// A recursive type can nest pointer targets as deep as its JSON.
		{"Recursive", reflect.TypeFor[node](), share / 64, share / 64},
	} {
		limits := agentJSONLimitsFor(tc.typ)
		require.Equal(t, agentJSONLimits{maxValues: tc.values, maxElements: tc.elements, maxDepth: agentResponseMaxDepth}, limits, tc.name)
	}
}

// TestDecodeAgentJSONBudgets checks that each response gets the budgets
// of the type it decodes into, lowered by the request's value budget.
func TestDecodeAgentJSONBudgets(t *testing.T) {
	t.Parallel()

	decode := func(body string, v any, maxValues int) error {
		limited := newLimitedResponseBody(io.NopCloser(strings.NewReader(body)), 64<<20)
		limited.maxValues = maxValues
		return decodeAgentJSON(&http.Response{Body: limited}, v)
	}
	for _, tc := range []struct {
		name   string
		v      any
		prefix string
	}{
		{"ContextConfig", &ContextConfigResponse{}, `{"parts":[`},
		{"Devcontainers", &codersdk.WorkspaceAgentListContainersResponse{}, `{"devcontainers":[`},
		{"ListeningPorts", &codersdk.WorkspaceAgentListeningPortsResponse{}, `{"ports":[`},
		{"LS", &LSResponse{}, `{"contents":[`},
	} {
		limits := agentJSONLimitsFor(reflect.TypeOf(tc.v).Elem())
		_, err := scanAgentJSON([]byte(repeatJSON(tc.prefix, `{}`, limits.maxElements, `]}`)), limits)
		require.NoError(t, err, tc.name)
		err = decode(repeatJSON(tc.prefix, `{}`, limits.maxElements+1, `]}`), tc.v, 0)
		require.ErrorContains(t, err, fmt.Sprintf("exceeds %d JSON array elements", limits.maxElements), tc.name)
	}

	// CallMCPTool lowers its budget for coderd's second decode. The
	// response, its content and result, and structuredContent are four
	// values.
	structured := func(n int) string {
		return repeatJSON(`{"content":null,"result":{"structuredContent":[`, `0`, n, `]}}`)
	}
	require.NoError(t, decode(structured(callMCPToolMaxValues-4), &CallMCPToolResponse{}, callMCPToolMaxValues))
	err := decode(structured(callMCPToolMaxValues-3), &CallMCPToolResponse{}, callMCPToolMaxValues)
	require.ErrorContains(t, err, fmt.Sprintf("exceeds %d JSON values", callMCPToolMaxValues))
	// A table of 10,000 rows of 10 columns still fits.
	row := `{"id":1,"name":"n","a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":true,"h":null}`
	require.NoError(t, decode(repeatJSON(`{"content":null,"result":{"content":[],"structuredContent":{"rows":[`, row, 10_000, `]}}}`), &CallMCPToolResponse{}, callMCPToolMaxValues))

	// LS accepts every listing of realistic entries that fits in
	// agentResponseMaxBytes. A path at PATH_MAX has at most 2,048
	// components.
	prefix := `{"absolute_path":[` + strings.Repeat(`"a",`, 2047) + `"a"],"absolute_path_string":"` + strings.Repeat("/a", 2048) + `","contents":[`
	entry := `{"name":"a","absolute_path_string":"/a","is_dir":true}`
	n := (int(agentResponseMaxBytes) - len(prefix) - len(`]}`) + 1) / (len(entry) + 1)
	body := []byte(repeatJSON(prefix, entry, n, `]}`))
	require.LessOrEqual(t, len(body), int(agentResponseMaxBytes))
	require.True(t, json.Valid(body))
	scanned, err := scanAgentJSON(body, agentJSONLimitsFor(reflect.TypeFor[LSResponse]()))
	require.NoError(t, err)
	require.Equal(t, len(body), scanned)
}

// TestDecodeAgentJSONHeap decodes the costliest bodies that the budgets
// accept and checks that decoding allocates less than
// agentResponseHeapTarget in all, which bounds its peak heap.
//
//nolint:paralleltest // Other tests would add to the allocations measured.
func TestDecodeAgentJSONHeap(t *testing.T) {
	if testutil.RaceEnabled() {
		t.Skip("the race detector makes these decodes slow")
	}

	contextConfig := agentJSONLimitsFor(reflect.TypeFor[ContextConfigResponse]())
	containers := agentJSONLimitsFor(reflect.TypeFor[codersdk.WorkspaceAgentListContainersResponse]())
	ls := agentJSONLimitsFor(reflect.TypeFor[LSResponse]())
	// mcpBlocks fills CallMCPTool's budget with content blocks of
	// perBlock values each.
	mcpBlocks := func(block string, perBlock int) string {
		return repeatJSON(`{"content":null,"result":{"content":[`, block, (callMCPToolMaxValues-4)/perBlock, `]}}`)
	}
	for _, tc := range []struct {
		name      string
		body      string
		maxValues int
		decode    func(*http.Response) error
	}{
		{"ContextConfig", repeatJSON(`{"parts":[`, `{}`, contextConfig.maxElements, `]}`), 0, decodeAgentJSONInto[ContextConfigResponse]},
		{"Devcontainers", repeatJSON(`{"devcontainers":[`, `{"container":{"labels":{"a":""}},"agent":{}}`, containers.maxElements, `]}`), 0, decodeAgentJSONInto[codersdk.WorkspaceAgentListContainersResponse]},
		{"LS", repeatJSON(`{"contents":[`, `{}`, ls.maxElements, `]}`), 0, decodeAgentJSONInto[LSResponse]},
		{"MCPMeta", mcpBlocks(`{"type":"text","_meta":{}}`, 3), callMCPToolMaxValues, decodeMCPResult},
		{"MCPToolUse", mcpBlocks(`{"type":"tool_use","id":"","name":"","input":{},"_meta":{}}`, 6), callMCPToolMaxValues, decodeMCPResult},
	} {
		limited := newLimitedResponseBody(io.NopCloser(strings.NewReader(tc.body)), 64<<20)
		limited.maxValues = tc.maxValues
		var err error
		allocated := allocatedBy(func() {
			err = tc.decode(&http.Response{Body: limited})
		})
		require.NoError(t, err, tc.name)
		t.Logf("%s: %d MiB allocated", tc.name, allocated>>20)
		require.Less(t, allocated, uint64(agentResponseHeapTarget), tc.name)
	}
}

func decodeAgentJSONInto[T any](res *http.Response) error {
	var v T
	return decodeAgentJSON(res, &v)
}

// decodeMCPResult decodes a CallMCPTool response, then its result as
// coderd's mcpCallResult does.
func decodeMCPResult(res *http.Response) error {
	var resp CallMCPToolResponse
	if err := decodeAgentJSON(res, &resp); err != nil {
		return err
	}
	var result *mcp.CallToolResult
	return json.Unmarshal(resp.Result, &result)
}

// allocatedBy returns the bytes that the process allocates while f runs.
func allocatedBy(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// repeatJSON joins n copies of item with commas between prefix and
// suffix.
func repeatJSON(prefix, item string, n int, suffix string) string {
	return prefix + strings.TrimSuffix(strings.Repeat(item+",", n), ",") + suffix
}
