package chaterror_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/codersdk"
)

func providerErr(msg string, status int, headers map[string]string, body ...[]byte) error {
	var b []byte
	if len(body) > 0 {
		b = body[0]
	}
	return &fantasy.ProviderError{Message: msg, StatusCode: status, ResponseHeaders: headers, ResponseBody: b}
}

func httpDump(contentType, body string) []byte {
	return []byte("HTTP/1.1 400 Bad Request\r\nContent-Type: " + contentType + "\r\n\r\n" + body)
}

func jsonDump(body string) []byte { return httpDump("application/json", body) }

func TestClassify(t *testing.T) {
	t.Parallel()

	const (
		authMsg    = "Authentication with the AI provider failed. Check the API key and permissions."
		configMsg  = "The AI provider rejected the model configuration. Check the selected model and provider settings."
		unavail    = "The AI provider is temporarily unavailable."
		unexpected = "The AI provider returned an unexpected error."
	)
	disabledErr := func(prov string) error {
		return &fantasy.ProviderError{
			Title:      fantasy.ErrorTitleForStatusCode(http.StatusServiceUnavailable),
			Message:    fmt.Sprintf("%s: AI provider %q is disabled\n", codersdk.ChatErrorKindProviderDisabled, prov),
			StatusCode: http.StatusServiceUnavailable,
		}
	}

	tests := []struct {
		name string
		err  error
		want chaterror.ClassifiedError
	}{
		{
			name: "AmbiguousOverload",
			err:  xerrors.New("status 529 from upstream"),
			want: chaterror.ClassifiedError{Message: "The AI provider is temporarily overloaded.", Detail: "status 529 from upstream", Kind: codersdk.ChatErrorKindOverloaded, Retryable: true, StatusCode: 529},
		},
		{
			name: "ExplicitAnthropicOverload",
			err:  xerrors.New("anthropic overloaded_error"),
			want: chaterror.ClassifiedError{Message: "Anthropic is temporarily overloaded.", Detail: "anthropic overloaded_error", Kind: codersdk.ChatErrorKindOverloaded, Provider: "anthropic", Retryable: true},
		},
		{
			name: "AnthropicMissingMessageStop",
			err:  xerrors.Errorf("anthropic stream closed before message_stop: %w", io.EOF),
			want: chaterror.ClassifiedError{Message: "Anthropic stream closed unexpectedly before the response completed.", Kind: codersdk.ChatErrorKindTimeout, Provider: "anthropic", Retryable: true},
		},
		{
			name: "OpenAIResponsesMissingTerminalEvent",
			err:  xerrors.Errorf("openai responses stream closed before terminal event: %w", io.EOF),
			want: chaterror.ClassifiedError{Message: "OpenAI stream closed unexpectedly before the response completed.", Kind: codersdk.ChatErrorKindTimeout, Provider: "openai", Retryable: true},
		},
		{
			name: "FunctionCallFilterMentionKeepsOwnClassification",
			err:  xerrors.New("status 401: function_call_filter is not supported for this endpoint"),
			want: chaterror.ClassifiedError{Message: authMsg, Kind: codersdk.ChatErrorKindAuth, StatusCode: 401},
		},
		{
			name: "GeminiFunctionCallFilter",
			err:  xerrors.New(`stream response: received error while streaming: {"message":"gemini dropped the model's generated function call (finish_reason \"function_call_filter: MALFORMED_FUNCTION_CALL\")","type":"invalid_response_error","code":"malformed_function_call"}`),
			want: chaterror.ClassifiedError{Message: "Gemini rejected the model's generated function call as malformed.", Kind: codersdk.ChatErrorKindGeneric, Provider: "google", Retryable: true},
		},
		{
			name: "AuthBeatsConfig",
			err:  xerrors.New("authentication failed: invalid model"),
			want: chaterror.ClassifiedError{Message: authMsg, Kind: codersdk.ChatErrorKindAuth},
		},
		{
			name: "PureConfig",
			err:  xerrors.New("invalid model"),
			want: chaterror.ClassifiedError{Message: configMsg, Detail: "invalid model", Kind: codersdk.ChatErrorKindConfig},
		},
		{
			name: "BareForbidden",
			err:  xerrors.New("forbidden"),
			want: chaterror.ClassifiedError{Message: authMsg, Kind: codersdk.ChatErrorKindAuth},
		},
		{
			name: "Status401Auth",
			err:  xerrors.New("status 401 from upstream"),
			want: chaterror.ClassifiedError{Message: authMsg, Kind: codersdk.ChatErrorKindAuth, StatusCode: 401},
		},
		{
			name: "Status403Auth",
			err:  xerrors.New("status 403 from upstream"),
			want: chaterror.ClassifiedError{Message: authMsg, Kind: codersdk.ChatErrorKindAuth, StatusCode: 403},
		},
		{
			name: "AIBudget402JSONBody",
			err: providerErr(`POST "http://coder-aibridge/v1/messages": 402 Payment Required`, 402, nil,
				jsonDump(`{"type":"error","error":{"type":"billing_error","message":"AI budget of US$10.00 exceeded. Please contact an administrator for more details.","code":"budget_exceeded"}}`)),
			want: chaterror.ClassifiedError{
				Message:         "Your Coder AI budget has been exceeded. Contact your Coder administrator to review the AI budget settings.",
				Detail:          "AI budget of US$10.00 exceeded. Please contact an administrator for more details.",
				Kind:            codersdk.ChatErrorKindUsageLimit,
				StatusCode:      402,
				AIGatewayBudget: true,
			},
		},
		{
			name: "HTMLBodyDoesNotBecomeDetail",
			err:  providerErr(`POST "https://example.com/v1/messages": 403 Forbidden`, 403, nil, httpDump("text/html", "<html><body>Forbidden</body></html>")),
			want: chaterror.ClassifiedError{Message: authMsg, Detail: `POST "https://example.com/v1/messages": 403 Forbidden`, Kind: codersdk.ChatErrorKindAuth, StatusCode: 403},
		},
		{
			name: "ForbiddenContextLengthIsConfig",
			err:  xerrors.New("forbidden: context length exceeded"),
			want: chaterror.ClassifiedError{Message: configMsg, Detail: "forbidden: context length exceeded", Kind: codersdk.ChatErrorKindConfig},
		},
		{
			name: "Status429RateLimit",
			err:  xerrors.New("status 429 from upstream"),
			want: chaterror.ClassifiedError{Message: "The AI provider is rate limiting requests.", Detail: "status 429 from upstream", Kind: codersdk.ChatErrorKindRateLimit, Retryable: true, StatusCode: 429},
		},
		{
			name: "RateLimitDoesNotBeatConfig",
			err:  xerrors.New("status 429: invalid model"),
			want: chaterror.ClassifiedError{Message: configMsg, Detail: "status 429: invalid model", Kind: codersdk.ChatErrorKindConfig, StatusCode: 429},
		},
		{
			name: "UsageLimitDoesNotBeatConfigWith429",
			err:  xerrors.New("status 429: invalid model quota"),
			want: chaterror.ClassifiedError{Message: configMsg, Detail: "status 429: invalid model quota", Kind: codersdk.ChatErrorKindConfig, StatusCode: 429},
		},
		{
			name: "ServiceUnavailableTimeout",
			err:  xerrors.New("service unavailable"),
			want: chaterror.ClassifiedError{Message: unavail, Detail: "service unavailable", Kind: codersdk.ChatErrorKindTimeout, Retryable: true},
		},
		{
			name: "TimeoutDoesNotBeatConfigStatus",
			err:  xerrors.New("status 503: invalid model"),
			want: chaterror.ClassifiedError{Message: configMsg, Detail: "status 503: invalid model", Kind: codersdk.ChatErrorKindConfig, StatusCode: 503},
		},
		{
			name: "TimeoutDoesNotBeatConfigMessage",
			err:  xerrors.New("service unavailable: model not found"),
			want: chaterror.ClassifiedError{Message: configMsg, Detail: "service unavailable: model not found", Kind: codersdk.ChatErrorKindConfig},
		},
		{
			name: "ConnectionRefusedUnsupportedModelIsConfig",
			err:  xerrors.New("connection refused: unsupported model"),
			want: chaterror.ClassifiedError{Message: configMsg, Detail: "connection refused: unsupported model", Kind: codersdk.ChatErrorKindConfig},
		},
		{
			name: "DeadlineExceededNonRetryable",
			err:  context.DeadlineExceeded,
			want: chaterror.ClassifiedError{Message: "The request timed out before it completed.", Detail: "context deadline exceeded", Kind: codersdk.ChatErrorKindTimeout},
		},
		{
			name: "ProviderTransportResetRetryable",
			err:  errors.Join(chaterror.ErrProviderTransportReset, context.Canceled),
			want: chaterror.ClassifiedError{Message: unavail, Detail: "provider transport reset context canceled", Kind: codersdk.ChatErrorKindTimeout, Retryable: true},
		},
		{
			name: "BareContextCanceledNonRetryable",
			err:  context.Canceled,
			want: chaterror.ClassifiedError{Message: "The request was canceled before it completed.", Kind: codersdk.ChatErrorKindGeneric},
		},
		{
			name: "Status500ContextCanceledRetryable",
			err:  xerrors.Errorf("received status 500 from upstream: %w", context.Canceled),
			want: chaterror.ClassifiedError{Message: unexpected, Detail: "received status 500 from upstream: context canceled", Kind: codersdk.ChatErrorKindGeneric, Retryable: true, StatusCode: 500},
		},
		{
			name: "ProviderStatus500ContextCanceledRetryable",
			err:  xerrors.Errorf("provider stream closed: %w", errors.Join(context.Canceled, &fantasy.ProviderError{Message: "context canceled", StatusCode: 500})),
			want: chaterror.ClassifiedError{Message: unexpected, Detail: "context canceled", Kind: codersdk.ChatErrorKindGeneric, Retryable: true, StatusCode: 500},
		},
		{
			name: "ProviderDisabledOpenAI",
			err:  disabledErr("openai"),
			want: chaterror.ClassifiedError{Message: "The OpenAI provider has been disabled. Contact your Coder administrator.", Detail: `provider_disabled: AI provider "openai" is disabled`, Kind: codersdk.ChatErrorKindProviderDisabled, Provider: "openai", StatusCode: 503},
		},
		{
			name: "ProviderDisabledUnknownProvider",
			err:  disabledErr("mycustomprovider"),
			want: chaterror.ClassifiedError{Message: "The AI provider has been disabled. Contact your Coder administrator.", Detail: `provider_disabled: AI provider "mycustomprovider" is disabled`, Kind: codersdk.ChatErrorKindProviderDisabled, StatusCode: 503},
		},
		{
			name: "ProviderDisabledPlainString",
			err:  xerrors.New(`provider_disabled: AI provider "anthropic" is disabled`),
			want: chaterror.ClassifiedError{Message: "The Anthropic provider has been disabled. Contact your Coder administrator.", Detail: `provider_disabled: AI provider "anthropic" is disabled`, Kind: codersdk.ChatErrorKindProviderDisabled, Provider: "anthropic"},
		},
		{
			name: "ProviderDisabledBeatsTimeout503",
			err:  disabledErr("google"),
			want: chaterror.ClassifiedError{Message: "The Google provider has been disabled. Contact your Coder administrator.", Detail: `provider_disabled: AI provider "google" is disabled`, Kind: codersdk.ChatErrorKindProviderDisabled, Provider: "google", StatusCode: 503},
		},
		{
			name: "Generic503IsTimeout",
			err:  &fantasy.ProviderError{Message: "service unavailable", StatusCode: 503},
			want: chaterror.ClassifiedError{Message: unavail, Detail: "service unavailable", Kind: codersdk.ChatErrorKindTimeout, Retryable: true, StatusCode: 503},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, chaterror.Classify(tt.err))
		})
	}
}

