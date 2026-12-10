package chattool_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func newCUTool(
	t testing.TB,
	provider codersdk.ChatComputerUseProvider,
	version fantasyanthropic.ComputerUseToolVersion,
	conn workspacesdk.AgentConn,
	storeFile chattool.StoreFileFunc,
	clock quartz.Clock,
) fantasy.AgentTool {
	t.Helper()
	if clock == nil {
		clock = quartz.NewReal()
	}
	g := workspacesdk.DefaultDesktopGeometry()
	return chattool.NewComputerUseTool(provider, version, g.DeclaredWidth, g.DeclaredHeight, func(context.Context) (workspacesdk.AgentConn, error) {
		return conn, nil
	}, storeFile, clock, slogtest.Make(t, nil))
}

func actionPerCallCUTools() map[string]func(testing.TB, workspacesdk.AgentConn) fantasy.AgentTool {
	return map[string]func(testing.TB, workspacesdk.AgentConn) fantasy.AgentTool{
		"Anthropic": func(t testing.TB, c workspacesdk.AgentConn) fantasy.AgentTool {
			return newCUTool(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUseToolset20260801, c, nil, nil)
		},
		"OpenAICompat": func(t testing.TB, c workspacesdk.AgentConn) fantasy.AgentTool {
			return newCUTool(t, codersdk.ChatComputerUseProviderOpenAICompat, "", c, nil, nil)
		},
	}
}

func expectDesktopAction(conn *agentconnmock.MockAgentConn, action string, resp workspacesdk.DesktopActionResponse) *gomock.Call {
	return conn.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, got workspacesdk.DesktopAction) (workspacesdk.DesktopActionResponse, error) {
		if got.Action != action {
			return workspacesdk.DesktopActionResponse{}, xerrors.Errorf("got action %q, want %q", got.Action, action)
		}
		return resp, nil
	})
}

func expectScreenshot(conn *agentconnmock.MockAgentConn) *gomock.Call {
	return expectDesktopAction(conn, "screenshot", workspacesdk.DesktopActionResponse{Output: "screenshot", ScreenshotData: base64.StdEncoding.EncodeToString([]byte("screenshot"))})
}

func recordDesktopActions(t testing.TB, mockConn *agentconnmock.MockAgentConn, times int, screenshotPNG string) *[]workspacesdk.DesktopAction {
	t.Helper()
	g := workspacesdk.DefaultDesktopGeometry()
	actions := make([]workspacesdk.DesktopAction, 0, times)
	mockConn.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.AssignableToTypeOf(workspacesdk.DesktopAction{})).DoAndReturn(func(_ context.Context, a workspacesdk.DesktopAction) (workspacesdk.DesktopActionResponse, error) {
		actions = append(actions, a)
		if a.Action == "screenshot" {
			return workspacesdk.DesktopActionResponse{Output: "screenshot", ScreenshotData: screenshotPNG, ScreenshotWidth: g.DeclaredWidth, ScreenshotHeight: g.DeclaredHeight}, nil
		}
		return workspacesdk.DesktopActionResponse{Output: a.Action + " performed"}, nil
	}).Times(times)
	return &actions
}

func assertScaled(t testing.TB, a workspacesdk.DesktopAction) {
	t.Helper()
	g := workspacesdk.DefaultDesktopGeometry()
	require.NotNil(t, a.ScaledWidth)
	require.NotNil(t, a.ScaledHeight)
	assert.Equal(t, g.DeclaredWidth, *a.ScaledWidth)
	assert.Equal(t, g.DeclaredHeight, *a.ScaledHeight)
}

func assertCoordAction(t testing.TB, a workspacesdk.DesktopAction, name string, coord [2]int) {
	t.Helper()
	assert.Equal(t, name, a.Action)
	require.NotNil(t, a.Coordinate)
	assert.Equal(t, coord, *a.Coordinate)
}

func assertTextAction(t testing.TB, a workspacesdk.DesktopAction, name, text string) {
	t.Helper()
	assert.Equal(t, name, a.Action)
	require.NotNil(t, a.Text)
	assert.Equal(t, text, *a.Text)
}

func assertScrollAction(t testing.TB, a workspacesdk.DesktopAction, coord [2]int, dir string, amt int) {
	t.Helper()
	assertCoordAction(t, a, "scroll", coord)
	require.NotNil(t, a.ScrollDirection)
	require.NotNil(t, a.ScrollAmount)
	assert.Equal(t, dir, *a.ScrollDirection)
	assert.Equal(t, amt, *a.ScrollAmount)
}

