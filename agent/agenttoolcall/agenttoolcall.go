// Package agenttoolcall deduplicates chat tool call requests and cancels
// tool calls.
package agenttoolcall

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/coder/coder/v2/agent/agentchat"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/quartz"
)

const (
	// forgetAfter is how long an entry is kept after its last request or
	// cancel. chatd resends unresolved tool calls on every retry, which keeps
	// their entries.
	forgetAfter = time.Hour

	// maxRequestBodyBytes bounds how much of a tool-call request body the
	// middleware buffers before admitting an entry. It sits above
	// httpapi.DefaultMaxRequestBodyBytes (4 MiB) so endpoints using httpapi.Read
	// or MaxBytesReader still enforce their own 4 MiB limit while file writes up
	// to 16 MiB are accepted.
	maxRequestBodyBytes = 16 << 20

	// minBudgetedBodyBytes exempts small responses (such as write-file, process
	// start/signal, and error JSON) from maxTotalSavedBodyBytes so large bodies
	// filling the table budget cannot degrade replay of small outcomes.
	minBudgetedBodyBytes = 4 << 10

	// maxSavedBodyBytes bounds the response body retained per entry for replay.
	// Larger responses are returned to the first caller and replaced in the
	// table with a compact receipt so memory per entry stays bounded.
	maxSavedBodyBytes = 4 << 20

	// maxTotalSavedBodyBytes bounds total response body bytes retained across
	// all entries in a Table. When adding a body larger than
	// minBudgetedBodyBytes would exceed the budget, the full response is
	// returned to the first caller and a compact receipt is stored for replay.
	maxTotalSavedBodyBytes = 32 << 20

	// cancelWriteTimeout extends the HTTP write deadline on cancel requests so
	// waiting for a long-running handler to finish does not trip the server's
	// 20s WriteTimeout.
	cancelWriteTimeout = 60 * time.Second
)

type key struct {
	chatID uuid.UUID
	id     uuid.UUID
}

type entry struct {
	expiresAt time.Time
	running   bool
	canceled  bool
	done      chan struct{} // closed once resp is set; nil if a cancel created the entry
	resp      workspacesdk.CancelToolCallResponse
}

// Table remembers tool calls by chat ID and tool call ID.
type Table struct {
	clock          quartz.Clock
	cancel         func(ctx context.Context, chatID, id uuid.UUID)
	mu             sync.Mutex
	entries        map[key]*entry
	savedBodyBytes int
}

// New returns a Table that calls cancel to stop work a canceled tool call
// left running, such as a process.
func New(clock quartz.Clock, cancel func(ctx context.Context, chatID, id uuid.UUID)) *Table {
	return &Table{clock: clock, cancel: cancel, entries: make(map[key]*entry)}
}

// sweepExpiredLocked deletes expired completed entries and releases their
// retained body byte count. t.mu must be held.
func (t *Table) sweepExpiredLocked(now time.Time) {
	for oldKey, old := range t.entries {
		if !old.running && now.After(old.expiresAt) {
			t.savedBodyBytes -= len(old.resp.Body)
			delete(t.entries, oldKey)
		}
	}
}

// add stores e under k and deletes expired completed entries. t.mu must be held.
func (t *Table) add(k key, e *entry) {
	now := t.clock.Now()
	e.expiresAt = now.Add(forgetAfter)
	t.sweepExpiredLocked(now)
	t.entries[k] = e
}

// Middleware runs each tool call request once and responds to repeats
// with the saved response, or with 409 if the tool call was canceled.
func (t *Table) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		chat, _ := agentchat.FromContext(ctx)
		if chat.ToolCallID == uuid.Nil {
			next.ServeHTTP(rw, r)
			return
		}

		// Buffer the body before admitting an entry so an incomplete upload or
		// oversized body never creates a table entry.
		if r.Body != nil {
			body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
			if err != nil {
				httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
					Message: "Incomplete request body.",
					Detail:  err.Error(),
				})
				return
			}
			if int64(len(body)) > maxRequestBodyBytes {
				httpapi.RecordRequestBodyLimit(ctx, maxRequestBodyBytes)
				httpapi.Write(ctx, rw, http.StatusRequestEntityTooLarge, codersdk.Response{
					Message: "Request body too large.",
					Detail:  fmt.Sprintf("Maximum request body size is %d bytes.", maxRequestBodyBytes),
				})
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
		}

		k := key{chatID: chat.ID, id: chat.ToolCallID}

		t.mu.Lock()
		e, found := t.entries[k]
		canceled := found && e.canceled
		if found {
			e.expiresAt = t.clock.Now().Add(forgetAfter)
		} else {
			e = &entry{running: true, done: make(chan struct{})}
			t.add(k, e)
		}
		t.mu.Unlock()

		if canceled {
			httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
				Message: "Tool call was canceled.",
			})
			return
		}
		if !found {
			resp := t.run(e, next, r)
			if ctx.Err() == nil {
				writeSavedResponse(rw, resp)
			}
			return
		}
		select {
		case <-e.done:
		case <-ctx.Done():
			return
		}
		writeSavedResponse(rw, e.resp)
	})
}