func TestClassify_OpenAIResponsesAPIDiagnostics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, err, body, wantDetail string
		forbidden                   []string
	}{
		{
			name:       "FunctionCallOutputMissing",
			err:        "No Tool Output Found For Function Call call_sensitive123",
			body:       `{"error":{"message":"No tool output found for function call call_sensitive123"}}`,
			wantDetail: "OpenAI Responses API request continuity diagnostic: match=function_call_output_missing.",
			forbidden:  []string{"call_sensitive123"},
		},
		{
			name:       "WebSearchReasoningMissing",
			err:        "Item 'ws_sensitive123' of type 'web_search_call' WAS PROVIDED WITHOUT ITS REQUIRED 'reasoning' item: 'rs_sensitive123'",
			body:       `{"error":{"message":"Item 'ws_sensitive123' of type 'web_search_call' was provided without its required 'reasoning' item: 'rs_sensitive123'"}}`,
			wantDetail: "OpenAI Responses API request continuity diagnostic: match=web_search_reasoning_missing.",
			forbidden:  []string{"ws_sensitive123", "rs_sensitive123"},
		},
	}

	for _, tt := range tests {
		for _, mode := range []struct {
			suffix     string
			err        error
			wantStatus int
		}{
			{"BareString", xerrors.New(tt.err), 0},
			{"WrappedProviderError", xerrors.Errorf("provider request failed: %w", providerErr("", 400, nil, jsonDump(tt.body))), 400},
		} {
			t.Run(tt.name+"/"+mode.suffix, func(t *testing.T) {
				t.Parallel()
				got := chaterror.Classify(mode.err)
				require.Equal(t, codersdk.ChatErrorKindGeneric, got.Kind)
				require.False(t, got.Retryable)
				require.Equal(t, mode.wantStatus, got.StatusCode)
				require.Contains(t, got.Message, "chat continuation")
				require.Contains(t, got.Message, "internal state mismatch")
				require.Contains(t, got.Message, "not a configuration or billing issue")
				require.Equal(t, tt.wantDetail, got.Detail)
				for _, f := range tt.forbidden {
					require.NotContains(t, got.Message, f)
					require.NotContains(t, got.Detail, f)
				}
			})
		}
	}
}

