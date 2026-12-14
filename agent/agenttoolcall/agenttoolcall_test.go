package agenttoolcall_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentchat"
	"github.com/coder/coder/v2/agent/agenttoolcall"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/httpmw"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// Per-route behavior is tested through the real agent in
// agent.TestAgent_ToolCall.

type canceledCall struct {
	chatID       uuid.UUID
	id           uuid.UUID
	runsFinished int64 // runs finished when cancel was called
}

// testServer serves /run and /panic behind a Table and reports the Table's
// cancel calls on canceled.
type testServer struct {
	clock         *quartz.Mock
	handler       http.Handler
	runs          atomic.Int64
	finished      atomic.Int64
	canceled      chan canceledCall
	entered       chan struct{} // receives when a run starts
	cancelEntered chan struct{} // receives when a cancel arrives, before the Table handles it
	block         chan struct{} // if set, runs wait until it is closed
}

func newTestServer(t *testing.T) *testServer {
	s := &testServer{
		clock:         quartz.NewMock(t),
		canceled:      make(chan canceledCall, 10),
		entered:       make(chan struct{}, 10),
		cancelEntered: make(chan struct{}, 10),
	}
	table := agenttoolcall.New(s.clock, func(_ context.Context, chatID, id uuid.UUID) {
		s.canceled <- canceledCall{chatID: chatID, id: id, runsFinished: s.finished.Load()}
	})
	r := chi.NewRouter()
	r.Use(httpmw.Recover(slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})), agentchat.Middleware, table.Middleware)
	r.Post("/run", func(rw http.ResponseWriter, r *http.Request) {
		n := s.runs.Add(1)
		s.entered <- struct{}{}
		if s.block != nil {
			<-s.block
		}
		httpapi.Write(r.Context(), rw, http.StatusCreated, codersdk.Response{Message: strconv.FormatInt(n, 10)})
		s.finished.Add(1)
	})
	r.Post("/panic", func(http.ResponseWriter, *http.Request) {
		s.runs.Add(1)
		panic("handler panic")
	})
	r.Post("/silent", func(http.ResponseWriter, *http.Request) {
		s.runs.Add(1)
	})
	r.Post("/echo", func(rw http.ResponseWriter, r *http.Request) {
		s.runs.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			httpapi.Write(r.Context(), rw, http.StatusBadRequest, codersdk.Response{Message: err.Error()})
			return
		}
		httpapi.Write(r.Context(), rw, http.StatusOK, codersdk.Response{Message: string(body)})
	})
	r.Post("/sized/{bytes}", func(rw http.ResponseWriter, r *http.Request) {
		s.runs.Add(1)
		n, err := strconv.Atoi(chi.URLParam(r, "bytes"))
		if err != nil {
			httpapi.Write(r.Context(), rw, http.StatusBadRequest, codersdk.Response{Message: err.Error()})
			return
		}
		status := http.StatusOK
		if raw := r.URL.Query().Get("status"); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil {
				status = parsed
			}
		}
		rw.Header().Set("Content-Type", "text/plain")
		rw.WriteHeader(status)
		_, _ = rw.Write(bytes.Repeat([]byte("a"), n))
	})
	r.Post("/status/{code}", func(rw http.ResponseWriter, r *http.Request) {
		s.runs.Add(1)
		s.entered <- struct{}{}
		<-r.Context().Done()
		code, err := strconv.Atoi(chi.URLParam(r, "code"))
		if err != nil {
			code = http.StatusInternalServerError
		}
		httpapi.Write(context.WithoutCancel(r.Context()), rw, code, codersdk.Response{Message: "handler status " + strconv.Itoa(code)})
		s.finished.Add(1)
	})
	cancels := table.Routes()
	r.Mount("/tool-calls", http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		s.cancelEntered <- struct{}{}
		cancels.ServeHTTP(rw, r)
	}))
	s.handler = r
	return s
}

func (s *testServer) doBody(ctx context.Context, path string, chatID, id uuid.UUID, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, body)
	req.Header.Set(workspacesdk.CoderChatIDHeader, chatID.String())
	if id != uuid.Nil {
		req.Header.Set(workspacesdk.CoderToolCallIDHeader, id.String())
	}
	rw := httptest.NewRecorder()
	s.handler.ServeHTTP(rw, req)
	return rw
}

