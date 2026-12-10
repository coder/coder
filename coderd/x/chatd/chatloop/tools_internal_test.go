package chatloop

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"charm.land/fantasy"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type staticParametersTool struct {
	fantasy.AgentTool
	info            fantasy.ToolInfo
	providerOptions fantasy.ProviderOptions
}

func (t staticParametersTool) Info() fantasy.ToolInfo                   { return t.info }
func (t staticParametersTool) ProviderOptions() fantasy.ProviderOptions { return t.providerOptions }

func TestBuildToolDefinitions(t *testing.T) {
	t.Parallel()

	t.Run("NilPropertiesBecomesEmptyObject", func(t *testing.T) {
		t.Parallel()
		tool := staticParametersTool{info: fantasy.ToolInfo{Name: "document_graphql_schema", Description: "Run a GraphQL query"}}
		defs := BuildToolDefinitions([]fantasy.AgentTool{tool}, nil, nil)
		require.Len(t, defs, 1)
		ft, ok := defs[0].(fantasy.FunctionTool)
		require.True(t, ok)
		bs, err := json.Marshal(ft.InputSchema)
		require.NoError(t, err)
		require.JSONEq(t, `{"type":"object","properties":{}}`, string(bs))
	})

	t.Run("FiltersInactiveAndAppendsProviderTools", func(t *testing.T) {
		t.Parallel()
		active := staticParametersTool{info: fantasy.ToolInfo{Name: "active"}}
		inactive := staticParametersTool{info: fantasy.ToolInfo{Name: "inactive"}}
		provider := fantasy.ProviderDefinedTool{ID: "web_search", Name: "web_search"}
		defs := BuildToolDefinitions([]fantasy.AgentTool{active, inactive}, []string{"active"}, []ProviderTool{{Definition: provider}})
		require.Len(t, defs, 2)
		require.Equal(t, "active", defs[0].(fantasy.FunctionTool).Name)
		require.Equal(t, provider, defs[1])
	})

	t.Run("PreservesFunctionToolOptions", func(t *testing.T) {
		t.Parallel()
		opts := fantasy.ProviderOptions{fantasyopenai.Name: &fantasyopenai.ProviderOptions{}}
		defs := BuildToolDefinitions([]fantasy.AgentTool{staticParametersTool{info: fantasy.ToolInfo{Name: "test_tool"}, providerOptions: opts}}, nil, nil)
		require.Len(t, defs, 1)
		ft := defs[0].(fantasy.FunctionTool)
		require.Equal(t, "test_tool", ft.Name)
		require.Equal(t, opts, ft.ProviderOptions)
	})
}

func TestToolResultTruncation(t *testing.T) {
	t.Parallel()

	t.Run("ByteBudget", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			limit int64
			want  int
		}{
			{0, defaultToolResultBytes},
			{-1, defaultToolResultBytes},
			{1000, minToolResultBytes},
			{200_000, 200_000 / toolResultContextDivisor * bytesPerTokenEstimate},
		} {
			assert.Equal(t, tc.want, ToolResultByteBudget(tc.limit))
		}
		for limit := int64(1); limit <= 200_000; limit += 137 {
			assert.GreaterOrEqual(t, ToolResultByteBudget(limit), minToolResultBytes)
		}
	})

	t.Run("TruncateText", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			in        string
			maxBytes  int
			wantTrunc bool
		}{
			{"UnderLimit", "small output", 1024, false},
			{"AtLimit", strings.Repeat("a", 1024), 1024, false},
			{"ZeroBudget", strings.Repeat("a", 1024), 0, false},
			{"PreservesHeadAndTail", strings.Repeat("A", 1000) + "MIDDLE" + strings.Repeat("B", 1000), 600, true},
			{"MultibyteStaysValid", strings.Repeat("界", 1000), 600, true},
			{"TinyBudgetHardCut", strings.Repeat("界", 10), 10, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				out, truncated := TruncateToolResultText(tc.in, tc.maxBytes)
				require.Equal(t, tc.wantTrunc, truncated)
				if !tc.wantTrunc {
					assert.Equal(t, tc.in, out)
					return
				}
				assert.LessOrEqual(t, len(out), tc.maxBytes)
				assert.True(t, utf8.ValidString(out))
				if tc.name == "PreservesHeadAndTail" {
					assert.True(t, strings.HasPrefix(out, strings.Repeat("A", 100)))
					assert.True(t, strings.HasSuffix(out, strings.Repeat("B", 100)))
					assert.NotContains(t, out, "MIDDLE")
					assert.Contains(t, out, "truncated")
				}
			})
		}
	})
}