func TestClassify_PatternCoverage(t *testing.T) {
	t.Parallel()

	const unavail = "The AI provider is temporarily unavailable."
	tests := []struct {
		err     string
		kind    codersdk.ChatErrorKind
		retry   bool
		wantMsg string
	}{
		{"overloaded", codersdk.ChatErrorKindOverloaded, true, ""},
		{"rate limit", codersdk.ChatErrorKindRateLimit, true, ""},
		{"rate_limit", codersdk.ChatErrorKindRateLimit, true, ""},
		{"rate limited", codersdk.ChatErrorKindRateLimit, true, ""},
		{"rate-limited", codersdk.ChatErrorKindRateLimit, true, ""},
		{"too many requests", codersdk.ChatErrorKindRateLimit, true, ""},
		{"timeout", codersdk.ChatErrorKindTimeout, true, unavail},
		{"timed out", codersdk.ChatErrorKindTimeout, true, ""},
		{"service unavailable", codersdk.ChatErrorKindTimeout, true, ""},
		{"unavailable", codersdk.ChatErrorKindTimeout, true, ""},
		{"connection reset", codersdk.ChatErrorKindTimeout, true, unavail},
		{"connection refused", codersdk.ChatErrorKindTimeout, true, unavail},
		{"eof", codersdk.ChatErrorKindTimeout, true, unavail},
		{"broken pipe", codersdk.ChatErrorKindTimeout, true, unavail},
		{"bad gateway", codersdk.ChatErrorKindTimeout, true, ""},
		{"gateway timeout", codersdk.ChatErrorKindTimeout, true, ""},
		{"client conn", codersdk.ChatErrorKindTimeout, true, ""},
		{"goaway", codersdk.ChatErrorKindTimeout, true, ""},
		{"http2: stream closed", codersdk.ChatErrorKindTimeout, true, ""},
		{"use of closed network connection", codersdk.ChatErrorKindTimeout, true, ""},
		{"internal_error; received from peer", codersdk.ChatErrorKindTimeout, true, ""},
		{"refused_stream; received from peer", codersdk.ChatErrorKindTimeout, true, ""},
		{"cancel; received from peer", codersdk.ChatErrorKindTimeout, true, ""},
		{"enhance_your_calm; received from peer", codersdk.ChatErrorKindTimeout, true, ""},
		{"no_error; received from peer", codersdk.ChatErrorKindTimeout, true, ""},
		{"authentication", codersdk.ChatErrorKindAuth, false, ""},
		{"unauthorized", codersdk.ChatErrorKindAuth, false, ""},
		{"invalid api key", codersdk.ChatErrorKindAuth, false, ""},
		{"invalid_api_key", codersdk.ChatErrorKindAuth, false, ""},
		{"forbidden", codersdk.ChatErrorKindAuth, false, ""},
		{"quota", codersdk.ChatErrorKindUsageLimit, false, ""},
		{"billing", codersdk.ChatErrorKindUsageLimit, false, ""},
		{"insufficient_quota", codersdk.ChatErrorKindUsageLimit, false, ""},
		{"payment required", codersdk.ChatErrorKindUsageLimit, false, ""},
		{"status 500: internal server error checking user AI budget", codersdk.ChatErrorKindGeneric, true, ""},
		{"invalid model", codersdk.ChatErrorKindConfig, false, ""},
		{"model not found", codersdk.ChatErrorKindConfig, false, ""},
		{"model_not_found", codersdk.ChatErrorKindConfig, false, ""},
		{"unsupported model", codersdk.ChatErrorKindConfig, false, ""},
		{"context length exceeded", codersdk.ChatErrorKindConfig, false, ""},
		{"context_exceeded", codersdk.ChatErrorKindConfig, false, ""},
		{"maximum context length", codersdk.ChatErrorKindConfig, false, ""},
		{"malformed config", codersdk.ChatErrorKindConfig, false, ""},
		{"malformed configuration", codersdk.ChatErrorKindConfig, false, ""},
		{"server error", codersdk.ChatErrorKindGeneric, true, ""},
		{"internal server error", codersdk.ChatErrorKindGeneric, true, ""},
		{"chat interrupted", codersdk.ChatErrorKindGeneric, false, ""},
		{"request interrupted", codersdk.ChatErrorKindGeneric, false, ""},
		{"operation interrupted", codersdk.ChatErrorKindGeneric, false, ""},
		{"status 408", codersdk.ChatErrorKindTimeout, true, ""},
		{"status 500", codersdk.ChatErrorKindGeneric, true, ""},
		{"provider_disabled", codersdk.ChatErrorKindProviderDisabled, false, ""},
	}

	for _, tt := range tests {
		t.Run(tt.err, func(t *testing.T) {
			t.Parallel()
			got := chaterror.Classify(xerrors.New(tt.err))
			require.Equal(t, tt.kind, got.Kind)
			require.Equal(t, tt.retry, got.Retryable)
			if tt.wantMsg != "" {
				require.Equal(t, tt.wantMsg, got.Message)
			}
		})
	}
}