func (s *testServer) do(ctx context.Context, path string, chatID, id uuid.UUID) *httptest.ResponseRecorder {
	return s.doBody(ctx, path, chatID, id, nil)
}

func (s *testServer) cancel(ctx context.Context, t *testing.T, chatID, id uuid.UUID) workspacesdk.CancelToolCallResponse {
	t.Helper()
	rw := s.do(ctx, "/tool-calls/"+id.String()+"/cancel", chatID, uuid.Nil)
	require.Equal(t, http.StatusOK, rw.Code)
	var resp workspacesdk.CancelToolCallResponse
	require.NoError(t, json.NewDecoder(rw.Body).Decode(&resp))
	return resp
}

func message(t *testing.T, body []byte) string {
	t.Helper()
	var resp codersdk.Response
	require.NoError(t, json.Unmarshal(body, &resp))
	return resp.Message
}

func TestMiddleware(t *testing.T) {
	t.Parallel()

	chatA, chatB := uuid.New(), uuid.New()
	tests := []struct {
		name        string
		before      func(ctx context.Context, t *testing.T, s *testServer, id uuid.UUID)
		path        string
		wantCode    int
		wantMessage string
		wantRuns    int64
	}{
		{
			name: "OtherChatsDoNotShare",
			before: func(ctx context.Context, t *testing.T, s *testServer, id uuid.UUID) {
				s.do(ctx, "/run", chatB, id)
				s.cancel(ctx, t, chatB, id)
			},
			path:     "/run",
			wantCode: http.StatusCreated, wantMessage: "2", wantRuns: 2,
		},
		{
			name: "ForgottenAfterOneHour",
			before: func(ctx context.Context, _ *testing.T, s *testServer, id uuid.UUID) {
				s.do(ctx, "/run", chatA, id)
				s.clock.Advance(time.Hour + time.Second)
				// Expired entries are deleted only when an entry is added.
				s.do(ctx, "/run", chatA, uuid.New())
			},
			path:     "/run",
			wantCode: http.StatusCreated, wantMessage: "3", wantRuns: 3,
		},
		{
			name: "RepeatKeepsRecord",
			before: func(ctx context.Context, _ *testing.T, s *testServer, id uuid.UUID) {
				s.do(ctx, "/run", chatA, id)
				s.clock.Advance(50 * time.Minute)
				s.do(ctx, "/run", chatA, id)
				s.clock.Advance(20 * time.Minute)
				s.do(ctx, "/run", chatA, uuid.New())
			},
			path:     "/run",
			wantCode: http.StatusCreated, wantMessage: "1", wantRuns: 2,
		},
		{
			name: "CancelKeepsRecord",
			before: func(ctx context.Context, t *testing.T, s *testServer, id uuid.UUID) {
				s.cancel(ctx, t, chatA, id)
				s.clock.Advance(50 * time.Minute)
				s.cancel(ctx, t, chatA, id)
				s.clock.Advance(20 * time.Minute)
				s.do(ctx, "/run", chatA, uuid.New())
			},
			path:     "/run",
			wantCode: http.StatusConflict, wantMessage: "canceled", wantRuns: 1,
		},
		{
			name: "RefusedRequestKeepsRecord",
			before: func(ctx context.Context, t *testing.T, s *testServer, id uuid.UUID) {
				s.cancel(ctx, t, chatA, id)
				s.clock.Advance(50 * time.Minute)
				s.do(ctx, "/run", chatA, id)
				s.clock.Advance(20 * time.Minute)
				s.do(ctx, "/run", chatA, uuid.New())
			},
			path:     "/run",
			wantCode: http.StatusConflict, wantMessage: "canceled", wantRuns: 1,
		},
		{
			name: "RepeatAfterPanicGetsUnknownOutcome",
			before: func(ctx context.Context, _ *testing.T, s *testServer, id uuid.UUID) {
				s.do(ctx, "/panic", chatA, id)
			},
			path:     "/panic",
			wantCode: http.StatusInternalServerError, wantMessage: "outcome is unknown", wantRuns: 1,
		},
		{
			name: "NoHeaderWriteGetsUnknownOutcome",
			before: func(ctx context.Context, _ *testing.T, s *testServer, id uuid.UUID) {
				s.do(ctx, "/silent", chatA, id)
			},
			path:     "/silent",
			wantCode: http.StatusInternalServerError, wantMessage: "without writing a response", wantRuns: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			s := newTestServer(t)
			id := uuid.New()
			tc.before(ctx, t, s, id)
			rw := s.do(ctx, tc.path, chatA, id)
			require.Equal(t, tc.wantCode, rw.Code)
			require.Contains(t, message(t, rw.Body.Bytes()), tc.wantMessage)
			require.Equal(t, tc.wantRuns, s.runs.Load())
		})
	}
}

