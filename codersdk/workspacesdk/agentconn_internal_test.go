package workspacesdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	neturl "net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

func TestWritePTYInitDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// A connected agent can stop reading before accepting the init frame.
		conn, agent := net.Pipe()
		defer conn.Close()
		defer agent.Close()
		ctx := testutil.Context(t, testutil.WaitShort)
		// Bound the test even if the write ignores the setup deadline.
		require.NoError(t, conn.SetWriteDeadline(time.Now().Add(time.Minute)))
		require.ErrorIs(t, writePTYInit(ctx, conn, AgentReconnectingPTYInit{}), context.DeadlineExceeded)
	})
}

func TestAgentAPIPath(t *testing.T) {
	t.Parallel()

	t.Run("encodes reserved query characters", func(t *testing.T) {
		t.Parallel()

		path := "/tmp/a&b ?#%c.md"
		got := agentAPIPath("/api/v0/resolve-path", neturl.Values{
			"path": []string{path},
		})

		parsed, err := neturl.Parse(got)
		require.NoError(t, err)
		require.Equal(t, "/api/v0/resolve-path", parsed.Path)
		require.Equal(t, path, parsed.Query().Get("path"))
	})

	t.Run("preserves all query values", func(t *testing.T) {
		t.Parallel()

		got := agentAPIPath("/api/v0/read-file-lines", neturl.Values{
			"path":               []string{"/tmp/plan v1#.md"},
			"offset":             []string{"10"},
			"limit":              []string{"20"},
			"max_file_size":      []string{"30"},
			"max_line_bytes":     []string{"40"},
			"max_response_lines": []string{"50"},
			"max_response_bytes": []string{"60"},
		})

		parsed, err := neturl.Parse(got)
		require.NoError(t, err)
		require.Equal(t, "/api/v0/read-file-lines", parsed.Path)
		require.Equal(t, "/tmp/plan v1#.md", parsed.Query().Get("path"))
		require.Equal(t, "10", parsed.Query().Get("offset"))
		require.Equal(t, "20", parsed.Query().Get("limit"))
		require.Equal(t, "30", parsed.Query().Get("max_file_size"))
		require.Equal(t, "40", parsed.Query().Get("max_line_bytes"))
		require.Equal(t, "50", parsed.Query().Get("max_response_lines"))
		require.Equal(t, "60", parsed.Query().Get("max_response_bytes"))
	})

	t.Run("debug logs zero after", func(t *testing.T) {
		t.Parallel()

		got := debugLogsPath(time.Time{})
		require.Equal(t, "/debug/logs", got)
	})

	t.Run("debug logs after", func(t *testing.T) {
		t.Parallel()

		after := time.Date(2026, 5, 18, 12, 34, 56, 789, time.FixedZone("test", -7*60*60))
		got := debugLogsPath(after)
		parsed, err := neturl.Parse(got)
		require.NoError(t, err)
		require.Equal(t, "/debug/logs", parsed.Path)
		require.Equal(t, after.UTC().Format(time.RFC3339Nano), parsed.Query().Get("after"))
	})
}

// countingReader serves filler bytes after a prefix, up to size bytes,
// and records how many bytes the consumer pulled.
type countingReader struct {
	prefix string
	size   int64
	read   int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.read >= r.size {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) && r.read < r.size {
		if int(r.read) < len(r.prefix) {
			p[n] = r.prefix[r.read]
		} else {
			p[n] = 'a'
		}
		n++
		r.read++
	}
	return n, nil
}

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