func TestClassify_HTTP2(t *testing.T) {
	t.Parallel()

	peerReset := func(id uint32, code http2.ErrCode) http2.StreamError {
		return http2.StreamError{StreamID: id, Code: code, Cause: xerrors.New("received from peer")}
	}
	const unavail = "The AI provider is temporarily unavailable."

	t.Run("TransportStrings", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			err, prov, msg string
		}{
			{"http2: client connection force closed via ClientConn.Close", "", unavail},
			{"http2: Transport received Server's graceful shutdown GOAWAY", "", unavail},
			{"http2: server sent GOAWAY and closed the connection", "", unavail},
			{"http2: stream closed", "", unavail},
			{"stream error: stream ID 455; INTERNAL_ERROR; received from peer", "", unavail},
			{`Post "https://example.com/v1/messages": use of closed network connection`, "", unavail},
			{"http2: client conn is closed", "", unavail},
			{"http2: client conn not usable", "", unavail},
			{"http2: client conn could not be established", "", unavail},
			{"http2: client connection lost", "", unavail},
			{`stream response: Post "https://api.anthropic.com/v1/messages": http2: client connection force closed via ClientConn.Close`, "anthropic", "Anthropic is temporarily unavailable."},
			{`stream response: Post "https://api.openai.com/v1/chat/completions": http2: client connection force closed via ClientConn.Close`, "openai", "OpenAI is temporarily unavailable."},
			{`stream response: Post "https://api.anthropic.com/v1/messages": stream error: stream ID 455; INTERNAL_ERROR; received from peer`, "anthropic", "Anthropic is temporarily unavailable."},
			{`stream response: Post "https://generativelanguage.googleapis.com/v1beta/models/gemini-pro:streamGenerateContent": http2: server sent GOAWAY and closed the connection`, "google", "Google is temporarily unavailable."},
		} {
			got := chaterror.Classify(xerrors.New(tc.err))
			require.Equal(t, codersdk.ChatErrorKindTimeout, got.Kind, tc.err)
			require.True(t, got.Retryable, tc.err)
			require.Equal(t, tc.prov, got.Provider, tc.err)
			require.Equal(t, tc.msg, got.Message, tc.err)
			if tc.prov != "" {
				require.Equal(t, tc.err, got.Detail)
			}
		}
	})

	t.Run("StreamErrorValuesAndStreamIDNotStatus", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			err   error
			kind  codersdk.ChatErrorKind
			retry bool
		}{
			{"Internal", peerReset(455, http2.ErrCodeInternal), codersdk.ChatErrorKindTimeout, true},
			{"RefusedStream", peerReset(455, http2.ErrCodeRefusedStream), codersdk.ChatErrorKindTimeout, true},
			{"CancelPointer", &http2.StreamError{StreamID: 455, Code: http2.ErrCodeCancel, Cause: xerrors.New("received from peer")}, codersdk.ChatErrorKindTimeout, true},
			{"EnhanceYourCalm", peerReset(455, http2.ErrCodeEnhanceYourCalm), codersdk.ChatErrorKindTimeout, true},
			{"NoError", peerReset(455, http2.ErrCodeNo), codersdk.ChatErrorKindTimeout, true},
			{"CancelWithoutPeerCause", http2.StreamError{StreamID: 455, Code: http2.ErrCodeCancel}, codersdk.ChatErrorKindGeneric, false},
			{"InternalLocalCause", http2.StreamError{StreamID: 455, Code: http2.ErrCodeInternal, Cause: xerrors.New("local transport reset")}, codersdk.ChatErrorKindGeneric, false},
			{"Protocol", peerReset(455, http2.ErrCodeProtocol), codersdk.ChatErrorKindGeneric, false},
			{"FlowControl", peerReset(455, http2.ErrCodeFlowControl), codersdk.ChatErrorKindGeneric, false},
			{"FrameSize", peerReset(455, http2.ErrCodeFrameSize), codersdk.ChatErrorKindGeneric, false},
			{"Compression", peerReset(455, http2.ErrCodeCompression), codersdk.ChatErrorKindGeneric, false},
			{"AuthLikeStreamID", peerReset(401, http2.ErrCodeInternal), codersdk.ChatErrorKindTimeout, true},
			{"TimeoutLikeStreamID", peerReset(503, http2.ErrCodeProtocol), codersdk.ChatErrorKindGeneric, false},
			{"StringAuthLikeStreamID", xerrors.New("stream error: stream ID 401; INTERNAL_ERROR; received from peer"), codersdk.ChatErrorKindTimeout, true},
			{"StringTimeoutLikeStreamID", xerrors.New("stream error: stream ID 503; PROTOCOL_ERROR; received from peer"), codersdk.ChatErrorKindGeneric, false},
		} {
			got := chaterror.Classify(tc.err)
			require.Equal(t, tc.kind, got.Kind, tc.name)
			require.Equal(t, tc.retry, got.Retryable, tc.name)
			require.Zero(t, got.StatusCode, tc.name)
		}
	})

	t.Run("StatusCodeBeatsHTTP2", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			err    error
			kind   codersdk.ChatErrorKind
			retry  bool
			status int
		}{
			{xerrors.Errorf("provider returned status 401: %w", peerReset(455, http2.ErrCodeInternal)), codersdk.ChatErrorKindAuth, false, 401},
			{xerrors.New("http2: server error 429 Too Many Requests"), codersdk.ChatErrorKindRateLimit, true, 429},
			{xerrors.New("http2: 401 unauthorized"), codersdk.ChatErrorKindAuth, false, 401},
			{xerrors.New("http2: client conn is closed: status 429 Too Many Requests"), codersdk.ChatErrorKindRateLimit, true, 429},
			{xerrors.New("http2: server sent GOAWAY: status 401 unauthorized"), codersdk.ChatErrorKindAuth, false, 401},
		} {
			got := chaterror.Classify(tc.err)
			require.Equal(t, tc.kind, got.Kind)
			require.Equal(t, tc.retry, got.Retryable)
			require.Equal(t, tc.status, got.StatusCode)
		}
	})
}