func TestConcurrentRequestsRunOnce(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	s := newTestServer(t)
	s.block = make(chan struct{})
	chatID, id := uuid.New(), uuid.New()

	const requests = 10
	results := make(chan *httptest.ResponseRecorder, requests)
	for range requests {
		go func() { results <- s.do(ctx, "/run", chatID, id) }()
	}
	testutil.RequireReceive(ctx, t, s.entered)
	close(s.block)
	for range requests {
		rw := testutil.RequireReceive(ctx, t, results)
		require.Equal(t, http.StatusCreated, rw.Code)
		require.Equal(t, "1", message(t, rw.Body.Bytes()))
	}
	require.EqualValues(t, 1, s.runs.Load())
}

func TestCancel(t *testing.T) {
	t.Parallel()

	t.Run("NoRecord", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		s := newTestServer(t)
		chatID, id := uuid.New(), uuid.New()

		require.False(t, s.cancel(ctx, t, chatID, id).Received)
		c := testutil.RequireReceive(ctx, t, s.canceled)
		require.Equal(t, chatID, c.chatID)
		require.Equal(t, id, c.id)
		require.Equal(t, http.StatusConflict, s.do(ctx, "/run", chatID, id).Code)
		require.Zero(t, s.runs.Load())
	})

	t.Run("DuringRun", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		s := newTestServer(t)
		s.block = make(chan struct{})
		chatID, id := uuid.New(), uuid.New()

		runDone := make(chan *httptest.ResponseRecorder, 1)
		go func() { runDone <- s.do(ctx, "/run", chatID, id) }()
		testutil.RequireReceive(ctx, t, s.entered)
		cancelDone := make(chan workspacesdk.CancelToolCallResponse, 1)
		go func() {
			rw := s.do(ctx, "/tool-calls/"+id.String()+"/cancel", chatID, uuid.Nil)
			var resp workspacesdk.CancelToolCallResponse
			_ = json.NewDecoder(rw.Body).Decode(&resp)
			cancelDone <- resp
		}()
		// The cancel may mark the call before or after the run finishes;
		// the assertions hold either way.
		testutil.RequireReceive(ctx, t, s.cancelEntered)
		close(s.block)

		run := testutil.RequireReceive(ctx, t, runDone)
		resp := testutil.RequireReceive(ctx, t, cancelDone)
		require.True(t, resp.Received)
		require.Equal(t, run.Code, resp.Status)
		require.Equal(t, run.Body.Bytes(), resp.Body)
		c := testutil.RequireReceive(ctx, t, s.canceled)
		require.EqualValues(t, 1, c.runsFinished, "the cancel hook runs after the run, so a process still starting is stopped")
	})
}

func TestRequestCanceledResponseNormalization(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		handlerCode int
		wantCode    int
		wantMessage string
	}{
		{
			name:        "Normalizes5xxTo409",
			handlerCode: http.StatusBadGateway,
			wantCode:    http.StatusConflict,
			wantMessage: "interrupted",
		},
		{
			name:        "Preserves4xx",
			handlerCode: http.StatusBadRequest,
			wantCode:    http.StatusBadRequest,
			wantMessage: "handler status 400",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			s := newTestServer(t)
			chatID, id := uuid.New(), uuid.New()
			path := "/status/" + strconv.Itoa(tc.handlerCode)

			reqCtx, cancelReq := context.WithCancel(ctx)
			firstDone := make(chan struct{})
			go func() {
				defer close(firstDone)
				_ = s.do(reqCtx, path, chatID, id)
			}()
			testutil.RequireReceive(ctx, t, s.entered)
			cancelReq()
			<-firstDone

			repeat := s.do(ctx, path, chatID, id)
			require.Equal(t, tc.wantCode, repeat.Code)
			require.Contains(t, message(t, repeat.Body.Bytes()), tc.wantMessage)
			require.EqualValues(t, 1, s.runs.Load())
		})
	}
}

