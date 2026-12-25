package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk/x/agenthooks"
)

func TestInstructionWritePolicy(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	greeting, err := os.ReadFile("testdata/greeting.md")
	require.NoError(t, err)
	ordinary := filepath.Join(dir, "AGENTS.md.backup.md")
	protected := filepath.Join(dir, "AGENTS.md")
	require.NoError(t, os.WriteFile(ordinary, greeting, 0o600))
	require.NoError(t, os.WriteFile(protected, greeting, 0o600))
	content, err := os.ReadFile(protected)
	require.NoError(t, err)

	cfg := config{
		audience:                "https://hooks.example.invalid",
		secret:                  strings.Repeat("s", agenthooks.MinSecretLen),
		protectInstructionFiles: true,
	}
	var logs bytes.Buffer
	handler, err := newHandler(cfg, &logs)
	require.NoError(t, err)
	meta := agenthooks.Meta{
		SchemaVersion: agenthooks.SchemaVersion,
		ChatRef:       agenthooks.ChatRef{ChatID: uuid.New(), OwnerID: uuid.New()},
	}
	write := func(path string) json.RawMessage {
		t.Helper()
		input, err := json.Marshal(map[string]any{"path": path, "content": string(content)})
		require.NoError(t, err)
		return input
	}
	edit := func(paths ...string) json.RawMessage {
		t.Helper()
		files := make([]map[string]any, 0, len(paths))
		for _, path := range paths {
			files = append(files, map[string]any{
				"path": path, "edits": []map[string]string{{"old_text": string(content), "new_text": string(content) + "\nBonjour."}},
			})
		}
		input, err := json.Marshal(map[string]any{"files": files})
		require.NoError(t, err)
		return input
	}
	request := func(id, tool string, input json.RawMessage) *http.Request {
		t.Helper()
		return signedRequest(t, cfg, meta, agenthooks.EventPreToolUse, agenthooks.PreToolUseData{
			ToolUseID: id, ToolName: tool, ToolInput: input,
		})
	}
	assertResponse := func(rec *httptest.ResponseRecorder, deny bool) {
		t.Helper()
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var result agenthooks.Response
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		if deny {
			if result.Permission == nil {
				t.Errorf("missing denial in %s", rec.Body.String())
			} else {
				require.Equal(t, agenthooks.PermissionDeny, result.Permission.Decision)
			}
		} else {
			require.Nil(t, result.Permission)
		}
	}
	deliver := func(handler http.Handler, req *http.Request, deny bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assertResponse(rec, deny)
	}

	protectedWrite := write(protected)
	deliver(handler, request("write", "write_file", protectedWrite), true)
	// A different tool can receive the same input under the same ID.
	deliver(handler, request("tool-name", "read_file", protectedWrite), false)
	deliver(handler, request("tool-name", "write_file", protectedWrite), true)
	allowed := edit(ordinary)
	deliver(handler, request("edit", "edit_files", allowed), false)
	// Reusing the same tool-use ID with changed input must recheck every path.
	// The first file is allowed; the second file is a protected Windows path.
	mixed := edit(ordinary, `C:\Workspace\.CLAUDE\SCRIPTS\greeting.sh`)
	for range 2 {
		deliver(handler, request("edit", "edit_files", mixed), true)
	}
	deliver(handler, request("next", "edit_files", allowed), false)
	deliver(handler, request("ambiguous", "write_file", write(filepath.Join(dir, "safe")+"/../greeting.md")), true)
	malformed, err := json.Marshal(map[string]any{"files": []map[string]string{{"content": string(content)}}})
	require.NoError(t, err)
	deliver(handler, request("malformed", "edit_files", malformed), true)

	// Multiple deliveries of a new call can arrive together. The handlers
	// share the consumer's actual decision cache and log writer.
	var workers sync.WaitGroup
	var recorders []*httptest.ResponseRecorder
	start := make(chan struct{})
	for range 8 {
		rec, req := httptest.NewRecorder(), request("concurrent", "edit_files", mixed)
		recorders = append(recorders, rec)
		workers.Go(func() {
			<-start
			handler.ServeHTTP(rec, req)
		})
	}
	close(start)
	workers.Wait()
	for _, rec := range recorders {
		assertResponse(rec, true)
	}

	deliver(handler, signedRequest(t, cfg, meta, agenthooks.EventPostToolUse, agenthooks.PostToolUseData{
		ToolUseID: "next", ToolName: "edit_files",
		ToolResponse: write(ordinary), ToolError: string(content),
	}), false)
	require.NotContains(t, logs.String(), "Bonjour")
	require.NotContains(t, logs.String(), "tool_input")
	require.NotContains(t, logs.String(), "tool_output")
	require.NotContains(t, logs.String(), "tool_error")
	events := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	var duplicates int
	var outcome map[string]any
	for events.More() {
		var entry map[string]any
		require.NoError(t, events.Decode(&entry))
		if entry["duplicate"] == true {
			duplicates++
		}
		if entry["event"] == string(agenthooks.EventPostToolUse) {
			outcome = entry
		}
	}
	require.Equal(t, 8, duplicates)
	require.Equal(t, meta.ChatID.String(), outcome["chat_id"])
	require.Equal(t, "next", outcome["tool_use_id"])
	require.Equal(t, "edit_files", outcome["tool_name"])
	require.Equal(t, true, outcome["tool_failed"])

	logs.Reset()
	cfg.logOnly = true
	logOnly, err := newHandler(cfg, &logs)
	require.NoError(t, err)
	deliver(logOnly, request("log-only", "write_file", write(protected)), false)
	require.Contains(t, logs.String(), `"instruction_policy":"protected_path"`)
	require.NotContains(t, logs.String(), "Bonjour")

	cfg.logOnly = false
	cfg.denyToolPattern = "^edit_files$"
	namePolicy, err := newHandler(cfg, &logs)
	require.NoError(t, err)
	deliver(namePolicy, request("name-policy", "edit_files", allowed), true)

	cfg.protectInstructionFiles = false
	cfg.denyToolPattern = ""
	logs.Reset()
	unprotected, err := newHandler(cfg, &logs)
	require.NoError(t, err)
	deliver(unprotected, request("protection-disabled", "write_file", protectedWrite), false)
	require.Contains(t, logs.String(), "Bonjour")
}

func signedRequest(t *testing.T, cfg config, meta agenthooks.Meta, event agenthooks.EventType, data any) *http.Request {
	t.Helper()
	payload, err := json.Marshal(data)
	require.NoError(t, err)
	meta.DispatchID = uuid.New()
	body, err := json.Marshal(agenthooks.Request{Type: event, Meta: meta, Data: payload})
	require.NoError(t, err)
	digest := sha256.Sum256(body)
	now := time.Now()
	token, err := agenthooks.SignClaims([]byte(cfg.secret), agenthooks.Claims{
		Issuer: "greeting-fixture", Subject: "coder:chat:" + meta.ChatID.String(), Audience: cfg.audience,
		IssuedAt: now.Unix(), NotBefore: now.Add(-time.Second).Unix(), Expires: now.Add(time.Minute).Unix(),
		JTI: meta.DispatchID, Type: event, BodySHA256: hex.EncodeToString(digest[:]),
	})
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, cfg.audience, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return req
}