func TestClassify_UsageLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		err        error
		withProv   string
		wantKind   codersdk.ChatErrorKind
		wantRetry  bool
		wantStatus int
		wantProv   string
		wantBudget bool
		wantDetail string
		wantMsg    string
	}{
		{
			name:     "QuotaBeatsAuth",
			err:      xerrors.New("unauthorized: insufficient_quota"),
			wantKind: codersdk.ChatErrorKindUsageLimit,
		},
		{
			name:     "OpenAIInsufficientQuotaRealWorld",
			err:      xerrors.New(`stream response: received error while streaming: {"type":"insufficient_quota","code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details. For more information on this error, read the docs: https://platform.openai.com/docs/guides/error-codes/api-errors.","param":null}`),
			wantKind: codersdk.ChatErrorKindUsageLimit,
			wantProv: "openai",
		},
		{
			name:       "StructuredDetailMatchesBilling",
			err:        providerErr("upstream failed", 500, nil, jsonDump(`{"error":{"message":"check your billing plan"}}`)),
			wantKind:   codersdk.ChatErrorKindUsageLimit,
			wantStatus: 500,
			wantDetail: "check your billing plan",
		},
		{
			name:       "InsufficientQuotaBeats429Text",
			err:        xerrors.New("status 429: insufficient_quota"),
			wantKind:   codersdk.ChatErrorKindUsageLimit,
			wantStatus: 429,
		},
		{
			name:       "InsufficientQuotaBeats429Structured",
			err:        providerErr("upstream failed", 429, nil, jsonDump(`{"error":{"message":"insufficient_quota"}}`)),
			wantKind:   codersdk.ChatErrorKindUsageLimit,
			wantStatus: 429,
		},
		{
			name:       "OpenAIBudgetExceeded429",
			err:        providerErr(`POST "https://api.example.com/v1/chat/completions": 429 Too Many Requests`, 429, nil, jsonDump(`{"error":{"type":"insufficient_quota","message":"Spending cap reached.","code":"budget_exceeded"}}`)),
			wantKind:   codersdk.ChatErrorKindUsageLimit,
			wantStatus: 429,
			wantBudget: true,
			wantDetail: "Spending cap reached.",
		},
		{
			name:       "OwnerMessageProviderQuota",
			err:        providerErr(`POST "http://coder-aibridge/v1/chat/completions": 429 Too Many Requests`, 429, nil, jsonDump(`{"error":{"type":"insufficient_quota","message":"You exceeded your current quota.","code":"insufficient_quota"}}`)),
			withProv:   "openai",
			wantKind:   codersdk.ChatErrorKindUsageLimit,
			wantStatus: 429,
			wantProv:   "openai",
			wantMsg:    "OpenAI reports that the account's usage quota or credits are exhausted. Contact your Coder administrator to review billing for the provider account.",
		},
		{
			name:       "OwnerMessageAIGatewayBudget",
			err:        providerErr(`POST "http://coder-aibridge/v1/chat/completions": 429 Too Many Requests`, 429, nil, jsonDump(`{"error":{"type":"insufficient_quota","message":"AI budget of US$10.00 exceeded.","code":"budget_exceeded"}}`)),
			withProv:   "openai",
			wantKind:   codersdk.ChatErrorKindUsageLimit,
			wantStatus: 429,
			wantProv:   "openai",
			wantBudget: true,
			wantMsg:    "Your Coder AI budget has been exceeded. Contact your Coder administrator to review the AI budget settings.",
		},
		{
			name:       "GoogleQuotaTextDoesNotBeat429",
			err:        xerrors.New("gemini status 429: Resource has been exhausted (e.g. check quota)."),
			wantKind:   codersdk.ChatErrorKindRateLimit,
			wantRetry:  true,
			wantStatus: 429,
			wantProv:   "google",
		},
		{
			name:       "AzureQuotaRemainingDoesNotBeat429",
			err:        xerrors.New("azure openai exceeded token rate limit; quota remaining: 0; status 429"),
			wantKind:   codersdk.ChatErrorKindRateLimit,
			wantRetry:  true,
			wantStatus: 429,
			wantProv:   "azure",
		},
		{
			name:       "BillingPlanRateLimitStays429",
			err:        xerrors.New("status 429: rate limited: upgrade your billing plan for higher rate limits"),
			wantKind:   codersdk.ChatErrorKindRateLimit,
			wantRetry:  true,
			wantStatus: 429,
		},
		{
			name:       "StructuredQuotaTextStays429",
			err:        providerErr("Resource has been exhausted (e.g. check quota).", 429, nil),
			wantKind:   codersdk.ChatErrorKindRateLimit,
			wantRetry:  true,
			wantStatus: 429,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := chaterror.Classify(tt.err)
			if tt.withProv != "" {
				got = got.WithProvider(tt.withProv)
			}
			require.Equal(t, tt.wantKind, got.Kind)
			require.Equal(t, tt.wantRetry, got.Retryable)
			require.Equal(t, tt.wantStatus, got.StatusCode)
			require.Equal(t, tt.wantProv, got.Provider)
			require.Equal(t, tt.wantBudget, got.AIGatewayBudget)
			if tt.wantDetail != "" {
				require.Equal(t, tt.wantDetail, got.Detail)
			}
			if tt.wantMsg != "" {
				require.Equal(t, tt.wantMsg, got.Message)
			}
		})
	}
}