func runWaitWithMockClock(t *testing.T, provider codersdk.ChatComputerUseProvider, version fantasyanthropic.ComputerUseToolVersion, conn workspacesdk.AgentConn, input string, wantDur time.Duration) fantasy.ToolResponse {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	mClock := quartz.NewMock(t)
	trap := mClock.Trap().NewTimer("computeruse", "wait")
	defer trap.Close()
	var sf chattool.StoreFileFunc
	if provider == codersdk.ChatComputerUseProviderAnthropic {
		sf = func(context.Context, string, string, []byte) (chattool.AttachmentMetadata, error) {
			t.Fatal("storeFile should not be called for Anthropic wait")
			return chattool.AttachmentMetadata{}, nil
		}
	}
	tool := newCUTool(t, provider, version, conn, sf, mClock)
	ch := make(chan fantasy.ToolResponse, 1)
	go func() {
		resp, err := tool.Run(ctx, fantasy.ToolCall{ID: "wait", Name: "computer", Input: input})
		assert.NoError(t, err)
		ch <- resp
	}()
	call := trap.MustWait(ctx)
	assert.Equal(t, wantDur, call.Duration)
	call.MustRelease(ctx)
	mClock.Advance(wantDur).MustWait(ctx)
	return testutil.RequireReceive(ctx, t, ch)
}

func TestComputerUseGeometryAndProviderTool(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		p    codersdk.ChatComputerUseProvider
		w, h int
	}{
		{"", 1280, 720}, {codersdk.ChatComputerUseProviderAnthropic, 1280, 720},
		{codersdk.ChatComputerUseProviderOpenAI, 1600, 900}, {codersdk.ChatComputerUseProviderOpenAICompat, 1280, 720},
	} {
		g := chattool.DefaultComputerUseDesktopGeometry(tc.p)
		assert.Equal(t, tc.w, g.DeclaredWidth)
		assert.Equal(t, tc.h, g.DeclaredHeight)
	}

	g := workspacesdk.DefaultDesktopGeometry()
	for _, tc := range []struct {
		ver         fantasyanthropic.ComputerUseToolVersion
		wantDisplay bool
		wantZoom    any
	}{
		{fantasyanthropic.ComputerUseToolset20260801, false, false},
		{fantasyanthropic.ComputerUse20251124, true, nil},
		{fantasyanthropic.ComputerUse20250124, true, nil},
	} {
		def, err := chattool.ComputerUseProviderTool(codersdk.ChatComputerUseProviderAnthropic, tc.ver, g.DeclaredWidth, g.DeclaredHeight)
		require.NoError(t, err)
		pdt := def.(fantasy.ProviderDefinedTool)
		assert.True(t, fantasyanthropic.IsComputerUseTool(def))
		assert.Equal(t, "computer", pdt.Name)
		assert.Equal(t, string(tc.ver), pdt.Args["tool_version"])
		assert.Equal(t, tc.wantZoom, pdt.Args["enable_zoom"])
		wantW, wantH := int64(0), int64(0)
		if tc.wantDisplay {
			wantW, wantH = int64(g.DeclaredWidth), int64(g.DeclaredHeight)
		}
		assert.Equal(t, wantW, pdt.Args["display_width_px"])
		assert.Equal(t, wantH, pdt.Args["display_height_px"])
	}

	oai, err := chattool.ComputerUseProviderTool(codersdk.ChatComputerUseProviderOpenAI, "", g.DeclaredWidth, g.DeclaredHeight)
	require.NoError(t, err)
	assert.True(t, fantasyopenai.IsComputerUseTool(oai))

	compat, err := chattool.ComputerUseProviderTool(codersdk.ChatComputerUseProviderOpenAICompat, "", g.DeclaredWidth, g.DeclaredHeight)
	require.NoError(t, err)
	ft := compat.(fantasy.FunctionTool)
	assert.Equal(t, "computer", ft.Name)
	assert.Contains(t, ft.Description, fmt.Sprintf("%d by %d pixel", g.DeclaredWidth, g.DeclaredHeight))
	enum := ft.InputSchema["properties"].(map[string]any)["action"].(map[string]any)["enum"].([]string)
	assert.Contains(t, enum, "screenshot")
	assert.Contains(t, enum, "left_click_drag")
	for _, excluded := range []string{"zoom", "left_mouse_down", "left_mouse_up", "cursor_position"} {
		assert.NotContains(t, enum, excluded)
	}
	assert.Equal(t, []string{"action"}, ft.InputSchema["required"])

	_, err = chattool.ComputerUseProviderTool("unsupported", "", g.DeclaredWidth, g.DeclaredHeight)
	require.ErrorContains(t, err, "unsupported computer use provider")
}

