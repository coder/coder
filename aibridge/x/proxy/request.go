package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/headers"
	"github.com/coder/coder/v2/aibridge/routing"
	"github.com/coder/coder/v2/aibridge/x/proxy/replaybody"
)

// capturedRequest retains the original wire bytes until SetOutboundBody
// replaces the replayable outbound request body.
type capturedRequest struct {
	outbound *http.Request
	// body is nil after SetOutboundBody releases the captured wire bytes.
	body *replaybody.TeeBuffer
}

// captureRequest reads the size-limited body of r and rewinds it for forwarding
// with ctx. The caller must close the returned capture.
func captureRequest(ctx context.Context, r *http.Request) (*capturedRequest, error) {
	outbound, body := replaybody.NewRequest(r)
	// Closing the capture unblocks a stalled body read, so cancellation,
	// including inflight gate shutdown, releases the request.
	stop := context.AfterFunc(ctx, func() { _ = body.Close() })
	_, err := io.Copy(io.Discard, outbound.Body)
	stop()
	var replay io.ReadCloser
	if err == nil {
		replay, err = outbound.GetBody()
	}
	if err != nil {
		_ = body.Close()
		return nil, xerrors.Errorf("capture request body: %w", err)
	}
	_ = outbound.Body.Close()
	outbound.Body = replay
	return &capturedRequest{outbound: outbound.WithContext(ctx), body: body}, nil
}

// Close releases the capture without closing the server-owned request body.
func (cr *capturedRequest) Close() error {
	if cr.body == nil {
		return nil
	}
	return cr.body.Close()
}

// Decode returns the decoded request payload without modifying the captured
// wire bytes or headers. decoded reports whether the wire bytes were decoded.
// On error it returns a nil payload. It must be called before SetOutboundBody.
func (cr *capturedRequest) Decode() ([]byte, bool, error) {
	return routing.DecodePayload(cr.outbound.Header, cr.body.Bytes())
}

// SetOutboundBody replaces the outbound body with uncompressed bytes. It removes
// the Content-Encoding header and any client digests in headers or trailers.
// GetBody replays the replacement for key failover retries. The captured wire
// bytes are released because nothing replays them anymore.
func (cr *capturedRequest) SetOutboundBody(body []byte) {
	_ = cr.outbound.Body.Close()
	_ = cr.body.Close()
	cr.body = nil
	// replaybody.NewRequest shares the incoming request's headers and trailers.
	cr.outbound.Header = cr.outbound.Header.Clone()
	cr.outbound.Header.Del("Content-Encoding")
	headers.RemoveBodyDigests(cr.outbound.Header)
	if cr.outbound.Trailer != nil {
		cr.outbound.Trailer = cr.outbound.Trailer.Clone()
		headers.RemoveBodyDigests(cr.outbound.Trailer)
	}
	// An empty body stays http.NoBody, so it is not sent chunked.
	if len(body) == 0 {
		cr.outbound.Body = http.NoBody
		cr.outbound.GetBody = func() (io.ReadCloser, error) { return http.NoBody, nil }
		cr.outbound.ContentLength = 0
		return
	}
	cr.outbound.Body = io.NopCloser(bytes.NewReader(body))
	cr.outbound.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	// prepareForwardingHeaders drops the client's Content-Length header, so the
	// transport sends this length.
	cr.outbound.ContentLength = int64(len(body))
}
