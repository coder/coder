package workspacesdk

import (
	"context"
	"io"
	"math"
	"net"
	"net/http"
	neturl "net/url"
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