func TestComputerUseTool_ScreenshotsAndAttachments(t *testing.T) {
	t.Parallel()
	const redPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8BQDwAEgAF/pooBPQAAAABJRU5ErkJggg=="
	redBytes, err := base64.StdEncoding.DecodeString(redPNG)
	require.NoError(t, err)
	oversized := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xAB}, 10<<20+1))

	t.Run("DecodeRoundTripAndPersistAttachment", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		actions := recordDesktopActions(t, conn, 2, redPNG)
		var storedName string
		var storedData []byte
		storeFn := func(_ context.Context, name, detectName string, data []byte) (chattool.AttachmentMetadata, error) {
			storedName, storedData = name, append([]byte(nil), data...)
			require.Equal(t, name, detectName)
			return chattool.AttachmentMetadata{FileID: uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"), MediaType: "image/png", Name: name}, nil
		}
		// Without storeFile: decoded binary round-trips.
		resp := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124, conn, nil, nil), "computer", `{"action":"screenshot"}`)
		assert.Equal(t, "image", resp.Type)
		assert.Equal(t, "image/png", resp.MediaType)
		assert.Equal(t, redBytes, resp.Data)
		assert.Equal(t, redPNG, base64.StdEncoding.EncodeToString(resp.Data))
		assertScaled(t, (*actions)[0])

		// With storeFile: attachment persisted.
		resp = runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124, conn, storeFn, nil), "computer", `{"action":"screenshot"}`)
		assert.Contains(t, storedName, "screenshot-")
		assert.Equal(t, redBytes, storedData)
		atts, err := chattool.AttachmentsFromMetadata(resp.Metadata)
		require.NoError(t, err)
		require.Len(t, atts, 1)
		assert.Equal(t, uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"), atts[0].FileID)
	})

	t.Run("AttachmentFallbacks", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			provider codersdk.ChatComputerUseProvider
			ver      fantasyanthropic.ComputerUseToolVersion
			input    string
			png      string
			storeFn  chattool.StoreFileFunc
		}{
			{"AnthropicStoreError", codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124, `{"action":"screenshot"}`, redPNG, func(context.Context, string, string, []byte) (chattool.AttachmentMetadata, error) {
				return chattool.AttachmentMetadata{}, xerrors.New("ETOOMANYFILES")
			}},
			{"AnthropicOversized", codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124, `{"action":"screenshot"}`, oversized, func(context.Context, string, string, []byte) (chattool.AttachmentMetadata, error) {
				t.Fatal("should not store oversized")
				return chattool.AttachmentMetadata{}, nil
			}},
			{"OpenAIStoreError", codersdk.ChatComputerUseProviderOpenAI, "", `{"call_id":"c1","actions":[{"type":"screenshot"}]}`, redPNG, func(context.Context, string, string, []byte) (chattool.AttachmentMetadata, error) {
				return chattool.AttachmentMetadata{}, xerrors.New("ETOOMANYFILES")
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				recordDesktopActions(t, conn, 1, tc.png)
				resp := runTool(t, newCUTool(t, tc.provider, tc.ver, conn, tc.storeFn, nil), "computer", tc.input)
				assert.Equal(t, "image", resp.Type)
				assert.Equal(t, "image/png", resp.MediaType)
				assert.False(t, resp.IsError)
				atts, err := chattool.AttachmentsFromMetadata(resp.Metadata)
				require.NoError(t, err)
				assert.Empty(t, atts)
			})
		}
	})

	t.Run("OpenAICompatAndAnthropicFollowUpScreenshots", func(t *testing.T) {
		t.Parallel()
		const png = "aW1hZ2UtZGF0YQ=="
		for _, tc := range []struct {
			name string
			p    codersdk.ChatComputerUseProvider
			ver  fantasyanthropic.ComputerUseToolVersion
		}{
			{"Anthropic20251124", codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124},
			{"OpenAICompat", codersdk.ChatComputerUseProviderOpenAICompat, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				actions := recordDesktopActions(t, conn, 3, png)
				var stored int
				tool := newCUTool(t, tc.p, tc.ver, conn, func(_ context.Context, name, _ string, _ []byte) (chattool.AttachmentMetadata, error) {
					stored++
					return chattool.AttachmentMetadata{FileID: uuid.New(), MediaType: "image/png", Name: name}, nil
				}, nil)
				r1 := runTool(t, tool, "computer", `{"action":"left_click","coordinate":[100,200]}`)
				assert.Equal(t, "image", r1.Type)
				atts1, err := chattool.AttachmentsFromMetadata(r1.Metadata)
				require.NoError(t, err)
				assert.Empty(t, atts1)

				r2 := runTool(t, tool, "computer", `{"action":"screenshot"}`)
				atts2, err := chattool.AttachmentsFromMetadata(r2.Metadata)
				require.NoError(t, err)
				require.Len(t, atts2, 1)
				assert.Equal(t, 1, stored)
				assertCoordAction(t, (*actions)[0], "left_click", [2]int{100, 200})
				assert.Equal(t, "screenshot", (*actions)[1].Action)
			})
		}
	})
}