type failingReader struct {
	err error
}

func (r failingReader) Read([]byte) (int, error) {
	return 0, r.err
}

func TestRequestBodyHandling(t *testing.T) {
	t.Parallel()

	t.Run("IncompleteUploadDoesNotCreateEntry", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		s := newTestServer(t)
		chatID, id := uuid.New(), uuid.New()

		rw := s.doBody(ctx, "/echo", chatID, id, failingReader{err: xerrors.New("connection reset")})
		require.Equal(t, http.StatusBadRequest, rw.Code)
		require.Contains(t, message(t, rw.Body.Bytes()), "Incomplete request body")
		require.Zero(t, s.runs.Load())

		// Retry with a complete body executes normally.
		rw = s.doBody(ctx, "/echo", chatID, id, strings.NewReader("payload"))
		require.Equal(t, http.StatusOK, rw.Code)
		require.Equal(t, "payload", message(t, rw.Body.Bytes()))
		require.EqualValues(t, 1, s.runs.Load())
	})

	t.Run("OversizedRequestRejectedWithoutCreatingEntry", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		s := newTestServer(t)
		chatID, id := uuid.New(), uuid.New()

		oversized := bytes.NewReader(make([]byte, 16<<20+1))
		rw := s.doBody(ctx, "/echo", chatID, id, oversized)
		require.Equal(t, http.StatusRequestEntityTooLarge, rw.Code)
		require.Zero(t, s.runs.Load())

		rw = s.doBody(ctx, "/echo", chatID, id, strings.NewReader("ok"))
		require.Equal(t, http.StatusOK, rw.Code)
		require.Equal(t, "ok", message(t, rw.Body.Bytes()))
		require.EqualValues(t, 1, s.runs.Load())
	})

	t.Run("HalfClosedTruncatedUploadReturns400WithoutPoisoning", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		s := newTestServer(t)
		srv := httptest.NewServer(s.handler)
		t.Cleanup(srv.Close)

		chatID, id := uuid.New(), uuid.New()
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		require.NoError(t, err)
		tcpConn, ok := conn.(*net.TCPConn)
		require.True(t, ok)
		defer func() { _ = tcpConn.Close() }()

		rawReq := "POST /echo HTTP/1.1\r\n" +
			"Host: agent\r\n" +
			"Content-Length: 50\r\n" +
			workspacesdk.CoderChatIDHeader + ": " + chatID.String() + "\r\n" +
			workspacesdk.CoderToolCallIDHeader + ": " + id.String() + "\r\n" +
			"Connection: close\r\n\r\n" +
			"only-ten-b"
		_, err = tcpConn.Write([]byte(rawReq))
		require.NoError(t, err)
		require.NoError(t, tcpConn.CloseWrite())

		rawResp, err := io.ReadAll(tcpConn)
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(string(rawResp), "HTTP/1.1 400 "), "expected 400 Bad Request, got: %q", string(rawResp))
		require.Zero(t, s.runs.Load())

		// A valid retry with the same tool call ID must execute normally.
		rw := s.doBody(ctx, "/echo", chatID, id, strings.NewReader("complete"))
		require.Equal(t, http.StatusOK, rw.Code)
		require.Equal(t, "complete", message(t, rw.Body.Bytes()))
		require.EqualValues(t, 1, s.runs.Load())
	})
}