// run executes next and stores its response on e before closing e.done. When
// the response exceeds maxSavedBodyBytes, run returns the full response to the
// first caller and stores a compact 409 on e for any later replay.
func (t *Table) run(e *entry, next http.Handler, r *http.Request) (resp workspacesdk.CancelToolCallResponse) {
	rec := newResponseRecorder()
	finished := false
	defer func() {
		switch {
		case !finished:
			resp = syntheticResponse(r.Context(), http.StatusInternalServerError, "Tool call failed with an internal error. Its outcome is unknown.")
		case r.Context().Err() != nil && (rec.status == 0 || rec.status >= http.StatusInternalServerError):
			resp = syntheticResponse(r.Context(), http.StatusConflict, "Tool call was interrupted before it finished. Its outcome is unknown.")
		case rec.status == 0:
			resp = syntheticResponse(r.Context(), http.StatusInternalServerError, "Tool call returned without writing a response. Its outcome is unknown.")
		default:
			resp = rec.savedResponse()
		}

		t.mu.Lock()
		now := t.clock.Now()
		t.sweepExpiredLocked(now)
		cachedResp := resp
		if len(resp.Body) > maxSavedBodyBytes || (len(resp.Body) > minBudgetedBodyBytes && t.savedBodyBytes+len(resp.Body) > maxTotalSavedBodyBytes) {
			if resp.Status >= http.StatusBadRequest {
				cachedResp = syntheticResponse(r.Context(), resp.Status, "Tool call failed, and its response was too large to retain for replay.")
			} else {
				cachedResp = syntheticResponse(r.Context(), http.StatusConflict, "Tool call completed, but its response was too large to retain for replay.")
			}
		}
		t.savedBodyBytes += len(cachedResp.Body)
		e.running = false
		e.expiresAt = now.Add(forgetAfter)
		e.resp = cachedResp
		t.mu.Unlock()
		close(e.done)
	}()

	next.ServeHTTP(rec, r)
	finished = true
	return workspacesdk.CancelToolCallResponse{}
}

func syntheticResponse(ctx context.Context, status int, msg string) workspacesdk.CancelToolCallResponse {
	rec := newResponseRecorder()
	httpapi.Write(context.WithoutCancel(ctx), rec, status, codersdk.Response{Message: msg})
	return rec.savedResponse()
}

func writeSavedResponse(rw http.ResponseWriter, resp workspacesdk.CancelToolCallResponse) {
	if resp.ContentType != "" {
		rw.Header().Set("Content-Type", resp.ContentType)
	}
	rw.WriteHeader(resp.Status)
	_, _ = rw.Write(resp.Body) //nolint:errcheck // Client connection may have already closed.
}

type responseRecorder struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newResponseRecorder() *responseRecorder {
	return &responseRecorder{header: make(http.Header)}
}

func (r *responseRecorder) Header() http.Header {
	return r.header
}

func (r *responseRecorder) WriteHeader(code int) {
	if r.status != 0 {
		return
	}
	r.status = code
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	return r.body.Write(p)
}

func (r *responseRecorder) savedResponse() workspacesdk.CancelToolCallResponse {
	return workspacesdk.CancelToolCallResponse{
		Received:    true,
		Status:      r.status,
		ContentType: r.header.Get("Content-Type"),
		Body:        r.body.Bytes(),
	}
}

// Routes returns the handler for POST /{id}/cancel.
func (t *Table) Routes() http.Handler {
	r := chi.NewRouter()
	r.Post("/{id}/cancel", t.handleCancel)
	return r
}

// handleCancel marks the tool call canceled, waits for its request, stops
// its work, and responds with the saved response. It calls t.cancel even
// without an entry, because a process can outlive its entry.
func (t *Table) handleCancel(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = http.NewResponseController(rw).SetWriteDeadline(time.Now().Add(cancelWriteTimeout)) //nolint:errcheck // Best-effort; non-network writers return ErrNotSupported.

	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid tool call ID.",
			Detail:  err.Error(),
		})
		return
	}
	chat, _ := agentchat.FromContext(ctx)
	k := key{chatID: chat.ID, id: id}

	t.mu.Lock()
	e, found := t.entries[k]
	if found {
		e.canceled = true
		e.expiresAt = t.clock.Now().Add(forgetAfter)
	} else {
		e = &entry{canceled: true}
		t.add(k, e)
	}
	t.mu.Unlock()

	if e.done == nil {
		t.cancel(ctx, chat.ID, id)
		httpapi.Write(ctx, rw, http.StatusOK, workspacesdk.CancelToolCallResponse{})
		return
	}
	// Wait so that t.cancel also stops a process the request is still
	// starting.
	select {
	case <-e.done:
	case <-ctx.Done():
		return
	}
	t.cancel(ctx, chat.ID, id)
	httpapi.Write(ctx, rw, http.StatusOK, e.resp)
}