func TestComputerUseTool_AnthropicAndCompatActions(t *testing.T) {
	t.Parallel()

	t.Run("WaitAndHoldKeyAndStepResults", func(t *testing.T) {
		t.Parallel()
		// Wait (20251124 takes screenshot; toolset returns text only).
		conn := newMockConn(t)
		recordDesktopActions(t, conn, 1, base64.StdEncoding.EncodeToString([]byte("after-wait")))
		resp := runWaitWithMockClock(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124, conn, `{"action":"wait","duration":10}`, 10*time.Second)
		assert.Equal(t, "image", resp.Type)
		assert.Equal(t, []byte("after-wait"), resp.Data)

		connTS := newMockConn(t)
		expectScreenshot(connTS).Do(func(context.Context, workspacesdk.DesktopAction) { t.Error("toolset wait should not screenshot") }).AnyTimes()
		respTS := runWaitWithMockClock(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUseToolset20260801, connTS, `{"action":"wait","duration":1}`, time.Second)
		assert.Equal(t, fantasy.NewTextResponse("wait action performed"), respTS)

		// HoldKey duration seconds -> ms & cap at 300s.
		for _, tc := range []struct {
			dur  int64
			want int
		}{{2, 2000}, {1000, 300_000}} {
			c := newMockConn(t)
			gomock.InOrder(
				c.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, a workspacesdk.DesktopAction) (workspacesdk.DesktopActionResponse, error) {
					assert.Equal(t, "hold_key", a.Action)
					require.NotNil(t, a.Duration)
					assert.Equal(t, tc.want, *a.Duration)
					return workspacesdk.DesktopActionResponse{Output: "ok"}, nil
				}),
				expectScreenshot(c),
			)
			r := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124, c, nil, nil), "computer", fmt.Sprintf(`{"action":"hold_key","text":"shift","duration":%d}`, tc.dur))
			assert.False(t, r.IsError, r.Content)
		}

		// Toolset text results vs 20251124 image results.
		cStep := newMockConn(t)
		gomock.InOrder(
			expectDesktopAction(cStep, "left_click", workspacesdk.DesktopActionResponse{Output: "left_click action performed"}),
			expectDesktopAction(cStep, "type", workspacesdk.DesktopActionResponse{}),
			expectDesktopAction(cStep, "cursor_position", workspacesdk.DesktopActionResponse{Output: "x=10,y=20"}),
		)
		tsTool := newCUTool(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUseToolset20260801, cStep, nil, nil)
		for _, tc := range []struct{ in, want string }{
			{`{"action":"left_click","coordinate":[100,200]}`, "left_click action performed"},
			{`{"action":"type","text":"hello"}`, "type action performed"},
			{`{"action":"cursor_position"}`, "x=10,y=20"},
		} {
			assert.Equal(t, fantasy.NewTextResponse(tc.want), runTool(t, tsTool, "computer", tc.in))
		}
	})

	t.Run("HaltsStepAfterFailureOrRejection", func(t *testing.T) {
		t.Parallel()
		const haltedText = "Not executed: an earlier computer action in this turn failed."
		rejected := fantasy.ToolCallContent{ToolCallID: "c_rej", ToolName: "computer", Input: `{"action":"left_click",`}
		key := fantasy.ToolCallContent{ToolCallID: "c_key", ToolName: "computer", Input: `{"action":"key","text":"NotAKey"}`}
		click := fantasy.ToolCallContent{ToolCallID: "c_click", ToolName: "computer", Input: `{"action":"left_click","coordinate":[100,200]}`}
		typeText := fantasy.ToolCallContent{ToolCallID: "c_type", ToolName: "computer", Input: `{"action":"type","text":"hello"}`}
		screenshot := fantasy.ToolCallContent{ToolCallID: "c_ss", ToolName: "computer", Input: `{"action":"screenshot"}`}

		runStep := func(t *testing.T, runner fantasy.AgentTool, observed, executed []fantasy.ToolCallContent) []fantasy.ToolResultContent {
			t.Helper()
			out, err := chatloop.ExecuteLocalTools(context.Background(), chatloop.ExecuteLocalToolsOptions{
				ProviderTools: []chatloop.ProviderTool{{Runner: runner}}, ToolCalls: executed, ObservedToolCalls: observed, Clock: quartz.NewReal(),
			})
			require.NoError(t, err)
			var res []fantasy.ToolResultContent
			for _, c := range out.Content {
				if tr, ok := c.(fantasy.ToolResultContent); ok {
					res = append(res, tr)
				}
			}
			require.Len(t, res, len(executed))
			return res
		}
		for name, mkTool := range actionPerCallCUTools() {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				c1 := newMockConn(t)
				c1.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).Return(workspacesdk.DesktopActionResponse{}, xerrors.New("unknown key")).Times(1)
				calls := []fantasy.ToolCallContent{key, typeText, screenshot}
				res := runStep(t, mkTool(t, c1), calls, calls)
				require.ErrorContains(t, res[0].Result.(fantasy.ToolResultOutputContentError).Error, "unknown key")
				for _, r := range res[1:] {
					require.EqualError(t, r.Result.(fantasy.ToolResultOutputContentError).Error, haltedText)
				}

				res2 := runStep(t, mkTool(t, newMockConn(t)), []fantasy.ToolCallContent{rejected, typeText}, []fantasy.ToolCallContent{typeText})
				require.EqualError(t, res2[0].Result.(fantasy.ToolResultOutputContentError).Error, haltedText)

				if name == "Anthropic" {
					c3 := newMockConn(t)
					expectDesktopAction(c3, "left_click", workspacesdk.DesktopActionResponse{Output: "left_click action performed"})
					res3 := runStep(t, mkTool(t, c3), []fantasy.ToolCallContent{click, rejected}, []fantasy.ToolCallContent{click})
					require.Equal(t, fantasy.ToolResultOutputContentText{Text: "left_click action performed"}, res3[0].Result)
				}
			})
		}
	})

	t.Run("CoordinatesScrollRepeatAndValidation", func(t *testing.T) {
		t.Parallel()
		g := workspacesdk.DefaultDesktopGeometry()
		right, bottom := g.DeclaredWidth, g.DeclaredHeight

		// TopLeft [0,0], BottomRight [right-1,bottom-1], Scroll positive, KeyRepeat 3.
		for name, mkTool := range actionPerCallCUTools() {
			cTop := newMockConn(t)
			nTop := 1
			if name == "OpenAICompat" {
				nTop = 2
			}
			acts := recordDesktopActions(t, cTop, nTop, "aW1hZ2UtZGF0YQ==")
			require.False(t, runTool(t, mkTool(t, cTop), "computer", `{"action":"left_click","coordinate":[0,0]}`).IsError)
			assertCoordAction(t, (*acts)[0], "left_click", [2]int{0, 0})

			cBR := newMockConn(t)
			var got []workspacesdk.DesktopAction
			cBR.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, a workspacesdk.DesktopAction) (workspacesdk.DesktopActionResponse, error) {
				got = append(got, a)
				return workspacesdk.DesktopActionResponse{}, nil
			}).MinTimes(1)
			require.False(t, runTool(t, mkTool(t, cBR), "computer", fmt.Sprintf(`{"action":"left_click","coordinate":[%d,%d]}`, right-1, bottom-1)).IsError)
			assertCoordAction(t, got[0], "left_click", [2]int{right - 1, bottom - 1})

			// Reject off-screen, non-positive scroll, bad repeat, unsupported actions.
			for _, tc := range []struct{ in, want string }{
				{fmt.Sprintf(`{"action":"left_click","coordinate":[%d,10]}`, right), fmt.Sprintf("coordinate [%d, 10] is outside", right)},
				{fmt.Sprintf(`{"action":"mouse_move","coordinate":[10,%d]}`, bottom), fmt.Sprintf("coordinate [10, %d] is outside", bottom)},
				{`{"action":"scroll","coordinate":[-1,10],"scroll_direction":"down","scroll_amount":1}`, "coordinate [-1, 10] is outside"},
				{`{"action":"left_click_drag","start_coordinate":[10,-5],"coordinate":[20,20]}`, "start_coordinate [10, -5] is outside"},
				{`{"action":"scroll","coordinate":[10,20],"scroll_direction":"down","scroll_amount":0}`, "scroll_amount must be at least 1"},
				{`{"action":"scroll","coordinate":[10,20],"scroll_direction":"down","scroll_amount":-2}`, "scroll_amount must be at least 1"},
				{`{"action":"key","text":"Down","repeat":0}`, "repeat must be between 1 and 100"},
				{`{"action":"key","text":"Down","repeat":101}`, "repeat must be between 1 and 100"},
				{`{"action":"key_down","text":"shift"}`, "unsupported action"},
				{`{"action":"zoom"}`, "unsupported action"},
				{`{"action":""}`, "unsupported action"},
			} {
				resp := runTool(t, mkTool(t, newMockConn(t)), "computer", tc.in)
				assert.True(t, resp.IsError, name+" "+tc.in)
				assert.Contains(t, resp.Content, tc.want)
			}
		}

		// OpenAICompat extra undeclared actions, omitted/null coords, malformed coords, scroll forward.
		for _, act := range []string{"left_mouse_down", "left_mouse_up", "cursor_position"} {
			resp := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAICompat, "", newMockConn(t), nil, nil), "computer", fmt.Sprintf(`{"action":%q}`, act))
			assert.True(t, resp.IsError)
			assert.Contains(t, resp.Content, "unsupported action")
		}
		for _, in := range []string{`{"action":"left_click"}`, `{"action":"left_click","coordinate":null,"start_coordinate":null,"scroll_amount":null,"repeat":null}`} {
			c := newMockConn(t)
			acts := recordDesktopActions(t, c, 2, "aW1hZ2UtZGF0YQ==")
			require.False(t, runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAICompat, "", c, nil, nil), "computer", in).IsError)
			assert.Nil(t, (*acts)[0].Coordinate)
			assert.Nil(t, (*acts)[0].StartCoordinate)
			assert.Nil(t, (*acts)[0].ScrollAmount)
		}
		for _, in := range []string{`{"action":"left_click","coordinate":[]}`, `{"action":"left_click","coordinate":[5]}`, `{"action":"left_click","coordinate":[1,2,3]}`, `{"action":"left_click_drag","start_coordinate":[5],"coordinate":[10,10]}`} {
			resp := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAICompat, "", newMockConn(t), nil, nil), "computer", in)
			assert.True(t, resp.IsError)
			assert.Contains(t, resp.Content, "expected 2 elements")
		}
		cScroll := newMockConn(t)
		scrollActs := recordDesktopActions(t, cScroll, 2, "aW1hZ2UtZGF0YQ==")
		require.False(t, runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAICompat, "", cScroll, nil, nil), "computer", `{"action":"scroll","coordinate":[10,20],"scroll_direction":"down","scroll_amount":4}`).IsError)
		assertScrollAction(t, (*scrollActs)[0], [2]int{10, 20}, "down", 4)

		cRep := newMockConn(t)
		cRep.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, a workspacesdk.DesktopAction) (workspacesdk.DesktopActionResponse, error) {
			assertTextAction(t, a, "key", "Down")
			return workspacesdk.DesktopActionResponse{Output: "key action performed"}, nil
		}).Times(3)
		assert.Equal(t, fantasy.NewTextResponse("key action performed"), runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUseToolset20260801, cRep, nil, nil), "computer", `{"action":"key","text":"Down","repeat":3}`))

		// ConnError and InvalidInput.
		errTool := chattool.NewComputerUseTool(codersdk.ChatComputerUseProviderAnthropic, fantasyanthropic.ComputerUse20251124, right, bottom, func(context.Context) (workspacesdk.AgentConn, error) {
			return nil, xerrors.New("workspace not available")
		}, nil, quartz.NewReal(), slogtest.Make(t, nil))
		rConn := runTool(t, errTool, "computer", `{"action":"screenshot"}`)
		assert.True(t, rConn.IsError && assert.Contains(t, rConn.Content, "workspace not available"))
		rBad := runTool(t, errTool, "computer", `{invalid json`)
		assert.True(t, rBad.IsError && assert.Contains(t, rBad.Content, "invalid computer use input"))
	})
}