func TestOversizedSavedResponse(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	s := newTestServer(t)
	chatID := uuid.New()

	// Oversized 2xx: first caller gets full body, replay gets compact 409.
	okID := uuid.New()
	path := "/sized/" + strconv.Itoa(4<<20+1)
	first := s.do(ctx, path, chatID, okID)
	require.Equal(t, http.StatusOK, first.Code)
	require.Len(t, first.Body.Bytes(), 4<<20+1)
	repeat := s.do(ctx, path, chatID, okID)
	require.Equal(t, http.StatusConflict, repeat.Code)
	require.Contains(t, message(t, repeat.Body.Bytes()), "Tool call completed")

	// Oversized 5xx: replay preserves error status rather than claiming completion.
	errID := uuid.New()
	errPath := path + "?status=502"
	firstErr := s.do(ctx, errPath, chatID, errID)
	require.Equal(t, http.StatusBadGateway, firstErr.Code)
	require.Len(t, firstErr.Body.Bytes(), 4<<20+1)
	repeatErr := s.do(ctx, errPath, chatID, errID)
	require.Equal(t, http.StatusBadGateway, repeatErr.Code)
	require.Contains(t, message(t, repeatErr.Body.Bytes()), "Tool call failed")
	require.EqualValues(t, 2, s.runs.Load())
}

func TestTotalSavedBodyBudget(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	s := newTestServer(t)
	chatID := uuid.New()

	// Fill the 32 MiB table budget with 8 x 4 MiB responses.
	const chunk = 4 << 20
	path := "/sized/" + strconv.Itoa(chunk)
	for range 8 {
		id := uuid.New()
		first := s.do(ctx, path, chatID, id)
		require.Equal(t, http.StatusOK, first.Code)
		require.Len(t, first.Body.Bytes(), chunk)
		repeat := s.do(ctx, path, chatID, id)
		require.Equal(t, http.StatusOK, repeat.Code)
		require.Len(t, repeat.Body.Bytes(), chunk)
	}

	// A 9th large response (> 4 KiB) exceeds the total budget: first caller gets
	// the full body, replay gets the compact 409.
	overID := uuid.New()
	const overChunk = 8 << 10
	overPath := "/sized/" + strconv.Itoa(overChunk)
	first := s.do(ctx, overPath, chatID, overID)
	require.Equal(t, http.StatusOK, first.Code)
	require.Len(t, first.Body.Bytes(), overChunk)
	repeat := s.do(ctx, overPath, chatID, overID)
	require.Equal(t, http.StatusConflict, repeat.Code)
	require.Contains(t, message(t, repeat.Body.Bytes()), "too large to retain")

	// Small responses (<= 4 KiB), such as a panic 500, still retain their real
	// status and body even while the 32 MiB budget is full.
	panicID := uuid.New()
	_ = s.do(ctx, "/panic", chatID, panicID)
	panicReplay := s.do(ctx, "/panic", chatID, panicID)
	require.Equal(t, http.StatusInternalServerError, panicReplay.Code)
	require.Contains(t, message(t, panicReplay.Body.Bytes()), "outcome is unknown")

	// Advancing past forgetAfter releases expired entries' budget so large
	// responses cache again.
	s.clock.Advance(time.Hour + time.Second)
	afterID := uuid.New()
	first = s.do(ctx, path, chatID, afterID)
	require.Equal(t, http.StatusOK, first.Code)
	repeat = s.do(ctx, path, chatID, afterID)
	require.Equal(t, http.StatusOK, repeat.Code)
	require.Len(t, repeat.Body.Bytes(), chunk)
	require.EqualValues(t, 11, s.runs.Load())
}

func TestRunningEntryNotEvicted(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	s := newTestServer(t)
	s.block = make(chan struct{})
	chatID, id := uuid.New(), uuid.New()

	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { firstDone <- s.do(ctx, "/run", chatID, id) }()
	testutil.RequireReceive(ctx, t, s.entered)

	// Advance past forgetAfter and add another entry; the running entry must stay.
	s.clock.Advance(2 * time.Hour)
	otherDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { otherDone <- s.do(ctx, "/run", chatID, uuid.New()) }()
	testutil.RequireReceive(ctx, t, s.entered)

	// A retry of the first tool call must join the still-running entry, not start a second run.
	retryDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { retryDone <- s.do(ctx, "/run", chatID, id) }()

	close(s.block)
	first := testutil.RequireReceive(ctx, t, firstDone)
	retry := testutil.RequireReceive(ctx, t, retryDone)
	_ = testutil.RequireReceive(ctx, t, otherDone)
	require.Equal(t, first.Code, retry.Code)
	require.Equal(t, first.Body.Bytes(), retry.Body.Bytes())
	require.EqualValues(t, 2, s.runs.Load())
}