func TestWithProviderAndRetryAfter(t *testing.T) {
	t.Parallel()

	t.Run("WithProvider", func(t *testing.T) {
		t.Parallel()
		c1 := chaterror.Classify(xerrors.New("openai received status 429 from upstream"))
		require.Equal(t, "openai", c1.Provider)
		require.Equal(t, chaterror.ClassifiedError{
			Message: "Azure OpenAI is rate limiting requests.", Detail: "openai received status 429 from upstream",
			Kind: codersdk.ChatErrorKindRateLimit, Provider: "azure", Retryable: true, StatusCode: 429,
		}, c1.WithProvider("azure openai"))

		c2 := chaterror.Classify(xerrors.New("received status 429 from upstream"))
		require.Empty(t, c2.Provider)
		require.Equal(t, "openai", c2.WithProvider("openai").Provider)

		c3 := chaterror.Classify(providerErr("", 429, map[string]string{"Retry-After": "30"}))
		require.Equal(t, 30*time.Second, c3.RetryAfter)
		require.Equal(t, chaterror.ClassifiedError{
			Message: "OpenAI is rate limiting requests.", Kind: codersdk.ChatErrorKindRateLimit,
			Provider: "openai", Retryable: true, StatusCode: 429, RetryAfter: 30 * time.Second,
		}, c3.WithProvider("openai"))
	})

	t.Run("RetryAfterHeaders", func(t *testing.T) {
		t.Parallel()
		gotMs := chaterror.Classify(providerErr("upstream failed", 429, map[string]string{"Retry-After": "30", "ReTrY-AfTeR-Ms": "1500"}))
		require.Equal(t, 1500*time.Millisecond, gotMs.RetryAfter)

		gotInvalid := chaterror.Classify(providerErr("upstream failed", 429, map[string]string{"Retry-After": "definitely not a delay"}))
		require.Zero(t, gotInvalid.RetryAfter)

		offset := 3 * time.Second
		retryAt := time.Now().Add(offset).Truncate(time.Second).Add(time.Second).UTC().Format(http.TimeFormat)
		gotDate := chaterror.Classify(providerErr("upstream failed", 429, map[string]string{"Retry-After": retryAt}))
		require.GreaterOrEqual(t, gotDate.RetryAfter, offset-time.Second)
		require.LessOrEqual(t, gotDate.RetryAfter, offset+time.Second)
	})
}

func TestClassify_ProviderDetailAndDumps(t *testing.T) {
	t.Parallel()

	bedrockWrapped := `POST \"https://bedrock-runtime.eu-north-1.amazonaws.com/v1/messages\": 400 Bad Request {\"message\":\"The provided request is not valid\"}`
	braceURLWrapped := `POST \"https://example.com/{resource}/invoke\": 400 Bad Request {\"message\":\"real error\"}`
	nonJSONInner := `POST \"https://bedrock-runtime.eu-north-1.amazonaws.com/v1/messages\": 400 Bad Request {\"foo\":\"bar\"}`

	tests := []struct {
		name       string
		err        error
		withProv   string
		wantDetail string
		wantKind   codersdk.ChatErrorKind
		wantRetry  bool
		wantMsg    string
	}{
		{
			name:       "NestedErrorMessage",
			err:        providerErr("", 400, nil, jsonDump(`{"error":{"type":"invalid_request_error","message":"Image exceeds 5 MB maximum."}}`)),
			wantDetail: "Image exceeds 5 MB maximum.",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "TopLevelMessage",
			err:        providerErr("", 400, nil, jsonDump(`{"message":"The provided request is not valid"}`)),
			wantDetail: "The provided request is not valid",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "UnwrapsBedrockWrapper",
			err:        providerErr("", 400, nil, jsonDump(`{"error":{"message":"`+bedrockWrapped+`","type":"api_error"}}`)),
			withProv:   "bedrock",
			wantDetail: "The provided request is not valid",
			wantKind:   codersdk.ChatErrorKindGeneric,
			wantMsg:    "AWS Bedrock returned an unexpected error.",
		},
		{
			name:       "DoesNotUnwrapNonTransportMessage",
			err:        providerErr("", 400, nil, jsonDump(`{"error":{"message":"Value {x} is not allowed."}}`)),
			wantDetail: "Value {x} is not allowed.",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "UnwrapsWrapperWithBraceInURL",
			err:        providerErr("", 400, nil, jsonDump(`{"error":{"message":"`+braceURLWrapped+`"}}`)),
			wantDetail: "real error",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "KeepsWrapperWhenNoBody",
			err:        providerErr(`POST "https://example.com/api": 500 Internal Server Error`, 500, nil),
			wantDetail: `POST "https://example.com/api": 500 Internal Server Error`,
			wantKind:   codersdk.ChatErrorKindGeneric,
			wantRetry:  true,
		},
		{
			name:       "KeepsWrapperWhenInnerNotMessage",
			err:        providerErr("", 400, nil, jsonDump(`{"error":{"message":"`+nonJSONInner+`"}}`)),
			wantDetail: `POST "https://bedrock-runtime.eu-north-1.amazonaws.com/v1/messages": 400 Bad Request {"foo":"bar"}`,
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "PrefersNestedOverTopLevel",
			err:        providerErr("", 400, nil, jsonDump(`{"message":"top level","error":{"message":"nested wins"}}`)),
			wantDetail: "nested wins",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "TopLevelWhenErrorIsNonObject",
			err:        providerErr("", 429, nil, jsonDump(`{"message":"rate limited","error":"rate_limit"}`)),
			wantDetail: "rate limited",
			wantKind:   codersdk.ChatErrorKindRateLimit,
			wantRetry:  true,
		},
		{
			name:       "AuthKeepsStructuredDetail",
			err:        providerErr("invalid api key test-key", 401, nil, jsonDump(`{"error":{"message":"Incorrect API key provided."}}`)),
			wantDetail: "Incorrect API key provided.",
			wantKind:   codersdk.ChatErrorKindAuth,
		},
		{
			name:       "FallbackTrimsProviderMessage",
			err:        providerErr("  image exceeds 5 MB maximum  ", 400, nil),
			wantDetail: "image exceeds 5 MB maximum",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "UnwrapsWrapperInMessageFallback",
			err:        providerErr(`POST "https://bedrock-runtime.eu-north-1.amazonaws.com/v1/messages": 400 Bad Request {"message":"The provided request is not valid"}`, 400, nil),
			wantDetail: "The provided request is not valid",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "SkipsHTMLBody",
			err:        providerErr("upstream failed", 502, nil, httpDump("text/html", "<html><body>502 Bad Gateway</body></html>")),
			wantDetail: "upstream failed",
			wantKind:   codersdk.ChatErrorKindTimeout,
			wantRetry:  true,
		},
		{
			name:       "SkipsWhitespaceOnlyBody",
			err:        providerErr("upstream failed", 400, nil, httpDump("text/plain", "  \n\t\n")),
			wantDetail: "upstream failed",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "PlainTextFirstLineOnly",
			err:        providerErr("", 400, nil, httpDump("text/plain", "first line of the error\nsecond line\n")),
			wantDetail: "first line of the error",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "JSONBodyWithoutMessage",
			err:        providerErr("upstream failed", 400, nil, httpDump("text/plain", `{"type":"error"}`)),
			wantDetail: "upstream failed",
			wantKind:   codersdk.ChatErrorKindGeneric,
		},
		{
			name:       "PlainTextQuotaOn503",
			err:        providerErr("", 503, nil, httpDump("text/plain", "quota exceeded for this key\n")),
			wantDetail: "quota exceeded for this key",
			wantKind:   codersdk.ChatErrorKindUsageLimit,
		},
		{
			name:       "DechunksPlainTextBody",
			err:        providerErr("", 403, nil, []byte("HTTP/1.1 403 Forbidden\r\nContent-Type: text/plain; charset=utf-8\r\nTransfer-Encoding: chunked\r\n\r\nf\r\nquota exceeded \r\nd\r\nfor this key.\r\n0\r\n\r\n")),
			wantDetail: "quota exceeded for this key.",
			wantKind:   codersdk.ChatErrorKindUsageLimit,
		},
		{
			name:       "GoogleRawMessageWithBlankLine",
			err:        providerErr("google: model overloaded", 500, nil, []byte("model overloaded\n\nplease try again later")),
			wantDetail: "google: model overloaded",
			wantKind:   codersdk.ChatErrorKindOverloaded,
			wantRetry:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := chaterror.Classify(tt.err)
			if tt.withProv != "" {
				got = got.WithProvider(tt.withProv)
			}
			require.Equal(t, tt.wantDetail, got.Detail)
			require.Equal(t, tt.wantKind, got.Kind)
			require.Equal(t, tt.wantRetry, got.Retryable)
			if tt.wantMsg != "" {
				require.Equal(t, tt.wantMsg, got.Message)
			}
		})
	}

	t.Run("TruncatesLongDetail", func(t *testing.T) {
		t.Parallel()
		got := chaterror.Classify(providerErr("", 400, nil, jsonDump(`{"error":{"message":"`+strings.Repeat("x", 510)+`"}}`)))
		require.Len(t, []rune(got.Detail), 500)
		require.True(t, strings.HasSuffix(got.Detail, "…"))
	})
}