func TestMessagePartPublisherContext(t *testing.T) {
	t.Parallel()

	require.Nil(t, MessagePartPublisherFromContext(context.Background()))
	require.Nil(t, MessagePartPublisherFromContext(WithMessagePartPublisher(context.Background(), nil)))

	var published []codersdk.ChatMessagePart
	ctx := WithMessagePartPublisher(context.Background(), func(_ codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
		published = append(published, part)
	})
	got := MessagePartPublisherFromContext(ctx)
	require.NotNil(t, got)
	got(codersdk.ChatMessageRoleTool, codersdk.ChatMessagePart{ToolCallID: "call-1"})
	require.Len(t, published, 1)
	require.Equal(t, "call-1", published[0].ToolCallID)

	var toolSawPublisher bool
	probe := simpleTool("probe", func(ctx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
		toolSawPublisher = MessagePartPublisherFromContext(ctx) != nil
		return fantasy.NewTextResponse("ok"), nil
	})
	_, err := ExecuteLocalTools(context.Background(), ExecuteLocalToolsOptions{
		Tools:              []fantasy.AgentTool{probe},
		ActiveTools:        []string{"probe"},
		ToolCalls:          []fantasy.ToolCallContent{{ToolCallID: "call-1", ToolName: "probe", Input: "{}"}},
		PublishMessagePart: func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {},
		Clock:              quartz.NewReal(),
	})
	require.NoError(t, err)
	require.True(t, toolSawPublisher)
}

func TestExclusiveToolPolicy(t *testing.T) {
	t.Parallel()

	const (
		exclusiveErr = "advisor must be called alone, without other tools in the same batch. If you need more information to feed into the advisor call, execute the other tools first, then retry with only the advisor call."
		skippedErr   = "this tool was skipped because advisor must run alone in its batch. Retry your tool calls without advisor, or call advisor separately first."
	)
	reg := prometheus.NewPedanticRegistry()
	m := NewMetrics(reg)
	results, violated := applyExclusiveToolPolicy(
		[]fantasy.ToolCallContent{
			{ToolCallID: "advisor-1", ToolName: "advisor", Input: `{}`},
			{ToolCallID: "read-1", ToolName: "read_file", Input: `{"path":"main.go"}`},
		},
		map[string]bool{"advisor": true},
		m, "fake", "claude-test",
	)
	require.True(t, violated)
	require.Len(t, results, 2)
	requireToolResultError(t, results[0], exclusiveErr)
	requireToolResultError(t, results[1], skippedErr)
	require.Equal(t, 1.0, promtestutil.ToFloat64(m.ToolErrorsTotal.WithLabelValues("fake", "claude-test", "advisor")))
	require.Equal(t, 1.0, promtestutil.ToFloat64(m.ToolErrorsTotal.WithLabelValues("fake", "claude-test", "read_file")))

	multi, violated := applyExclusiveToolPolicy(
		[]fantasy.ToolCallContent{
			{ToolCallID: "advisor-1", ToolName: "advisor", Input: `{}`},
			{ToolCallID: "advisor-2", ToolName: "advisor", Input: `{"mode":"second-opinion"}`},
		},
		map[string]bool{"advisor": true},
		NopMetrics(), "fake", "",
	)
	require.True(t, violated)
	require.Len(t, multi, 2)
	requireToolResultError(t, multi[0], exclusiveErr)
	requireToolResultError(t, multi[1], exclusiveErr)
}