// TestScanAgentJSON compares scanAgentJSON with the values and depth
// that json.Decoder tokens report.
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
		values, depth := tokenJSONBudget(t, doc)
		data := []byte(doc)
		n, err := scanAgentJSON(data, values, depth)
		require.NoError(t, err, doc)
		require.Empty(t, strings.TrimSpace(doc[n:]), doc)
		_, err = scanAgentJSON(data, values-1, depth)
		require.ErrorContains(t, err, "JSON values", doc)
		if depth > 0 {
			_, err = scanAgentJSON(data, values, depth-1)
			require.ErrorContains(t, err, "nesting depth", doc)
		}
	}

	// Only the first value counts, since only it is decoded.
	for doc, want := range map[string]int{
		`{"a":[1,2]} [3,4,5]`: len(`{"a":[1,2]}`),
		` 12 [3,4,5]`:         len(` 12`),
		`"a\"" [3,4,5]`:       len(`"a\""`),
	} {
		n, err := scanAgentJSON([]byte(doc), 4, 2)
		require.NoError(t, err, doc)
		require.Equal(t, want, n, doc)
	}
}

// tokenJSONBudget counts the values, not including object keys, and the
// nesting depth of doc from json.Decoder tokens.
func tokenJSONBudget(t *testing.T, doc string) (values, depth int) {
	t.Helper()

	dec := json.NewDecoder(strings.NewReader(doc))
	var objects []bool
	expectKey := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return values, depth
		}
		require.NoError(t, err, doc)
		if _, ok := tok.(string); ok && expectKey {
			expectKey = false
			continue
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			values++
			objects = append(objects, tok == json.Delim('{'))
			depth = max(depth, len(objects))
		case json.Delim('}'), json.Delim(']'):
			objects = objects[:len(objects)-1]
		default:
			values++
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

// TestLSResponseMaxValues checks that LS accepts every listing of
// realistic entries that fits in agentResponseMaxBytes, which the
// default value budget would reject.
func TestLSResponseMaxValues(t *testing.T) {
	t.Parallel()

	// A path at PATH_MAX has at most 2,048 components.
	path := strings.Repeat("/a", 2048)
	prefix := `{"absolute_path":[` + strings.Repeat(`"a",`, 2047) + `"a"],"absolute_path_string":"` + path + `","contents":[`
	for _, entry := range []string{
		lsMinEntry,
		`{"name":"a","absolute_path_string":"/a","is_dir":false},`,
	} {
		n := (int(agentResponseMaxBytes) - len(prefix) - len(`]}`)) / len(entry)
		body := []byte(prefix + strings.TrimSuffix(strings.Repeat(entry, n), ",") + `]}`)
		require.LessOrEqual(t, len(body), int(agentResponseMaxBytes))
		require.True(t, json.Valid(body))
		n, err := scanAgentJSON(body, lsResponseMaxValues, agentResponseMaxDepth)
		require.NoError(t, err)
		require.Equal(t, len(body), n)
		_, err = scanAgentJSON(body, agentResponseMaxValues, agentResponseMaxDepth)
		require.ErrorContains(t, err, "JSON values")
	}
}

func TestLimitedResponseBody(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		limit   int64
		size    int64
		wantErr bool
	}{
		{name: "AtLimit", limit: 16, size: 16},
		{name: "OverLimit", limit: 16, size: 1 << 20, wantErr: true},
		{name: "MaxLimit", limit: math.MaxInt64, size: 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			src := &countingReader{size: tc.size}
			body := newLimitedResponseBody(io.NopCloser(src), tc.limit)
			got, err := io.ReadAll(body)
			if tc.wantErr {
				require.ErrorContains(t, err, "workspace agent response exceeds 16 bytes")
				require.LessOrEqual(t, src.read, tc.limit+1)
			} else {
				require.NoError(t, err)
			}
			require.Len(t, got, 16)
		})
	}
}

// TestAgentRequestDefaultResponseLimit covers the limit for requests
// without a per-call limit, such as ListeningPorts. It reads from memory
// because streaming 32 MiB through an in-process tailnet is too slow for
// CI.
func TestAgentRequestDefaultResponseLimit(t *testing.T) {
	t.Parallel()

	src := &countingReader{size: agentResponseMaxBytes + 1}
	body := newLimitedResponseBody(io.NopCloser(src), agentRequestOptions{}.responseLimit())
	n, err := io.Copy(io.Discard, body)
	require.ErrorContains(t, err, "workspace agent response exceeds 33554432 bytes")
	require.Equal(t, agentResponseMaxBytes, n)
}
