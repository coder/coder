package cachecompress

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/testutil"
)

func TestCompressorEncodings(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		path              string
		expectedEncoding  string
		acceptedEncodings []string
	}{
		{
			name:              "no expected encodings due to no accepted encodings",
			path:              "/file.html",
			acceptedEncodings: nil,
			expectedEncoding:  "",
		},
		{
			name:              "gzip is only encoding",
			path:              "/file.html",
			acceptedEncodings: []string{"gzip"},
			expectedEncoding:  "gzip",
		},
		{
			name:              "gzip is preferred over deflate",
			path:              "/file.html",
			acceptedEncodings: []string{"gzip", "deflate"},
			expectedEncoding:  "gzip",
		},
		{
			name:              "deflate is used",
			path:              "/file.html",
			acceptedEncodings: []string{"deflate"},
			expectedEncoding:  "deflate",
		},
		{
			name:              "nop is preferred",
			path:              "/file.html",
			acceptedEncodings: []string{"nop, gzip, deflate"},
			expectedEncoding:  "nop",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logger := testutil.Logger(t)
			tempDir := t.TempDir()
			cacheDir := filepath.Join(tempDir, "cache")
			err := os.MkdirAll(cacheDir, 0o700)
			require.NoError(t, err)
			srcDir := filepath.Join(tempDir, "src")
			err = os.MkdirAll(srcDir, 0o700)
			require.NoError(t, err)
			err = os.WriteFile(filepath.Join(srcDir, "file.html"), []byte("textstring"), 0o600)
			require.NoError(t, err)

			compressor := NewCompressor(logger, 5, cacheDir, http.FS(os.DirFS(srcDir)))
			logger.Debug(context.Background(), "started compressor")

			compressor.SetEncoder("nop", func(w io.Writer, _ int) io.WriteCloser {
				return nopEncoder{w}
			})

			ts := httptest.NewServer(compressor)
			defer ts.Close()
			ctx := context.Background()
			header, respString := testRequestWithAcceptedEncodings(ctx, t, ts, "GET", tc.path, tc.acceptedEncodings...)
			if respString != "textstring" {
				t.Errorf("response text doesn't match; expected:%q, got:%q", "textstring", respString)
			}
			if got := header.Get("Content-Encoding"); got != tc.expectedEncoding {
				t.Errorf("expected encoding %q but got %q", tc.expectedEncoding, got)
			}
		})
	}
}

func testRequestWithAcceptedEncodings(ctx context.Context, t *testing.T, ts *httptest.Server, method, path string, encodings ...string) (http.Header, string) {
	req, err := http.NewRequestWithContext(ctx, method, ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
		return nil, ""
	}
	if len(encodings) > 0 {
		encodingsString := strings.Join(encodings, ",")
		req.Header.Set("Accept-Encoding", encodingsString)
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true // prevent automatically setting gzip

	resp, err := (&http.Client{Transport: transport}).Do(req)
	require.NoError(t, err)

	respBody := decodeResponseBody(t, resp)
	defer resp.Body.Close()

	return resp.Header, respBody
}

func decodeResponseBody(t *testing.T, resp *http.Response) string {
	var reader io.ReadCloser
	t.Logf("encoding: '%s'", resp.Header.Get("Content-Encoding"))
	rawBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	t.Logf("raw body: %x", rawBody)
	switch resp.Header.Get("Content-Encoding") {
	case "gzip":
		var err error
		reader, err = gzip.NewReader(bytes.NewReader(rawBody))
		require.NoError(t, err)
	case "deflate":
		reader = flate.NewReader(bytes.NewReader(rawBody))
	default:
		return string(rawBody)
	}
	respBody, err := io.ReadAll(reader)
	require.NoError(t, err, "failed to read response body: %T %+v", err, err)
	err = reader.Close()
	require.NoError(t, err)

	return string(respBody)
}

type nopEncoder struct {
	io.Writer
}

func (nopEncoder) Close() error { return nil }

func TestCompressorCreatesEncodersOnFirstUse(t *testing.T) {
	t.Parallel()

	logger := testutil.Logger(t)
	tempDir := t.TempDir()
	cacheDir := filepath.Join(tempDir, "cache")
	srcDir := filepath.Join(tempDir, "src")
	require.NoError(t, os.MkdirAll(srcDir, 0o700))
	files := []string{"a.html", "b.html"}
	for _, name := range files {
		require.NoError(t, os.WriteFile(filepath.Join(srcDir, name), []byte("contents of "+name), 0o600))
	}

	var created atomic.Int32
	compressor := NewCompressor(logger, 5, cacheDir, http.FS(os.DirFS(srcDir)))
	compressor.SetEncoder("gzip", func(w io.Writer, level int) io.WriteCloser {
		created.Add(1)
		return encoderGzip(w, level)
	})
	require.Zero(t, created.Load(), "registering an encoder must not construct one")

	// Compress the files one at a time so the second file can reuse the
	// pooled encoder from the first, which must be reset to the new output.
	for _, name := range files {
		ctx := testutil.Context(t, testutil.WaitShort)
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+name, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		respRec := httptest.NewRecorder()
		compressor.ServeHTTP(respRec, req)
		resp := respRec.Result()

		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "gzip", resp.Header.Get("Content-Encoding"))
		require.Equal(t, "contents of "+name, decodeResponseBody(t, resp))
		require.NoError(t, resp.Body.Close())
	}
	require.Positive(t, created.Load())
}