type (
	serialMarkerTool   struct{ fantasy.AgentTool }
	haltingMarkerTool  struct{ fantasy.AgentTool }
	observerMarkerTool struct {
		fantasy.AgentTool
		observed func(names []string)
	}
	resultObserverMarkerTool struct {
		fantasy.AgentTool
		serial          bool
		observedResults func(names []string, errored []bool)
	}
	serialResultObserverTool struct{ resultObserverMarkerTool }
)

func (serialMarkerTool) SerialToolCalls() bool                   { return true }
func (haltingMarkerTool) SerialToolCalls() bool                  { return true }
func (haltingMarkerTool) HaltedToolCallError() (string, bool)    { return "halted", true }
func (t observerMarkerTool) ObserveStepToolCalls(names []string) { t.observed(names) }
func (t resultObserverMarkerTool) ObserveStepToolResults(n []string, e []bool) {
	t.observedResults(n, e)
}
func (serialResultObserverTool) SerialToolCalls() bool { return true }

type timingEvent struct {
	dispatchIndex int
	at            time.Time
}

type liveToolBillingRecorder struct {
	started, completed chan timingEvent
}

func (r liveToolBillingRecorder) RecordStart(i int, at time.Time) {
	r.started <- timingEvent{i, at}
}

func (r liveToolBillingRecorder) RecordComplete(i int, at time.Time) {
	r.completed <- timingEvent{i, at}
}

