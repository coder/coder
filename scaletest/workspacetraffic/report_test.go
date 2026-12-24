package workspacetraffic_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/harness"
	"github.com/coder/coder/v2/scaletest/workspacetraffic"
	"github.com/coder/coder/v2/testutil"
)

func TestFailureReport(t *testing.T) {
	t.Parallel()

	reconnect := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if id := req.URL.Query().Get("reconnect"); id != "" {
			select {
			case reconnect <- id:
			default:
			}
		}
		http.Error(w, "private response", http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)

	// More simultaneous failures than the progress reporter will print. Leave
	// a gap in the IDs as the CLI does for a workspace without an agent.
	const count = 12
	h := harness.NewTestHarness(harness.ConcurrentExecutionStrategy{}, nil)
	h.SetProgressWriter(io.Discard)
	runners := make([]*workspacetraffic.Runner, count+1)
	ids := make(map[int]uuid.UUID)
	for i := 1; i <= count; i++ {
		client := codersdk.New(u, codersdk.WithHTTPClient(server.Client()))
		ids[i] = uuid.New()
		cfg := workspacetraffic.Config{
			AgentID: uuid.New(), WorkspaceID: ids[i], WorkspaceName: "private name",
			WebClient: client,
			Duration:  testutil.WaitLong, TickInterval: time.Second, BytesPerTick: 1,
			ReadMetrics: &testMetrics{}, WriteMetrics: &testMetrics{},
		}
		if i != count {
			cfg.App = workspacetraffic.AppConfig{Name: "app", URL: server.URL + "/private"}
		}
		runners[i] = workspacetraffic.NewRunner(client, cfg)
		h.AddRun("workspace-traffic", strconv.Itoa(i), runners[i])
	}
	require.NoError(t, h.Run(testutil.Context(t, testutil.WaitLong)))
	res := h.Results()
	var out bytes.Buffer
	require.NoError(t, workspacetraffic.WriteFailureReport(&out, res, runners))
	require.NotContains(t, out.String(), "private")
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, count+1)
	require.Equal(t, `traffic-summary {"total":12,"passed":0,"failed":12}`, lines[count])
	for _, line := range lines[:count] {
		var record struct {
			Case                         int       `json:"case"`
			WorkspaceID                  uuid.UUID `json:"workspace_id"`
			Method, Route, Phase, Reason string
			PTYHash                      string    `json:"pty_hash"`
			StartedAt                    time.Time `json:"started_at"`
		}
		raw, ok := strings.CutPrefix(line, "traffic-evidence ")
		require.True(t, ok)
		require.NoError(t, json.Unmarshal([]byte(raw), &record))
		require.Contains(t, ids, record.Case)
		require.Equal(t, ids[record.Case], record.WorkspaceID)
		if record.Case == count {
			require.Equal(t, "web_terminal", record.Method)
			id := testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, reconnect)
			require.NotContains(t, out.String(), id)
			require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(id)))[:32], record.PTYHash)
		} else {
			require.Equal(t, "app", record.Method)
			require.Empty(t, record.PTYHash)
		}
		require.Equal(t, "proxy", record.Route)
		require.Equal(t, "connect", record.Phase)
		require.Equal(t, "http_5xx", record.Reason)
		require.False(t, record.StartedAt.IsZero())
		delete(ids, record.Case)
	}

	// Never mark a partial capture complete.
	out.Reset()
	delete(res.Runs, "workspace-traffic/1")
	require.Error(t, workspacetraffic.WriteFailureReport(&out, res, runners))
	require.NotContains(t, out.String(), "traffic-summary")
}

func BenchmarkFailureReport(b *testing.B) {
	const cases = 150000
	for _, failures := range []int{0, 572, cases} {
		b.Run(fmt.Sprintf("failures=%d", failures), func(b *testing.B) {
			res := harness.Results{TotalRuns: cases, TotalPass: cases - failures, TotalFail: failures, Runs: make(map[string]harness.RunResult, cases)}
			runners := make([]*workspacetraffic.Runner, cases)
			for i := range cases {
				r := harness.RunResult{ID: strconv.Itoa(i), StartedAt: time.Now()}
				if i < failures {
					r.Error = io.ErrUnexpectedEOF
					runners[i] = workspacetraffic.NewRunner(nil, workspacetraffic.Config{AgentID: uuid.New(), WorkspaceID: uuid.New()})
				}
				res.Runs[r.ID] = r
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := workspacetraffic.WriteFailureReport(io.Discard, res, runners); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
