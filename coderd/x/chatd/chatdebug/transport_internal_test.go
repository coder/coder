package chatdebug

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/testutil"
)

func newTestSinkContext() (context.Context, *attemptSink) {
	sink := &attemptSink{}
	return withAttemptSink(context.Background(), sink), sink
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type stubReadCloser struct {
	r         io.Reader
	bytesRead int64
	errAt     int64 // >0 returns readErr once bytesRead reaches errAt
	readErr   error
	closed    bool
	closeErr  error
}

func (s *stubReadCloser) Read(p []byte) (int, error) {
	if s.errAt > 0 && s.bytesRead >= s.errAt {
		return 0, s.readErr
	}
	if s.errAt > 0 && int64(len(p)) > s.errAt-s.bytesRead {
		p = p[:s.errAt-s.bytesRead]
	}
	n, err := s.r.Read(p)
	s.bytesRead += int64(n)
	if s.errAt > 0 && s.bytesRead >= s.errAt {
		return n, s.readErr
	}
	return n, err
}

func (s *stubReadCloser) Close() error {
	s.closed = true
	return s.closeErr
}

func TestRecordingTransport_Requests(t *testing.T) {
	t.Parallel()

	// NoSink & NilBase pass through unchanged.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-API-Key", "resp-secret")
		w.Header().Set("X-Trace-ID", "t-1")
		if len(b) > 0 && strings.HasPrefix(string(b), "{") {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"resp-secret","safe":"ok"}`))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	for _, tr := range []*RecordingTransport{{Base: srv.Client().Transport}, {}} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
		require.NoError(t, err)
		resp, err := (&http.Client{Transport: tr}).Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.Equal(t, "ok", string(b))
	}

	client := &http.Client{Transport: &RecordingTransport{Base: srv.Client().Transport}}

	// CaptureRequest + CaptureResponse + redaction + deferred Close recording.
	ctx, sink := newTestSinkContext()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(`{"message":"hello","api_key":"secret"}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer top-secret")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	require.NoError(t, err)
	rawResp, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"token":"resp-secret","safe":"ok"}`, string(rawResp))
	require.Empty(t, sink.snapshot(), "deferred until Close")
	require.NoError(t, resp.Body.Close())
	a := sink.snapshot()[0]
	require.Equal(t, attemptStatusCompleted, a.Status)
	require.Equal(t, http.StatusCreated, a.ResponseStatus)
	require.Equal(t, RedactedValue, a.RequestHeaders["Authorization"])
	require.Equal(t, RedactedValue, a.ResponseHeaders["X-Api-Key"])
	require.Equal(t, "t-1", a.ResponseHeaders["X-Trace-Id"])
	require.JSONEq(t, `{"message":"hello","api_key":"[REDACTED]"}`, string(a.RequestBody))
	require.JSONEq(t, `{"token":"[REDACTED]","safe":"ok"}`, string(a.ResponseBody))

	// Shared GetBody restored; reset failure and close failure abort request before sending.
	const bodyStr = `{"message":"hello","api_key":"secret"}`
	rdr := bytes.NewReader([]byte(bodyStr))
	orig := &stubReadCloser{r: rdr}
	ctx2, sink2 := newTestSinkContext()
	req2, err := http.NewRequestWithContext(ctx2, http.MethodPost, srv.URL, orig)
	require.NoError(t, err)
	req2.ContentLength = int64(len(bodyStr))
	req2.GetBody = func() (io.ReadCloser, error) { _, err := rdr.Seek(0, io.SeekStart); return io.NopCloser(rdr), err }
	resp2, err := client.Do(req2)
	require.NoError(t, err)
	_, _ = io.ReadAll(resp2.Body)
	require.NoError(t, resp2.Body.Close())
	require.True(t, orig.closed)
	require.Len(t, sink2.snapshot(), 1)

	// GetBody reset error fails request without sending.
	ctx3, sink3 := newTestSinkContext()
	r3 := bytes.NewReader([]byte(bodyStr))
	req3, err := http.NewRequestWithContext(ctx3, http.MethodPost, srv.URL, io.NopCloser(r3))
	require.NoError(t, err)
	req3.ContentLength = int64(len(bodyStr))
	calls := 0
	req3.GetBody = func() (io.ReadCloser, error) {
		calls++
		if calls == 2 {
			return nil, xerrors.New("reset failed")
		}
		_, err := r3.Seek(0, io.SeekStart)
		return io.NopCloser(r3), err
	}
	resp3, err := client.Do(req3) //nolint:bodyclose // nil on error
	require.Nil(t, resp3)
	require.ErrorContains(t, err, "chatdebug: reset request body: reset failed")
	require.Empty(t, sink3.snapshot())

	// Request body close error fails request.
	ctx4, sink4 := newTestSinkContext()
	r4 := bytes.NewReader([]byte(bodyStr))
	orig4 := &stubReadCloser{r: r4, closeErr: xerrors.New("close failed")}
	req4, err := http.NewRequestWithContext(ctx4, http.MethodPost, srv.URL, orig4)
	require.NoError(t, err)
	req4.ContentLength = int64(len(bodyStr))
	req4.GetBody = func() (io.ReadCloser, error) { _, err := r4.Seek(0, io.SeekStart); return io.NopCloser(r4), err }
	resp4, err := client.Do(req4) //nolint:bodyclose // nil on error
	require.Nil(t, resp4)
	require.ErrorContains(t, err, "chatdebug: reset request body: close failed")
	require.True(t, orig4.closed)
	require.Empty(t, sink4.snapshot())

	// Strips URL userinfo & redacts sensitive query params, truncates large request body, skips non-replayable body.
	ctx5, sink5 := newTestSinkContext()
	uReq, err := http.NewRequestWithContext(ctx5, http.MethodGet, strings.Replace(srv.URL, "http://", "http://user:secret@", 1)+"?api_key=secret&safe=ok", nil)
	require.NoError(t, err)
	r5, err := client.Do(uReq)
	require.NoError(t, err)
	_, _ = io.ReadAll(r5.Body)
	require.NoError(t, r5.Body.Close())
	require.NotContains(t, sink5.snapshot()[0].URL, "user:secret")
	require.Contains(t, sink5.snapshot()[0].URL, "api_key=%5BREDACTED%5D")
	require.Contains(t, sink5.snapshot()[0].URL, "safe=ok")

	ctx6, sink6 := newTestSinkContext()
	bigReq, err := http.NewRequestWithContext(ctx6, http.MethodPost, srv.URL, strings.NewReader(strings.Repeat("x", maxRecordedRequestBodyBytes+1024)))
	require.NoError(t, err)
	r6, err := client.Do(bigReq)
	require.NoError(t, err)
	_, _ = io.ReadAll(r6.Body)
	require.NoError(t, r6.Body.Close())
	require.Equal(t, []byte("[TRUNCATED]"), sink6.snapshot()[0].RequestBody)

	ctx7, sink7 := newTestSinkContext()
	nrReq, err := http.NewRequestWithContext(ctx7, http.MethodPost, srv.URL, io.NopCloser(strings.NewReader(`{"a":1}`)))
	require.NoError(t, err)
	nrReq.GetBody = nil
	r7, err := client.Do(nrReq)
	require.NoError(t, err)
	_, _ = io.ReadAll(r7.Body)
	require.NoError(t, r7.Body.Close())
	require.Nil(t, sink7.snapshot()[0].RequestBody)
}

func TestRecordingTransport_ResponsesAndErrors(t *testing.T) {
	t.Parallel()

	// Streaming chunked JSON body + decoder close with Content-Length + premature close + large response truncation.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"safe":"stream",`))
			w.(http.Flusher).Flush()
			_, _ = w.Write([]byte(`"token":"chunk-secret"}`))
		case "/large":
			_, _ = w.Write([]byte(strings.Repeat("x", maxRecordedResponseBodyBytes+1024)))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"resp-secret","safe":"ok"}`))
		}
	}))
	defer srv.Close()
	client := &http.Client{Transport: &RecordingTransport{Base: srv.Client().Transport}}

	// Streaming read in small chunks.
	ctx, sink := newTestSinkContext()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/stream", nil)
	resp, err := client.Do(req)
	require.NoError(t, err)
	buf := make([]byte, 5)
	for {
		_, rErr := resp.Body.Read(buf)
		if errors.Is(rErr, io.EOF) {
			break
		}
		require.NoError(t, rErr)
	}
	require.NoError(t, resp.Body.Close())
	require.JSONEq(t, `{"safe":"stream","token":"[REDACTED]"}`, string(sink.snapshot()[0].ResponseBody))

	// Decoder consumes full Content-Length JSON -> completed.
	ctx, sink = newTestSinkContext()
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err = client.Do(req)
	require.NoError(t, err)
	var dec map[string]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&dec))
	require.NoError(t, resp.Body.Close())
	require.Equal(t, attemptStatusCompleted, sink.snapshot()[0].Status)

	// Premature close on known Content-Length -> failed.
	ctx, sink = newTestSinkContext()
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err = client.Do(req)
	require.NoError(t, err)
	_, _ = resp.Body.Read(make([]byte, 5))
	require.NoError(t, resp.Body.Close())
	require.Equal(t, attemptStatusFailed, sink.snapshot()[0].Status)
	require.NotEmpty(t, sink.snapshot()[0].Error)

	// Large response truncated (both known length and unknown length).
	ctx, sink = newTestSinkContext()
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/large", nil)
	resp, err = client.Do(req)
	require.NoError(t, err)
	_, _ = io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, []byte("[TRUNCATED]"), sink.snapshot()[0].ResponseBody)

	// Unknown-length truncated -> completed with [TRUNCATED].
	ctx, sink = newTestSinkContext()
	bigUnknown := &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", maxRecordedResponseBodyBytes+1024))), ContentLength: -1}, nil
	})}}
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, "http://example.invalid", nil)
	resp, err = bigUnknown.Do(req)
	require.NoError(t, err)
	_, _ = io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, attemptStatusCompleted, sink.snapshot()[0].Status)
	require.Equal(t, []byte("[TRUNCATED]"), sink.snapshot()[0].ResponseBody)

	// No-body responses (HEAD, 204, 304) succeed without reading.
	for _, tc := range []struct {
		method string
		status int
		cl     int64
	}{
		{http.MethodHead, http.StatusOK, 13},
		{http.MethodDelete, http.StatusNoContent, 0},
		{http.MethodGet, http.StatusNotModified, 42},
	} {
		ctx, sink = newTestSinkContext()
		c := &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader("")), ContentLength: tc.cl, Request: r}, nil
		})}}
		req, _ = http.NewRequestWithContext(ctx, tc.method, "http://example.invalid", nil)
		resp, err = c.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, attemptStatusCompleted, sink.snapshot()[0].Status)
	}

	// Transport error & URL credential sanitization in transport error.
	ctx, sink = newTestSinkContext()
	errClient := &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, xerrors.New("dial http://admin:s3cret@api.example.com/v1?api_key=sk-1234 refused")
	})}}
	req, _ = http.NewRequestWithContext(ctx, http.MethodPost, "http://example.invalid", strings.NewReader(`{"password":"secret","safe":"ok"}`))
	req.Header.Set("Authorization", "Bearer top")
	_, err = errClient.Do(req) //nolint:bodyclose // nil on error
	require.Error(t, err)
	ea := sink.snapshot()[0]
	require.Equal(t, attemptStatusFailed, ea.Status)
	require.Equal(t, RedactedValue, ea.RequestHeaders["Authorization"])
	require.JSONEq(t, `{"password":"[REDACTED]","safe":"ok"}`, string(ea.RequestBody))
	require.NotContains(t, ea.Error, "s3cret")
	require.NotContains(t, ea.Error, "sk-1234")
	require.Contains(t, ea.Error, "api_key=%5BREDACTED%5D")
}

func TestRecordingTransport_UnknownLengthAndContentTypes(t *testing.T) {
	t.Parallel()

	// Unknown-length close semantics (all 8 cases).
	for _, tc := range []struct {
		name, ct, body, wantStatus, wantErr, wantBody string
		readBytes                                     int
		decode, drain                                 bool
	}{
		{"DecoderJSONRedacted", "application/json", `{"token":"s","safe":"ok"}`, attemptStatusCompleted, "", `{"token":"[REDACTED]","safe":"ok"}`, 0, true, false},
		{"DecoderJSONClean", "application/json", `{"safe":"ok","count":1}`, attemptStatusCompleted, "", `{"safe":"ok","count":1}`, 0, true, false},
		{"DecoderTrailingDoc", "application/json", `{"token":"s","safe":"ok"}{"token":"2"}`, attemptStatusFailed, io.ErrUnexpectedEOF.Error(), `{"error":"chatdebug: body contains extra JSON values, redacted for safety"}`, 0, true, false},
		{"DecoderNDJSON", "application/x-ndjson", "{\"token\":\"s\",\"safe\":\"ok\"}\n{\"token\":\"2\"}\n", attemptStatusFailed, io.ErrUnexpectedEOF.Error(), "", 0, true, false},
		{"DecoderDrained", "application/json", `{"token":"s","safe":"ok"}`, attemptStatusCompleted, "", "", 0, true, true},
		{"CloseUnread", "application/json", `{"token":"s","safe":"ok"}`, attemptStatusFailed, io.ErrUnexpectedEOF.Error(), "", 0, false, false},
		{"PrematureClose", "application/json", `{"token":"s","safe":"ok"}`, attemptStatusFailed, io.ErrUnexpectedEOF.Error(), "", 5, false, false},
		{"SSEEarlyClose", "text/event-stream", "data: {\"token\":\"s\"}\n\ndata: [DONE]\n\n", attemptStatusFailed, io.ErrUnexpectedEOF.Error(), "", 5, false, false},
	} {
		ctx, sink := newTestSinkContext()
		c := &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {tc.ct}}, Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: -1}, nil
		})}}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.invalid", nil)
		resp, err := c.Do(req)
		require.NoError(t, err, tc.name)
		if tc.readBytes > 0 {
			_, err = resp.Body.Read(make([]byte, tc.readBytes))
			require.NoError(t, err)
		}
		if tc.decode {
			var m map[string]any
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&m))
		}
		if tc.drain {
			_, err = io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
		}
		require.NoError(t, resp.Body.Close())
		a := sink.snapshot()[0]
		require.Equal(t, tc.wantStatus, a.Status, tc.name)
		require.Equal(t, tc.wantErr, a.Error, tc.name)
		if tc.wantBody != "" {
			require.JSONEq(t, tc.wantBody, string(a.ResponseBody), tc.name)
		}
	}

	// Recorded body by content type (SSE, plain text, NDJSON, +json, lowercase CT, HTML fail-closed).
	sse := "data: {\"token\":\"secret\"}\n\ndata: [DONE]\n\n"
	for _, tc := range []struct {
		name, body, wantRaw string
		hdr                 http.Header
		cl                  int64
		skipClose           bool
		wantJSON            []string
	}{
		{"SSE", sse, sse, http.Header{"Content-Type": {"text/event-stream"}}, -1, false, nil},
		{"SSEWithoutClose", sse, sse, http.Header{"Content-Type": {"text/event-stream"}}, -1, true, nil},
		{"SSEEmptyWithoutClose", "", "", http.Header{"Content-Type": {"text/event-stream"}}, -1, true, nil},
		{"TextPlain", "plain text", "plain text", http.Header{"Content-Type": {"text/plain"}}, 10, false, nil},
		{"NDJSON", "{\"api_key\":\"sk\"}\n{\"token\":\"t\"}\n", "", http.Header{"Content-Type": {"application/x-ndjson"}}, 32, false, []string{`{"api_key":"[REDACTED]"}`, `{"token":"[REDACTED]"}`}},
		{"PlusJSON", `{"token":"s","ok":1}`, "", http.Header{"Content-Type": {"application/vnd.api+json"}}, 20, false, []string{`{"token":"[REDACTED]","ok":1}`}},
		{"LowercaseCT", `{"token":"s","ok":1}`, "", http.Header{"content-type": {"application/json"}}, 20, false, []string{`{"token":"[REDACTED]","ok":1}`}},
		{"HTMLFailClosed", `<html>502</html>`, "", http.Header{}, 16, false, []string{`{"error":"chatdebug: body is not valid JSON, redacted for safety"}`}},
	} {
		ctx, sink := newTestSinkContext()
		c := &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: tc.hdr, Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: tc.cl}, nil
		})}}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.invalid", nil)
		resp, err := c.Do(req) //nolint:bodyclose // intentional for skipClose cases
		require.NoError(t, err, tc.name)
		got, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		if !tc.skipClose {
			require.NoError(t, resp.Body.Close())
		}
		require.Equal(t, tc.body, string(got), tc.name)
		a := sink.snapshot()[0]
		require.Equal(t, attemptStatusCompleted, a.Status, tc.name)
		if tc.wantJSON == nil {
			require.Equal(t, tc.wantRaw, string(a.ResponseBody), tc.name)
		} else {
			lines := strings.Split(strings.TrimSuffix(string(a.ResponseBody), "\n"), "\n")
			require.Len(t, lines, len(tc.wantJSON), tc.name)
			for i, w := range tc.wantJSON {
				require.JSONEq(t, w, lines[i], tc.name)
			}
		}
	}
}

func TestRecordingTransport_ReadCloseErrorsDrainCapAndConcurrency(t *testing.T) {
	t.Parallel()

	// Mid-stream read error.
	ctx, sink := newTestSinkContext()
	c := &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: &stubReadCloser{r: strings.NewReader(`{"key":"value"}`), errAt: 10, readErr: io.ErrUnexpectedEOF}, ContentLength: -1}, nil
	})}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.invalid", nil)
	resp, err := c.Do(req)
	require.NoError(t, err)
	_, err = io.ReadAll(resp.Body)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, attemptStatusFailed, sink.snapshot()[0].Status)

	// Inner Close error (both JSON and SSE provisional upgrade).
	closeErr := xerrors.New("connection reset by peer")
	for _, ct := range []string{"application/json", "text/event-stream"} {
		ctx, sink = newTestSinkContext()
		payload := `{"ok":true}`
		if ct == "text/event-stream" {
			payload = "data: {\"token\":\"secret\"}\n\ndata: [DONE]\n\n"
		}
		c = &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {ct}}, Body: &stubReadCloser{r: strings.NewReader(payload), closeErr: closeErr}, ContentLength: -1}, nil
		})}}
		req, _ = http.NewRequestWithContext(ctx, http.MethodGet, "http://example.invalid", nil)
		resp, err = c.Do(req)
		require.NoError(t, err)
		_, err = io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.ErrorIs(t, resp.Body.Close(), closeErr)
		require.Equal(t, attemptStatusFailed, sink.snapshot()[0].Status)
		require.Contains(t, sink.snapshot()[0].Error, "connection reset by peer")
	}

	// MaxDrainBytesRespected.
	ctx, sink = newTestSinkContext()
	full := `{"safe":"ok"}` + strings.Repeat(" ", maxDrainBytes*2)
	tracker := &stubReadCloser{r: strings.NewReader(full)}
	c = &http.Client{Transport: &RecordingTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: tracker, ContentLength: -1}, nil
	})}}
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, "http://example.invalid", nil)
	resp, err = c.Do(req)
	require.NoError(t, err)
	var dec map[string]string
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&dec))
	require.NoError(t, resp.Body.Close())
	require.Equal(t, attemptStatusCompleted, sink.snapshot()[0].Status)
	require.Less(t, tracker.bytesRead, int64(len(full)))
	require.True(t, tracker.closed)

	// SSE concurrent Read/Close lock ordering (no deadlock).
	for i := range 100 {
		s := &attemptSink{}
		body := &recordingBody{inner: io.NopCloser(strings.NewReader("data: ping\n\n")), contentLength: -1, contentType: "text/event-stream", sink: s, startedAt: time.Now(), base: Attempt{Number: s.nextAttemptNumber()}}
		var wg sync.WaitGroup
		wg.Go(func() {
			for buf := make([]byte, 64); ; {
				if _, err := body.Read(buf); err != nil {
					return
				}
			}
		})
		wg.Go(func() { _ = body.Close() })
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(testutil.WaitShort):
			t.Fatalf("deadlock on iteration %d", i)
		}
	}
}