func TestExecuteToolsObserversAndOrder(t *testing.T) {
	t.Parallel()

	okTool := func(name string) fantasy.AgentTool {
		return simpleTool(name, func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("ok"), nil
		})
	}
	failTool := func(name string) fantasy.AgentTool {
		return simpleTool(name, func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextErrorResponse("remote error"), nil
		})
	}

	t.Run("StepToolCallObservers", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var observedNames []string
		observedBeforeRun := false
		observer := observerMarkerTool{
			AgentTool: simpleTool("observer_tool", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				mu.Lock()
				observedBeforeRun = observedNames != nil
				mu.Unlock()
				return fantasy.NewTextResponse("ok"), nil
			}),
			observed: func(names []string) {
				mu.Lock()
				observedNames = slices.Clone(names)
				mu.Unlock()
			},
		}
		var uncalled atomic.Bool
		uncalledObs := observerMarkerTool{AgentTool: okTool("uncalled"), observed: func([]string) { uncalled.Store(true) }}
		newToolBatch(ExecuteLocalToolsOptions{
			Tools: []fantasy.AgentTool{observer, uncalledObs, okTool("other_tool")},
			ObservedToolCalls: []fantasy.ToolCallContent{
				{ToolCallID: "1", ToolName: "observer_tool", Input: "{}"},
				{ToolCallID: "2", ToolName: "other_tool", Input: "{}"},
				{ToolCallID: "3", ToolName: "denied_tool", Input: "{}"},
			},
			Clock: quartz.NewReal(),
		}, "fake", "fake-model").run(context.Background(), []fantasy.ToolCallContent{
			{ToolCallID: "1", ToolName: "observer_tool", Input: "{}"},
			{ToolCallID: "2", ToolName: "other_tool", Input: "{}"},
		}, time.Time{})
		require.Equal(t, []string{"observer_tool", "other_tool", "denied_tool"}, observedNames)
		require.True(t, observedBeforeRun)
		require.False(t, uncalled.Load())
	})

	t.Run("StepToolResultObservers", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var gotNames []string
		var gotErrored []bool
		notifications := 0
		observer := resultObserverMarkerTool{
			AgentTool: okTool("observer_tool"),
			observedResults: func(names []string, errored []bool) {
				mu.Lock()
				notifications++
				gotNames, gotErrored = slices.Clone(names), slices.Clone(errored)
				mu.Unlock()
			},
		}
		executed := []fantasy.ToolCallContent{
			{ToolCallID: "1", ToolName: "observer_tool", Input: "{}"},
			{ToolCallID: "2", ToolName: "failing_tool", Input: "{}"},
			{ToolCallID: "3", ToolName: "missing_tool", Input: "{}"},
		}
		newToolBatch(ExecuteLocalToolsOptions{
			Tools:             []fantasy.AgentTool{observer, failTool("failing_tool")},
			ObservedToolCalls: append(slices.Clone(executed), fantasy.ToolCallContent{ToolCallID: "4", ToolName: "rejected_tool", Input: "{not json"}),
			Clock:             quartz.NewReal(),
		}, "fake", "fake-model").run(context.Background(), executed, time.Time{})
		require.Equal(t, 1, notifications)
		require.Equal(t, []string{"observer_tool", "failing_tool", "missing_tool", "rejected_tool"}, gotNames)
		require.Equal(t, []bool{false, true, true, true}, gotErrored)
	})

	t.Run("ReconcilesResultsBeforeSerialCalls", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var erroredAtNotify, erroredAtRun []string
		serial := serialResultObserverTool{resultObserverMarkerTool: resultObserverMarkerTool{
			AgentTool: simpleTool("serial_observer", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				mu.Lock()
				erroredAtRun = slices.Clone(erroredAtNotify)
				mu.Unlock()
				return fantasy.NewTextResponse("ok"), nil
			}),
			observedResults: func(names []string, errored []bool) {
				mu.Lock()
				erroredAtNotify = nil
				for i, n := range names {
					if errored[i] {
						erroredAtNotify = append(erroredAtNotify, n)
					}
				}
				mu.Unlock()
			},
		}}
		results := newToolBatch(ExecuteLocalToolsOptions{
			Tools: []fantasy.AgentTool{serial, failTool("failing_tool")},
			Clock: quartz.NewReal(),
		}, "fake", "fake-model").run(context.Background(), []fantasy.ToolCallContent{
			{ToolCallID: "1", ToolName: "serial_observer", Input: "{}"},
			{ToolCallID: "2", ToolName: "failing_tool", Input: "{}"},
		}, time.Time{})
		require.Equal(t, []string{"failing_tool"}, erroredAtRun)
		require.Len(t, results, 2)
		require.Equal(t, "1", results[0].content.ToolCallID)
	})

	t.Run("HaltsAfterFailedOrRejectedCall", func(t *testing.T) {
		t.Parallel()
		halting := func(id, input string) fantasy.ToolCallContent {
			return fantasy.ToolCallContent{ToolCallID: id, ToolName: "halting_tool", Input: input}
		}
		other := fantasy.ToolCallContent{ToolCallID: "3", ToolName: "other_tool", Input: "{}"}
		for _, tc := range []struct {
			name        string
			observed    []fantasy.ToolCallContent
			executed    []fantasy.ToolCallContent
			wantRan     []string
			wantResults map[string]string
		}{
			{
				name:        "FailedCall",
				executed:    []fantasy.ToolCallContent{halting("1", "{}"), halting("2", `{"fail":true}`), other, halting("4", "{}")},
				wantRan:     []string{"1", "2", "3"},
				wantResults: map[string]string{"1": "ok", "2": "error: failed", "3": "ok", "4": "error: halted"},
			},
			{
				name:        "RejectedCall",
				observed:    []fantasy.ToolCallContent{halting("1", "{}"), halting("2", "{}"), other, halting("4", "{}")},
				executed:    []fantasy.ToolCallContent{halting("1", "{}"), other, halting("4", "{}")},
				wantRan:     []string{"1", "3"},
				wantResults: map[string]string{"1": "ok", "3": "ok", "4": "error: halted"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var mu sync.Mutex
				var ran []string
				record := func(id string) { mu.Lock(); ran = append(ran, id); mu.Unlock() }
				ht := haltingMarkerTool{AgentTool: fantasy.NewAgentTool("halting_tool", "fails", func(_ context.Context, in struct {
					Fail bool `json:"fail"`
				}, call fantasy.ToolCall,
				) (fantasy.ToolResponse, error) {
					record(call.ID)
					if in.Fail {
						return fantasy.NewTextErrorResponse("failed"), nil
					}
					return fantasy.NewTextResponse("ok"), nil
				})}
				ot := serialMarkerTool{AgentTool: simpleTool("other_tool", func(_ context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
					record(call.ID)
					return fantasy.NewTextResponse("ok"), nil
				})}
				outcome, err := ExecuteLocalTools(context.Background(), ExecuteLocalToolsOptions{
					Tools: []fantasy.AgentTool{ht, ot}, ToolCalls: tc.executed, ObservedToolCalls: tc.observed, Clock: quartz.NewReal(),
				})
				require.NoError(t, err)
				require.Equal(t, tc.wantRan, ran)
				got := map[string]string{}
				for _, c := range outcome.Content {
					tr := c.(fantasy.ToolResultContent)
					switch out := tr.Result.(type) {
					case fantasy.ToolResultOutputContentText:
						got[tr.ToolCallID] = out.Text
					case fantasy.ToolResultOutputContentError:
						got[tr.ToolCallID] = "error: " + out.Error.Error()
					}
				}
				require.Equal(t, tc.wantResults, got)
				require.Equal(t, len(tc.wantRan), outcome.BatchBilledCalls)
			})
		}
	})

	t.Run("SerialToolCallOrder", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		var events []string
		inFlight, maxInFlight := 0, 0
		record := func(ev string, d int) {
			mu.Lock()
			inFlight += d
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			events = append(events, ev)
			mu.Unlock()
		}
		serial := serialMarkerTool{AgentTool: simpleTool("serial_tool", func(_ context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
			record(call.ID+":start", 1)
			runtime.Gosched()
			record(call.ID+":end", -1)
			return fantasy.NewTextResponse("ok"), nil
		})}
		parallelRan := make(chan struct{})
		parallel := simpleTool("parallel_tool", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			close(parallelRan)
			return fantasy.NewTextResponse("ok"), nil
		})
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "a", ToolName: "serial_tool", Input: "{}"},
			{ToolCallID: "p", ToolName: "parallel_tool", Input: "{}"},
			{ToolCallID: "b", ToolName: "serial_tool", Input: "{}"},
			{ToolCallID: "c", ToolName: "serial_tool", Input: "{}"},
		}
		results := newToolBatch(ExecuteLocalToolsOptions{
			Tools: []fantasy.AgentTool{serial, parallel}, Clock: quartz.NewReal(),
		}, "fake", "fake-model").run(context.Background(), calls, time.Time{})
		require.Equal(t, []string{"a:start", "a:end", "b:start", "b:end", "c:start", "c:end"}, events)
		require.Equal(t, 1, maxInFlight)
		<-parallelRan
		for i, tc := range calls {
			require.Equal(t, tc.ToolCallID, results[i].content.ToolCallID)
		}
	})

	t.Run("ExecutionIntervals", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		started, completed := make(chan timingEvent, 3), make(chan timingEvent, 3)
		slowGo, fastGo := make(chan struct{}), make(chan struct{})
		blocking := func(name string, rel <-chan struct{}) fantasy.AgentTool {
			return simpleTool(name, func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
				<-rel
				return fantasy.NewTextResponse("ok"), nil
			})
		}
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "slow", ToolName: "slow_tool", Input: "{}"},
			{ToolCallID: "fast", ToolName: "fast_tool", Input: "{}"},
			{ToolCallID: "serial", ToolName: "serial_tool", Input: "{}"},
		}
		batchStart := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)
		resultsCh := make(chan []toolExecutionResult, 1)
		go func() {
			resultsCh <- newToolBatch(ExecuteLocalToolsOptions{
				Tools:           []fantasy.AgentTool{blocking("slow_tool", slowGo), blocking("fast_tool", fastGo), serialMarkerTool{okTool("serial_tool")}},
				BillingRecorder: liveToolBillingRecorder{started: started, completed: completed},
				Clock:           quartz.NewReal(),
			}, "fake", "fake-model").run(ctx, calls, batchStart)
		}()
		startByIndex := make([]time.Time, 3)
		for range 2 {
			ev := testutil.RequireReceive(ctx, t, started)
			startByIndex[ev.dispatchIndex] = ev.at
		}
		close(fastGo)
		fastDone := testutil.RequireReceive(ctx, t, completed)
		require.Equal(t, 1, fastDone.dispatchIndex)
		close(slowGo)
		slowDone := testutil.RequireReceive(ctx, t, completed)
		require.Equal(t, 0, slowDone.dispatchIndex)
		serStart := testutil.RequireReceive(ctx, t, started)
		startByIndex[serStart.dispatchIndex] = serStart.at
		serDone := testutil.RequireReceive(ctx, t, completed)
		endByIndex := []time.Time{slowDone.at, fastDone.at, serDone.at}
		results := testutil.RequireReceive(ctx, t, resultsCh)
		for i, c := range calls {
			require.Equal(t, c.ToolCallID, results[i].content.ToolCallID)
			require.Equal(t, startByIndex[i], results[i].interval.Start)
			require.Equal(t, endByIndex[i], results[i].interval.End)
		}
		require.Equal(t, batchStart, results[0].interval.Start)
		require.Equal(t, batchStart, results[1].interval.Start)
		require.False(t, results[2].interval.Start.Before(slowDone.at))
	})
}

