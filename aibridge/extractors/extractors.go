// Package extractors derives recording facts from the bytes proxy mode
// forwards. Requests are rewritten only to ask upstream for facts it omits by
// default.
package extractors

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/recorder"
)

// openAIStreamDone marks the end of an OpenAI-compatible SSE stream.
const openAIStreamDone = "[DONE]"

// Extractor provides a way to extract facts from a request and response body.
// It is request-scoped. Each method runs at most once, in declaration order.
// Methods only parse the bytes they are given and do no I/O, so they do not
// observe ctx cancellation. ctx carries the request's log fields.
type Extractor interface {
	// ExtractRequest adds Model and CorrelatingToolCallID to the start record.
	ExtractRequest(ctx context.Context, reqBody []byte, start *recorder.InterceptionRecord) error
	// RewriteRequest returns a rewritten request body, or nil when no
	// rewrite is needed. It must not modify reqBody. On error, the caller
	// forwards reqBody unchanged.
	RewriteRequest(reqBody []byte) ([]byte, error)
	// ExtractResponse returns the recording facts of the final upstream
	// response. body is the completed capture, partial if capture failed, and
	// nil if no response was received, which yields an empty result. On error,
	// the result still holds every fact that could be recovered.
	ExtractResponse(ctx context.Context, statusCode int, header http.Header, body []byte) (ResponseResult, error)
}

// ResponseResult holds the facts extracted from a response. The caller stamps
// records with the interception ID and creation time.
type ResponseResult struct {
	// Prompt is nil when the request had no prompt or the response has no
	// message ID.
	Prompt   *recorder.PromptUsageRecord
	Tokens   []recorder.TokenUsageRecord
	Tools    []recorder.ToolUsageRecord
	Thoughts []recorder.ModelThoughtRecord

	// ResponseError is a failure reported by the upstream response.
	// Extraction failures are returned separately by ExtractResponse.
	ResponseError error
}

// extraTokenType maps a recorder ExtraTokenTypes key to the JSON path it is
// read from inside a usage object.
type extraTokenType struct {
	key  string
	path string
}

// decodeOpenAIHTTPError decodes the HTTP error envelope shared by OpenAI's
// Chat Completions and Responses APIs. Without an error message, it returns
// nil to leave classification to the response status and raw body.
func decodeOpenAIHTTPError(statusCode int, body []byte) error {
	var envelope intercept.ResponseError
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.ErrorObject == nil || envelope.ErrorObject.Message == "" {
		return nil
	}
	envelope.StatusCode = statusCode
	return &envelope
}

// excludeOpenAICacheTokens removes cache reads and writes from the total
// input count because they are priced separately.
func excludeOpenAICacheTokens(record *recorder.TokenUsageRecord) {
	record.Input = max(0, record.Input-record.CacheReadInputTokens-record.CacheWriteInputTokens)
}

// openAIFunctionArgs returns valid JSON as json.RawMessage so the recorder
// does not double-encode it. Invalid JSON falls back to a string and empty
// arguments to nil.
func openAIFunctionArgs(input string) recorder.ToolArgs {
	if strings.TrimSpace(input) == "" {
		return nil
	}
	if json.Valid([]byte(input)) {
		// Unlike decoding into any, which the interceptor does, the RawMessage
		// keeps the key order and number precision from the response.
		return json.RawMessage(input)
	}
	return input
}

// streamingFromContentType reports whether the response content type declares
// a streamed (SSE) or blocking (JSON) response. It returns an error when the
// content type is missing, malformed, or unsupported.
func streamingFromContentType(header http.Header) (streaming bool, err error) {
	contentType := header.Get("Content-Type")
	if contentType == "" {
		return false, xerrors.New("missing response content type")
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false, xerrors.Errorf("parse response content type %q: %w", contentType, err)
	}
	switch {
	case mediaType == "text/event-stream":
		return true, nil
	case mediaType == "application/json", strings.HasSuffix(mediaType, "+json"):
		return false, nil
	default:
		return false, xerrors.Errorf("unsupported response content type %q", contentType)
	}
}

// stringField reads an optional string field, empty when absent.
func stringField(parent gjson.Result, path string) (string, error) {
	field := parent.Get(path)
	if field.Type != gjson.Null && field.Type != gjson.String {
		return "", xerrors.Errorf("unexpected %s type: %s", path, field.Type)
	}
	return field.Str, nil
}

// missingToolIdentity reports an empty tool call id or name.
func missingToolIdentity(id string, name string) error {
	var err error
	if id == "" {
		err = xerrors.New("missing tool call id")
	}
	if name == "" {
		err = errors.Join(err, xerrors.New("missing tool call name"))
	}
	return err
}

// updateExtraTokenTypes applies each reported extra token counter as a total,
// including zero. Omitted, null, or invalid counters retain their previous
// values.
func updateExtraTokenTypes(record *recorder.TokenUsageRecord, usage gjson.Result, specs []extraTokenType) error {
	var usageErr error
	for _, extra := range specs {
		if usage.Get(extra.path).Type == gjson.Null {
			continue
		}
		count, err := intField(usage, extra.path, 0)
		if err != nil {
			usageErr = errors.Join(usageErr, err)
			continue
		}
		if record.ExtraTokenTypes == nil {
			record.ExtraTokenTypes = make(map[string]int64)
		}
		record.ExtraTokenTypes[extra.key] = count
	}
	return usageErr
}

// intField retains the previous value if the field is absent or invalid.
func intField(parent gjson.Result, path string, previous int64) (int64, error) {
	field := parent.Get(path)
	if field.Type == gjson.Null {
		return previous, nil
	}
	if field.Type != gjson.Number {
		return previous, xerrors.Errorf("unexpected %s type: %s", path, field.Type)
	}
	value, err := strconv.ParseInt(field.Raw, 10, 64)
	if err != nil {
		return previous, xerrors.Errorf("invalid integer in %s", path)
	}
	return value, nil
}