func TestClassify_BodyOnlySignals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		status     int
		body       string
		wantKind   codersdk.ChatErrorKind
		wantRetry  bool
		wantDetail string
	}{
		{"BedrockCredentialDeadline", 500, "create anthropic client: resolve AWS credentials: failed to refresh cached credentials, context deadline exceeded", codersdk.ChatErrorKindConfig, false, "context deadline exceeded"},
		{"OverloadedInBody", 500, "upstream provider is overloaded, please retry", codersdk.ChatErrorKindOverloaded, true, ""},
		{"AuthInBody", 500, "unauthorized: the security token included in the request is invalid", codersdk.ChatErrorKindAuth, false, ""},
		{"ConfigInBody", 500, "create bedrock client: invalid model identifier for this region", codersdk.ChatErrorKindConfig, false, ""},
		{"TimeoutInBody", 500, "upstream gateway timed out waiting for a response", codersdk.ChatErrorKindTimeout, true, ""},
		{"ProviderDisabledBodyOnly", 503, `provider_disabled: AI provider "anthropic" is disabled`, codersdk.ChatErrorKindProviderDisabled, false, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := chaterror.Classify(providerErr(
				fmt.Sprintf(`POST "https://bedrock-mantle.us-east-1.api.aws/anthropic/v1/messages": %d %s`, tt.status, http.StatusText(tt.status)),
				tt.status, nil, httpDump("text/plain", tt.body),
			))
			require.Equal(t, tt.wantKind, got.Kind)
			require.Equal(t, tt.wantRetry, got.Retryable)
			require.Equal(t, tt.status, got.StatusCode)
			if tt.wantDetail != "" {
				require.Contains(t, got.Detail, tt.wantDetail)
			}
		})
	}
}

func TestTerminalMessageAndPreClassified(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   chaterror.ClassifiedError
		raw  string
		want chaterror.ClassifiedError
	}{
		{"TimeoutAnthropic", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindTimeout, Provider: "anthropic", Retryable: true}, "x", chaterror.ClassifiedError{Message: "Anthropic is temporarily unavailable.", Kind: codersdk.ChatErrorKindTimeout, Provider: "anthropic", Retryable: true}},
		{"TimeoutOpenAI", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindTimeout, Provider: "openai", Retryable: true}, "x", chaterror.ClassifiedError{Message: "OpenAI is temporarily unavailable.", Kind: codersdk.ChatErrorKindTimeout, Provider: "openai", Retryable: true}},
		{"TimeoutUnknown", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindTimeout, Retryable: true}, "x", chaterror.ClassifiedError{Message: "The AI provider is temporarily unavailable.", Kind: codersdk.ChatErrorKindTimeout, Retryable: true}},
		{"TimeoutNonRetryable", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindTimeout}, "x", chaterror.ClassifiedError{Message: "The request timed out before it completed.", Kind: codersdk.ChatErrorKindTimeout}},
		{"StreamSilenceAnthropic", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindStreamSilenceTimeout, Provider: "anthropic", Retryable: true}, "x", chaterror.ClassifiedError{Message: "Anthropic did not send response data in time.", Kind: codersdk.ChatErrorKindStreamSilenceTimeout, Provider: "anthropic", Retryable: true}},
		{"StreamSilenceOpenAIWins", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindStreamSilenceTimeout, Provider: "openai", Retryable: true}, "context canceled", chaterror.ClassifiedError{Message: "OpenAI did not send response data in time.", Kind: codersdk.ChatErrorKindStreamSilenceTimeout, Provider: "openai", Retryable: true}},
		{"GenericFallback", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindGeneric}, "x", chaterror.ClassifiedError{Message: "The chat request failed unexpectedly.", Kind: codersdk.ChatErrorKindGeneric}},
		{"UsageLimitOpenAI", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindUsageLimit, Provider: "openai"}, "x", chaterror.ClassifiedError{Message: "OpenAI reports that the account's usage quota or credits are exhausted. Contact your Coder administrator to review billing for the provider account.", Kind: codersdk.ChatErrorKindUsageLimit, Provider: "openai"}},
		{"UsageLimitUnknown", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindUsageLimit}, "x", chaterror.ClassifiedError{Message: "The AI provider reports that the account's usage quota or credits are exhausted. Contact your Coder administrator to review billing for the provider account.", Kind: codersdk.ChatErrorKindUsageLimit}},
		{"MissingKey", chaterror.ClassifiedError{Kind: codersdk.ChatErrorKindMissingKey, Detail: "retry"}, "missing key", chaterror.ClassifiedError{Message: "This conversation was started with an API key that is no longer available. Send your message again to continue.", Detail: "retry", Kind: codersdk.ChatErrorKindMissingKey}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, chaterror.Classify(chaterror.WithClassification(xerrors.New(tt.raw), tt.in)))
		})
	}
}

