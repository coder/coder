// Package extractors derives recording facts from the bytes proxy mode
// forwards. Requests are rewritten only to ask upstream for facts it omits by
// default.
package extractors

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/recorder"
)

// Extractor provides a way to extract facts from a request and response body.
// It is request-scoped. Each method runs at most once, in declaration order.
// Methods only parse the bytes they are given and do no I/O, so they do not
// observe ctx cancellation. ctx carries the request's log fields.
type Extractor interface {
	// ExtractRequest adds Model and CorrelatingToolCallID to the start record.
	ExtractRequest(ctx context.Context, reqBody []byte, start *recorder.InterceptionRecord) error
	// RewriteRequest returns the request body to forward upstream. reqBody
	// must not be modified. On error, the caller forwards reqBody.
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