func TestExecuteSingleTool(t *testing.T) {
	t.Parallel()

	t.Run("MediaEncodingAndUTF8Sanitization", func(t *testing.T) {
		t.Parallel()
		raw := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
		runResp := func(name string, resp fantasy.ToolResponse) fantasy.ToolResultContent {
			tool := simpleTool(name, func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) { return resp, nil })
			res, _ := newToolBatch(ExecuteLocalToolsOptions{Tools: []fantasy.AgentTool{tool}, ActiveTools: []string{name}}, "fake", "m").
				runOne(context.Background(), fantasy.ToolCallContent{ToolCallID: "c1", ToolName: name, Input: "{}"}, nil)
			return res
		}
		res := runResp("screenshot", fantasy.ToolResponse{Type: "image", Data: raw, MediaType: "image/jpeg", Filename: "photo.jpg"})
		media := res.Result.(fantasy.ToolResultOutputContentMedia)
		require.Equal(t, "image/jpeg", media.MediaType)
		require.Equal(t, "photo.jpg", media.Filename)
		decoded, err := base64.StdEncoding.DecodeString(media.Data)
		require.NoError(t, err)
		require.Equal(t, raw, decoded)

		res = runResp("screenshot", fantasy.ToolResponse{Type: "image", Data: raw, MediaType: "image/png", Content: "hello\xffworld"})
		media = res.Result.(fantasy.ToolResultOutputContentMedia)
		require.True(t, utf8.ValidString(media.Text))
		require.Contains(t, media.Text, "hello")

		res = runResp("echo", fantasy.ToolResponse{Content: "hello\xffworld"})
		txt := res.Result.(fantasy.ToolResultOutputContentText)
		require.True(t, utf8.ValidString(txt.Text))
		require.Contains(t, txt.Text, "world")
	})

	t.Run("NormalizesMedia", func(t *testing.T) {
		t.Parallel()
		var pngData bytes.Buffer
		require.NoError(t, png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))))
		for _, tc := range []struct {
			name, mediaType, wantMediaType, wantText string
			data                                     []byte
		}{
			{"Oversized", "image/png", "", "Ran Playwright code\n[image/png content omitted", make([]byte, codersdk.MaxChatFileSizeBytes+1)},
			{"NonImageDeclaredAsImage", "image/png", "", "Ran Playwright code\n[image omitted: payload declared as image/png is text/html", []byte("<html>not an image</html>")},
			{"ImageTypeFollowsBytes", "image/jpeg", "image/png", "Ran Playwright code", pngData.Bytes()},
			{"NonImagePassesThrough", "audio/mpeg", "audio/mpeg", "Ran Playwright code", []byte{1, 2, 3}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				tool := simpleTool("screenshot", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
					return fantasy.ToolResponse{Type: "media", Data: tc.data, MediaType: tc.mediaType, Content: "Ran Playwright code"}, nil
				})
				res, _ := newToolBatch(ExecuteLocalToolsOptions{Tools: []fantasy.AgentTool{tool}, ActiveTools: []string{"screenshot"}}, "openai", "m").
					runOne(context.Background(), fantasy.ToolCallContent{ToolCallID: "c1", ToolName: "screenshot", Input: "{}"}, nil)
				switch out := res.Result.(type) {
				case fantasy.ToolResultOutputContentMedia:
					require.Equal(t, tc.wantMediaType, out.MediaType)
					require.Equal(t, tc.wantText, out.Text)
				case fantasy.ToolResultOutputContentText:
					require.Empty(t, tc.wantMediaType)
					require.Contains(t, out.Text, tc.wantText)
				default:
					t.Fatalf("unexpected %T", out)
				}
			})
		}
	})

	t.Run("RejectsUnknownAndAllowsDeferred", func(t *testing.T) {
		t.Parallel()
		res, _ := newToolBatch(ExecuteLocalToolsOptions{ActiveTools: []string{"interrupt_agent"}}, "fake", "m").
			runOne(context.Background(), fantasy.ToolCallContent{ToolCallID: "c1", ToolName: "close_agent", Input: "{}"}, nil)
		requireToolResultError(t, res, "Tool not active in this turn: close_agent")

		direct := simpleTool("server__direct", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("ok"), nil
		})
		res, _ = newToolBatch(ExecuteLocalToolsOptions{
			Tools: []fantasy.AgentTool{direct}, ActiveTools: []string{"find_tools"}, AllowInactiveTools: map[string]bool{"server__direct": true},
		}, "fake", "m").runOne(context.Background(), fantasy.ToolCallContent{ToolCallID: "c2", ToolName: "server__direct", Input: "{}"}, nil)
		require.Equal(t, fantasy.ToolResultOutputContentText{Text: "ok"}, res.Result)
	})

	t.Run("ProviderToolRunner", func(t *testing.T) {
		t.Parallel()
		runner := simpleTool("computer", func(context.Context, fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("screenshot taken"), nil
		})
		metadata := fantasy.ProviderMetadata{fantasyopenai.Name: &fantasyopenai.ComputerCallOutputOptions{Detail: "original"}}
		step, err := ExecuteLocalTools(context.Background(), ExecuteLocalToolsOptions{
			ActiveTools: []string{"read_file"},
			ProviderTools: []ProviderTool{
				{Definition: fantasy.ProviderDefinedTool{ID: "web_search", Name: "web_search"}},
				{Runner: runner, ResultProviderMetadata: func(fantasy.ToolResponse) fantasy.ProviderMetadata { return metadata }},
			},
			ToolCalls: []fantasy.ToolCallContent{
				{ToolCallID: "call-search", ToolName: "web_search", Input: "{}", ProviderExecuted: true},
				{ToolCallID: "call-computer", ToolName: "computer", Input: "{}"},
			},
			Clock: quartz.NewReal(),
		})
		require.NoError(t, err)
		require.Len(t, step.Content, 1)
		tr := step.Content[0].(fantasy.ToolResultContent)
		require.Equal(t, "call-computer", tr.ToolCallID)
		require.Equal(t, fantasy.ToolResultOutputContentText{Text: "screenshot taken"}, tr.Result)
		require.Equal(t, metadata, tr.ProviderMetadata)
	})
}