func TestFormatDiagnosticDetail(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"Nil", nil, ""},
		{"CollapsesWhitespace", xerrors.New("stream response:\n\tconnection reset by peer"), "stream response: connection reset by peer"},
		{"RedactsURL", &url.Error{Op: "Post", URL: "https://u:p@gateway.internal/v1/chat?token=v#frag", Err: xerrors.New("unexpected EOF")}, `Post "https://gateway.internal/v1/chat": unexpected EOF`},
		{"RedactsWrappedURL", xerrors.Errorf("stream failed: %w", &url.Error{Op: "Get", URL: "https://key@gateway.internal/v1/chat?token=v", Err: xerrors.New("connection refused")}), `stream failed: Get "https://gateway.internal/v1/chat": connection refused`},
	} {
		require.Equal(t, tc.want, chaterror.FormatDiagnosticDetail(tc.err), tc.name)
	}
	long := chaterror.FormatDiagnosticDetail(xerrors.New(strings.Repeat("x", 510)))
	require.Len(t, []rune(long), 500)
	require.True(t, strings.HasSuffix(long, "…"))
}

func TestPayloads(t *testing.T) {
	t.Parallel()

	require.Nil(t, chaterror.TerminalErrorPayload(chaterror.ClassifiedError{}))
	require.Equal(t, &codersdk.ChatError{
		Message: "Azure OpenAI is rate limiting requests.", Detail: "azure openai received status 429 from upstream",
		Kind: codersdk.ChatErrorKindRateLimit, Provider: "azure", Retryable: true, StatusCode: 429,
	}, chaterror.TerminalErrorPayload(chaterror.Classify(xerrors.New("azure openai received status 429 from upstream"))))

	require.Equal(t, "Image exceeds 5 MB maximum.", chaterror.TerminalErrorPayload(chaterror.Classify(
		providerErr("", 400, nil, jsonDump(`{"error":{"message":"Image exceeds 5 MB maximum."}}`)),
	)).Detail)

	retry1 := chaterror.StreamRetryPayload(2, 3*time.Second, chaterror.Classify(xerrors.Errorf("anthropic stream closed before message_stop: %w", io.EOF)))
	require.Equal(t, "Anthropic stream closed unexpectedly before the response completed.", retry1.Error)
	require.Equal(t, codersdk.ChatErrorKindTimeout, retry1.Kind)
	require.Equal(t, "anthropic", retry1.Provider)

	now := time.Now()
	retry2 := chaterror.StreamRetryPayload(2, 3*time.Second, chaterror.ClassifiedError{
		Message: "OpenAI returned an unexpected error.", Kind: codersdk.ChatErrorKindGeneric, Provider: "openai", Retryable: true, StatusCode: 503,
	})
	require.Equal(t, 2, retry2.Attempt)
	require.Equal(t, int64(3000), retry2.DelayMs)
	require.Equal(t, "OpenAI returned an unexpected error.", retry2.Error)
	require.Equal(t, 503, retry2.StatusCode)
	require.WithinDuration(t, now.Add(3*time.Second), retry2.RetryingAt, time.Second)
}

func TestSignals(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		input string
		want  int
	}{
		{"received status 429 from upstream", 429},
		{"status code: 503", 503},
		{"http 502 bad gateway", 502},
		{"got 504 from upstream", 504},
		{"retrying 503 after 429", 503},
		{"HTTP 503 bad gateway", 503},
		{"dial tcp 10.0.0.1:503: connection refused", 0},
		{"proxy.internal:502 unreachable", 0},
		{"dial tcp 172.16.0.5:429: refused", 0},
		{"proxy at 10.0.0.1:500 returned 503", 503},
		{"stream error: stream ID 401; INTERNAL_ERROR; received from peer", 0},
		{"stream error: stream ID: 503; PROTOCOL_ERROR; received from peer", 0},
		{"stream error: stream ID 455; status 503 from upstream", 503},
		{"anthropic overloaded_error", 0},
		{"too many requests", 0},
		{"bad gateway", 0},
		{"service unavailable", 0},
		{"boom", 0},
	} {
		require.Equal(t, tc.want, chaterror.Classify(xerrors.New(tc.input)).StatusCode, tc.input)
	}

	for _, tc := range []struct{ input, want string }{
		{"openai-compat upstream error", "openai-compat"},
		{"openai compatible proxy", "openai-compat"},
		{"azure openai rate limited", "azure"},
		{"openai rate limited", "openai"},
		{"anthropic overloaded", "anthropic"},
		{"gemini timeout", "google"},
		{"vercel ai gateway 503", "vercel"},
		{"local provider error", ""},
	} {
		require.Equal(t, tc.want, chaterror.Classify(xerrors.New(tc.input)).Provider, tc.input)
	}
}