func TestComputerUseTool_OpenAI(t *testing.T) {
	t.Parallel()
	const png = "aW1hZ2UtZGF0YQ=="

	t.Run("BatchedEmptyWheelAndWait", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		acts := recordDesktopActions(t, conn, 16, png)
		resp := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAI, "", conn, nil, nil), "computer", `{
			"call_id":"call_batch","actions":[
				{"type":"screenshot"},{"type":"move","x":10,"y":20},
				{"type":"click","button":"left","x":30,"y":40},{"type":"click","button":"right","x":31,"y":41},{"type":"click","button":"middle","x":32,"y":42},
				{"type":"double_click","x":50,"y":60},
				{"type":"drag","path":[{"x":1,"y":2},{"x":3,"y":4},{"x":5,"y":6}]},
				{"type":"keypress","keys":["ctrl","s"]},{"type":"type","text":"hello"},
				{"type":"scroll","x":70,"y":80,"scroll_y":500,"scroll_x":-200}
			]}`)
		require.False(t, resp.IsError, resp.Content)
		assert.Equal(t, "image", resp.Type)
		require.Len(t, *acts, 16)
		for _, a := range *acts {
			assertScaled(t, a)
		}
		assertCoordAction(t, (*acts)[0], "mouse_move", [2]int{10, 20})
		assertCoordAction(t, (*acts)[1], "left_click", [2]int{30, 40})
		assertCoordAction(t, (*acts)[2], "right_click", [2]int{31, 41})
		assertCoordAction(t, (*acts)[3], "middle_click", [2]int{32, 42})
		assertCoordAction(t, (*acts)[4], "double_click", [2]int{50, 60})
		assertCoordAction(t, (*acts)[5], "mouse_move", [2]int{1, 2})
		assert.Equal(t, "left_mouse_down", (*acts)[6].Action)
		assertCoordAction(t, (*acts)[7], "mouse_move", [2]int{3, 4})
		assertCoordAction(t, (*acts)[8], "mouse_move", [2]int{5, 6})
		assert.Equal(t, "left_mouse_up", (*acts)[9].Action)
		assertTextAction(t, (*acts)[10], "key", "ctrl+s")
		assertTextAction(t, (*acts)[11], "type", "hello")
		assertCoordAction(t, (*acts)[12], "mouse_move", [2]int{70, 80})
		assertScrollAction(t, (*acts)[13], [2]int{70, 80}, "down", 5)
		assertScrollAction(t, (*acts)[14], [2]int{70, 80}, "left", 2)
		assert.Equal(t, "screenshot", (*acts)[15].Action)

		// Empty actions persists attachment.
		cEmpty := newMockConn(t)
		recordDesktopActions(t, cEmpty, 1, png)
		var storedName string
		rEmpty := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAI, "", cEmpty, func(_ context.Context, n, dn string, _ []byte) (chattool.AttachmentMetadata, error) {
			storedName = n
			require.Equal(t, n, dn)
			return chattool.AttachmentMetadata{FileID: uuid.New(), MediaType: "image/png", Name: n}, nil
		}, nil), "computer", `{"call_id":"c_empty","actions":[]}`)
		assert.Contains(t, storedName, "screenshot-")
		atts, err := chattool.AttachmentsFromMetadata(rEmpty.Metadata)
		require.NoError(t, err)
		require.Len(t, atts, 1)

		// Wheel click maps to middle_click.
		cWheel := newMockConn(t)
		wActs := recordDesktopActions(t, cWheel, 2, png)
		assert.False(t, runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAI, "", cWheel, nil, nil), "computer", `{"call_id":"c_w","actions":[{"type":"click","button":"wheel","x":10,"y":20}]}`).IsError)
		assertCoordAction(t, (*wActs)[0], "middle_click", [2]int{10, 20})

		// Wait uses mock clock.
		cWait := newMockConn(t)
		recordDesktopActions(t, cWait, 1, png)
		rWait := runWaitWithMockClock(t, codersdk.ChatComputerUseProviderOpenAI, "", cWait, `{"call_id":"c_wait","actions":[{"type":"wait"}]}`, time.Second)
		assert.Equal(t, "image", rWait.Type)
	})

	t.Run("DragReleaseRetryAndActionFailure", func(t *testing.T) {
		t.Parallel()
		cDrag := newMockConn(t)
		gomock.InOrder(
			expectDesktopAction(cDrag, "mouse_move", workspacesdk.DesktopActionResponse{Output: "ok"}),
			expectDesktopAction(cDrag, "left_mouse_down", workspacesdk.DesktopActionResponse{Output: "ok"}),
			expectDesktopAction(cDrag, "mouse_move", workspacesdk.DesktopActionResponse{Output: "ok"}),
			cDrag.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).Return(workspacesdk.DesktopActionResponse{}, xerrors.New("release failed")),
			expectDesktopAction(cDrag, "left_mouse_up", workspacesdk.DesktopActionResponse{Output: "ok"}),
		)
		rDrag := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAI, "", cDrag, nil, nil), "computer", `{"call_id":"c_rel","actions":[{"type":"drag","path":[{"x":1,"y":2},{"x":3,"y":4}]}]}`)
		assert.True(t, rDrag.IsError && assert.Contains(t, rDrag.Content, `action "left_mouse_up" failed`))

		cFail := newMockConn(t)
		gomock.InOrder(
			expectDesktopAction(cFail, "mouse_move", workspacesdk.DesktopActionResponse{Output: "ok"}),
			cFail.EXPECT().ExecuteDesktopAction(gomock.Any(), gomock.Any()).Return(workspacesdk.DesktopActionResponse{}, xerrors.New("desktop failed")),
		)
		rFail := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAI, "", cFail, nil, nil), "computer", `{"call_id":"c_fail","actions":[{"type":"move","x":10,"y":20},{"type":"type","text":"fail"}]}`)
		assert.True(t, rFail.IsError && assert.Contains(t, rFail.Content, `action "type" failed`))
	})

	t.Run("KeyNormalizationAndInputErrors", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct{ keys, want string }{
			{`["ctrl","s"]`, "ctrl+s"},
			{`["control","shift","alt","command","A"]`, "ctrl+shift+alt+meta+a"},
			{`["enter","escape","tab","space","backspace","delete"]`, "Return+Escape+Tab+space+BackSpace+Delete"},
			{`["ArrowUp","arrowdown","left","Right"]`, "Up+Down+Left+Right"},
			{`["f1","F12","5","Z"]`, "F1+F12+5+z"},
			{`["-"]`, "-"}, {`["="]`, "="}, {`["/"]`, "/"}, {`["."]`, "."},
			{`["["]`, "["}, {`["]"]`, "]"}, {`[";"]`, ";"}, {`["'"]`, "'"},
		} {
			c := newMockConn(t)
			acts := recordDesktopActions(t, c, 2, png)
			resp := runTool(t, newCUTool(t, codersdk.ChatComputerUseProviderOpenAI, "", c, nil, nil), "computer", `{"call_id":"k","actions":[{"type":"keypress","keys":`+tc.keys+`}]}`)
			assert.False(t, resp.IsError, tc.keys)
			assertTextAction(t, (*acts)[0], "key", tc.want)
		}

		tool := newCUTool(t, codersdk.ChatComputerUseProviderOpenAI, "", newMockConn(t), nil, nil)
		for _, tc := range []struct{ in, want string }{
			{`{"call_id":"e1","actions":[{"type":"click","button":"extra","x":10,"y":20}]}`, "unsupported OpenAI click button"},
			{`{"call_id":"e2","actions":[{"type":"hover","x":10,"y":20}]}`, `unsupported OpenAI computer action type "hover"`},
			{`{invalid json`, "invalid"},
			{`{"call_id":"e4","actions":[{"type":"drag","path":[{"x":10,"y":20}]}]}`, "requires at least two path points"},
			{`{"call_id":"e5","actions":[{"type":"keypress","keys":[]}]}`, "requires at least one key"},
			{`{"call_id":"e6","actions":[{"type":"keypress","keys":["ctrl",""]}]}`, "contains an empty key"},
			{`{"call_id":"e7","actions":[{"type":"keypress","keys":["ab"]}]}`, `unsupported OpenAI keypress "ab"`},
			{`{"call_id":"e8","actions":[{"type":"keypress","keys":["f99"]}]}`, `unsupported OpenAI keypress "f99"`},
			{`{"call_id":"e9","actions":[{"type":"keypress","keys":["PageDown"]}]}`, `unsupported OpenAI keypress "PageDown"`},
		} {
			resp := runTool(t, tool, "computer", tc.in)
			assert.True(t, resp.IsError, tc.in)
			assert.Contains(t, resp.Content, tc.want, tc.in)
		}
	})
}