func TestCompressorPresetHeaders(t *testing.T) {
	t.Parallel()

	logger := testutil.Logger(t)
	tempDir := t.TempDir()
	cacheDir := filepath.Join(tempDir, "cache")
	err := os.MkdirAll(cacheDir, 0o700)
	require.NoError(t, err)
	srcDir := filepath.Join(tempDir, "src")
	err = os.MkdirAll(srcDir, 0o700)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(srcDir, "file.html"), []byte("textstring"), 0o600)
	require.NoError(t, err)

	compressor := NewCompressor(logger, 5, cacheDir, http.FS(os.DirFS(srcDir)))

	for range 2 {
		ctx := testutil.Context(t, testutil.WaitShort)
		req := httptest.NewRequestWithContext(ctx, "GET", "/file.html", nil)
		req.Header.Set("Accept-Encoding", "gzip")

		respRec := httptest.NewRecorder()
		respRec.Header().Set("X-Original-Content-Length", "10")
		respRec.Header().Set("ETag", `"abc123"`)

		compressor.ServeHTTP(respRec, req)
		resp := respRec.Result()

		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, []string{"10"}, resp.Header.Values("X-Original-Content-Length"))
		require.Equal(t, []string{`"abc123"`}, resp.Header.Values("ETag"))
		require.NoError(t, resp.Body.Close())
	}
}

// nolint: tparallel // we want to assert the state of the cache, so run synchronously
func TestCompressorHeadings(t *testing.T) {
	t.Parallel()
	logger := testutil.Logger(t)
	tempDir := t.TempDir()
	cacheDir := filepath.Join(tempDir, "cache")
	err := os.MkdirAll(cacheDir, 0o700)
	require.NoError(t, err)
	srcDir := filepath.Join(tempDir, "src")
	err = os.MkdirAll(srcDir, 0o700)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(srcDir, "file.html"), []byte("textstring"), 0o600)
	require.NoError(t, err)

	compressor := NewCompressor(logger, 5, cacheDir, http.FS(os.DirFS(srcDir)))

	ts := httptest.NewServer(compressor)
	defer ts.Close()

	tests := []struct {
		name string
		path string
	}{
		{
			name: "exists",
			path: "/file.html",
		},
		{
			name: "not found",
			path: "/missing.html",
		},
		{
			name: "not found directory",
			path: "/a_directory/",
		},
	}

	// nolint: paralleltest // we want to assert the state of the cache, so run synchronously
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testutil.Context(t, testutil.WaitShort)
			req := httptest.NewRequestWithContext(ctx, "GET", tc.path, nil)

			// request directly from http.FileServer as our baseline response
			respROrig := httptest.NewRecorder()
			http.FileServer(http.Dir(srcDir)).ServeHTTP(respROrig, req)
			respOrig := respROrig.Result()

			req.Header.Add("Accept-Encoding", "gzip")
			// serve twice so that we go thru cache hit and cache miss code
			for range 2 {
				respRec := httptest.NewRecorder()
				compressor.ServeHTTP(respRec, req)
				respComp := respRec.Result()

				require.Equal(t, respOrig.StatusCode, respComp.StatusCode)
				for key, values := range respOrig.Header {
					if key == "Content-Length" {
						continue // we don't get length on compressed responses
					}
					require.Equal(t, values, respComp.Header[key])
				}
			}
		})
	}
	// only the cache hit should leave a file around
	files, err := os.ReadDir(srcDir)
	require.NoError(t, err)
	require.Len(t, files, 1)
}

type writeHeaderCounter struct {
	*httptest.ResponseRecorder
	writeHeaderCalls int
}

func (w *writeHeaderCounter) WriteHeader(code int) {
	w.writeHeaderCalls++
	w.ResponseRecorder.WriteHeader(code)
}

func (w *writeHeaderCounter) Write(b []byte) (int, error) {
	if w.writeHeaderCalls == 0 {
		w.writeHeaderCalls++
	}
	return w.ResponseRecorder.Write(b)
}

func TestCompressorMissingCacheFile(t *testing.T) {
	t.Parallel()

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	tempDir := t.TempDir()
	cacheDir := filepath.Join(tempDir, "cache")
	err := os.MkdirAll(cacheDir, 0o700)
	require.NoError(t, err)
	srcDir := filepath.Join(tempDir, "src")
	err = os.MkdirAll(srcDir, 0o700)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(srcDir, "file.html"), []byte("textstring"), 0o600)
	require.NoError(t, err)

	compressor := NewCompressor(logger, 5, cacheDir, http.FS(os.DirFS(srcDir)))

	ctx := testutil.Context(t, testutil.WaitShort)
	req := httptest.NewRequestWithContext(ctx, "GET", "/file.html", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	first := httptest.NewRecorder()
	compressor.ServeHTTP(first, req)
	require.Equal(t, http.StatusOK, first.Code)
	require.Equal(t, "gzip", first.Header().Get("Content-Encoding"))

	cachePath := getCacheKey("gzip", req).filePath(cacheDir)
	require.NoError(t, os.Remove(cachePath))

	rec := &writeHeaderCounter{ResponseRecorder: httptest.NewRecorder()}
	compressor.ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()

	require.Equal(t, 1, rec.writeHeaderCalls)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Empty(t, rec.Header().Get("Content-Encoding"))
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "textstring", string(body))
}
