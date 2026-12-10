package mcpclient_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/testutil"
)

type eventsTestParams struct {
	mcp.ParamsBase
	Name   string  `json:"name"`
	Cursor *string `json:"cursor"`
}

type eventsTestList struct {
	mcp.ResultBase
	Events     []mcpclient.EventType `json:"events"`
	NextCursor string                `json:"nextCursor,omitempty"`
}

type eventsTestEmpty struct{ mcp.ResultBase }

type eventsTestRequest struct {
	method string
	header http.Header
	params map[string]json.RawMessage
}

type eventsTestServer struct {
	url      string
	mu       sync.Mutex
	requests []eventsTestRequest
}

func (es *eventsTestServer) recorded() []eventsTestRequest {
	es.mu.Lock()
	defer es.mu.Unlock()
	return append([]eventsTestRequest(nil), es.requests...)
}

var eventsExtension = map[string]any{mcpclient.EventsExtensionID: map[string]any{}}

func newEventsTestServer(t *testing.T, extensions map[string]any) *eventsTestServer {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "events", Version: "1.0.0"}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Extensions: extensions},
	})
	et := func(name, schema string) mcpclient.EventType {
		return mcpclient.EventType{Name: name, Delivery: []mcpclient.DeliveryMode{mcpclient.DeliveryPoll}, InputSchema: json.RawMessage(schema)}
	}
	annotated := func(n int) string {
		props := make([]string, n)
		for i := range props {
			props[i] = fmt.Sprintf(`"p%d":{"type":"string","x-mcp-header":"H%d"}`, i, i)
		}
		return `{"type":"object","properties":{` + strings.Join(props, ",") + `}}`
	}
	pages := map[string]*eventsTestList{
		"": {NextCursor: "page2", Events: []mcpclient.EventType{
			et("a.created", `{"type":"object","properties":{"region":{"type":"string","x-mcp-header":"Region"},"filter":{"type":"object","properties":{"team":{"type":"string","x-mcp-header":"Team"}}},"source":{"type":"object","properties":{"repo":{"type":"object","properties":{"owner":{"type":"object","properties":{"login":{"type":"string","x-mcp-header":"Login"},"kind":{"type":"string","x-mcp-header":"Kind"}}}}}}}}}`),
			et("bad.items", `{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string","x-mcp-header":"Tag"}}}}`),
			et("bad.number", `{"type":"object","properties":{"limit":{"type":"number","x-mcp-header":"Limit"}}}`),
			et("bad.repeat", `{"type":"object","properties":{"a":{"type":"string","x-mcp-header":"Key"},"b":{"type":"string","x-mcp-header":"key"}}}`),
		}},
		"page2": {Events: []mcpclient.EventType{et("b.created", `{"type":"object"}`), et("bad.many", annotated(33))}},
	}
	for i := range 32 {
		pages["page2"].Events = append(pages["page2"].Events, et(fmt.Sprintf("full.%d", i), annotated(32)))
	}
	require.NoError(t, errors.Join(
		mcp.AddReceivingCustomMethod(srv, "events/list", func(_ context.Context, _ *mcp.ServerSession, p *eventsTestParams) (*eventsTestList, error) {
			return pages[ptr.NilToEmpty(p.Cursor)], nil
		}),
		mcp.AddReceivingCustomMethod(srv, "events/poll", func(_ context.Context, _ *mcp.ServerSession, p *eventsTestParams) (*mcpclient.PollResult, error) {
			if p.Name == "forbidden" {
				return nil, &jsonrpc.Error{Code: -32024, Message: "Forbidden", Data: json.RawMessage(`{"reason":"revoked"}`)}
			}
			return &mcpclient.PollResult{Cursor: ptr.Ref("c1"), NextPollMs: 30000}, nil
		}),
		mcp.AddReceivingCustomMethod(srv, "events/subscribe", func(_ context.Context, _ *mcp.ServerSession, p *eventsTestParams) (*mcpclient.SubscribeResult, error) {
			if p.Name == "anonymous" {
				return &mcpclient.SubscribeResult{Cursor: ptr.Ref("c1")}, nil
			}
			return &mcpclient.SubscribeResult{ID: "sub_1", Cursor: ptr.Ref("c1")}, nil
		}),
		mcp.AddReceivingCustomMethod(srv, "events/unsubscribe", func(context.Context, *mcp.ServerSession, *eventsTestParams) (*eventsTestEmpty, error) {
			return &eventsTestEmpty{}, nil
		}),
	))

	es := &eventsTestServer{}
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var msg struct {
			ID     json.RawMessage            `json:"id"`
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &msg)
		if strings.HasPrefix(msg.Method, "events/") {
			es.mu.Lock()
			es.requests = append(es.requests, eventsTestRequest{method: msg.Method, header: r.Header.Clone(), params: msg.Params})
			es.mu.Unlock()
			if string(msg.Params["name"]) == `"mismatch"` {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32020,"message":"header mismatch"}}`, msg.ID)
				return
			}
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	es.url = ts.URL
	return es
}

func connectEventsTest(t *testing.T, es *eventsTestServer) *mcpclient.EventsSession {
	t.Helper()
	cfg := database.MCPServerConfig{ID: uuid.New(), Slug: "events", Url: es.url, Transport: "streamable_http", AuthType: "none", ForwardCoderHeaders: true}
	s, err := mcpclient.ConnectEvents(testutil.Context(t, testutil.WaitShort), slogtest.Make(t, nil), cfg, nil, map[string]string{"X-Coder-Owner-Id": "owner-1"}, testMCPHTTPClient(nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestEvents(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	args := map[string]any{
		"region": "Hello, 世界", "filter": map[string]string{"team": "core"}, "other": 1,
		"source": map[string]any{"repo": map[string]any{"owner": map[string]any{"login": "octo", "kind": "org"}}},
	}
	hook := "https://coder.example.com/hook"

	// Requests: poll, subscribe, unsubscribe.
	for _, tc := range []struct {
		method string
		call   func(*mcpclient.EventsSession) error
		params map[string]string
	}{
		{"events/poll", func(s *mcpclient.EventsSession) error {
			_, err := s.Poll(ctx, mcpclient.PollParams{Name: "a.created", Arguments: args})
			return err
		}, map[string]string{"cursor": `null`}},
		{"events/subscribe", func(s *mcpclient.EventsSession) error {
			_, err := s.Subscribe(ctx, mcpclient.SubscribeParams{Name: "a.created", Arguments: args, Delivery: mcpclient.WebhookDelivery{URL: hook, Secret: "whsec_c2VjcmV0"}})
			return err
		}, map[string]string{"cursor": `null`, "delivery": `{"mode":"webhook","url":"` + hook + `","secret":"whsec_c2VjcmV0"}`}},
		{"events/unsubscribe", func(s *mcpclient.EventsSession) error { return s.Unsubscribe(ctx, "a.created", args, hook) }, map[string]string{"delivery": `{"url":"` + hook + `"}`}},
	} {
		es := newEventsTestServer(t, eventsExtension)
		s := connectEventsTest(t, es)
		require.NoError(t, tc.call(s), tc.method)
		reqs := es.recorded()
		req := reqs[len(reqs)-1]
		assert.Equal(t, tc.method, req.header.Get("Mcp-Method"))
		assert.Equal(t, "a.created", req.header.Get("Mcp-Name"))
		assert.Equal(t, "owner-1", req.header.Get("X-Coder-Owner-Id"))
		assert.Equal(t, "=?base64?SGVsbG8sIOS4lueVjA==?=", req.header.Get("Mcp-Param-Region"))
		assert.Equal(t, "core", req.header.Get("Mcp-Param-Team"))
		assert.Equal(t, "octo", req.header.Get("Mcp-Param-Login"))
		assert.Equal(t, "org", req.header.Get("Mcp-Param-Kind"))
		for k, w := range tc.params {
			assert.JSONEq(t, w, string(req.params[k]), k)
		}
	}

	// List pagination & annotation caps.
	s := connectEventsTest(t, newEventsTestServer(t, eventsExtension))
	require.True(t, s.Supported())
	types, err := s.List(ctx)
	require.NoError(t, err)
	var names []string
	for _, et := range types {
		names = append(names, et.Name)
	}
	want := []string{"a.created", "b.created"}
	for i := range 31 {
		want = append(want, fmt.Sprintf("full.%d", i))
	}
	assert.Equal(t, want, names)

	// Subscribe without ID errors.
	_, err = s.Subscribe(ctx, mcpclient.SubscribeParams{Name: "anonymous", Delivery: mcpclient.WebhookDelivery{URL: hook, Secret: "whsec_c2VjcmV0"}})
	require.Error(t, err)

	// Token for another server not sent.
	otherES := newEventsTestServer(t, eventsExtension)
	otherS, err := mcpclient.ConnectEvents(ctx, slogtest.Make(t, nil), database.MCPServerConfig{ID: uuid.New(), Slug: "events", Url: otherES.url, Transport: "streamable_http", AuthType: "oauth2"}, &database.MCPServerUserToken{MCPServerConfigID: uuid.New(), AccessToken: "other"}, nil, testMCPHTTPClient(nil))
	require.NoError(t, err)
	t.Cleanup(func() { _ = otherS.Close() })
	_, err = otherS.List(ctx)
	require.NoError(t, err)
	for _, r := range otherES.recorded() {
		assert.Empty(t, r.header.Get("Authorization"))
	}

	// Unsupported extension.
	unsupES := newEventsTestServer(t, nil)
	unsup := connectEventsTest(t, unsupES)
	assert.False(t, unsup.Supported())
	_, err = unsup.Poll(ctx, mcpclient.PollParams{Name: "a.created"})
	require.ErrorIs(t, err, mcpclient.ErrEventsUnsupported)
	assert.Empty(t, unsupES.recorded())

	// Errors: forbidden (-32024) and header mismatch retry (-32020).
	for _, tc := range []struct {
		event, data string
		code        int64
		methods     []string
	}{
		{"forbidden", `{"reason":"revoked"}`, -32024, nil},
		{"mismatch", "", -32020, []string{"events/list", "events/list", "events/poll", "events/list", "events/list", "events/poll"}},
	} {
		es := newEventsTestServer(t, eventsExtension)
		_, err := connectEventsTest(t, es).Poll(ctx, mcpclient.PollParams{Name: tc.event})
		var eErr *mcpclient.EventsError
		require.ErrorAs(t, err, &eErr)
		assert.Equal(t, tc.code, eErr.Code)
		if tc.data != "" {
			assert.JSONEq(t, tc.data, string(eErr.Data))
		}
		if tc.methods != nil {
			var got []string
			for _, r := range es.recorded() {
				got = append(got, r.method)
			}
			assert.Equal(t, tc.methods, got)
		}
	}
}
