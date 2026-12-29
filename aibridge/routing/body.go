package routing

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"io"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/xerrors"
)

// ErrUnsupportedContentEncoding is returned when a request body uses a
// Content-Encoding that AI Gateway cannot decode.
var ErrUnsupportedContentEncoding = xerrors.New("unsupported content encoding")

// DecodeRequestBody replaces r.Body with its decoded form when the request
// has a Content-Encoding, and removes the Content-Encoding header.
func DecodeRequestBody(r *http.Request) error {
	enc := contentEncoding(r.Header)
	if enc == "" {
		return nil
	}
	decoded, err := decodeBody(enc, r.Body)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(decoded))
	r.ContentLength = int64(len(decoded))
	r.Header.Del("Content-Encoding")
	r.Header.Del("Content-Length")
	return nil
}

// DecodePayload decodes a captured request without modifying the headers or
// wire bytes. Uncompressed requests reuse the caller's size-limited buffer and
// report decoded as false.
func DecodePayload(header http.Header, wire []byte) (payload []byte, decoded bool, err error) {
	enc := contentEncoding(header)
	if enc == "" {
		return wire, false, nil
	}
	payload, err = decodeBody(enc, bytes.NewReader(wire))
	if err != nil {
		return nil, false, err
	}
	return payload, true, nil
}

func contentEncoding(header http.Header) string {
	// Treat repeated header lines like comma-separated values.
	value := strings.Join(header.Values("Content-Encoding"), ",")
	enc := strings.ToLower(strings.TrimSpace(value))
	if enc == "identity" {
		return ""
	}
	return enc
}

func decodeBody(enc string, body io.Reader) ([]byte, error) {
	var dec io.Reader
	switch enc {
	case "zstd":
		zstdDec, err := zstd.NewReader(body,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxMemory(uint64(MaxRequestBodyBytes)),
		)
		if err != nil {
			return nil, xerrors.Errorf("decode %s request body: %w", enc, err)
		}
		defer zstdDec.Close()
		dec = zstdDec
	case "gzip":
		gzipDec, err := gzip.NewReader(body)
		if err != nil {
			return nil, xerrors.Errorf("decode %s request body: %w", enc, err)
		}
		defer gzipDec.Close()
		dec = gzipDec
	case "br":
		dec = brotli.NewReader(body)
	case "deflate":
		zlibDec, err := zlib.NewReader(body)
		if err != nil {
			return nil, xerrors.Errorf("decode %s request body: %w", enc, err)
		}
		defer zlibDec.Close()
		dec = zlibDec
	default:
		// Reject unknown or stacked encodings, including repeated header lines.
		return nil, ErrUnsupportedContentEncoding
	}

	decoded, err := io.ReadAll(io.LimitReader(dec, MaxRequestBodyBytes+1))
	if err != nil {
		return nil, xerrors.Errorf("decode %s request body: %w", enc, err)
	}
	if int64(len(decoded)) > MaxRequestBodyBytes {
		return nil, &http.MaxBytesError{Limit: MaxRequestBodyBytes}
	}
	return decoded, nil
}
