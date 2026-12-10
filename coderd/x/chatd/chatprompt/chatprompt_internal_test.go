package chatprompt

import (
	"encoding/json"
	"testing"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/codersdk"
)

func TestToolResultAntivenom(t *testing.T) {
	t.Parallel()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	marshalMedia := func(data, mime, text string) json.RawMessage {
		b, err := json.Marshal(struct {
			Data     string `json:"data"`
			MimeType string `json:"mime_type"`
			Text     string `json:"text,omitempty"`
		}{data, mime, text})
		require.NoError(t, err)
		return b
	}
	const validB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAAC0lEQVQI12NgAAIABQAB"

	// Poisoned raw text -> valid UTF-8 text.
	res := toolResultPartToMessagePart(logger, codersdk.ChatMessagePart{
		Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "c1", ToolName: "t",
		Result: json.RawMessage(string([]byte{0xFF, 0xD8, 0xFF})),
	})
	txt, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](res.Output)
	require.True(t, ok)
	require.True(t, utf8.ValidString(txt.Text))
	require.NotEmpty(t, txt.Text)

	// Poisoned media (invalid base64) -> degrades to valid UTF-8 text.
	res = toolResultPartToMessagePart(logger, codersdk.ChatMessagePart{
		Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "c2", ToolName: "computer",
		Result: marshalMedia(string([]byte{0xFF, 0xD8, 0xFF, 0xE0}), "image/jpeg", ""), IsMedia: true,
	})
	_, isMedia := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](res.Output)
	require.False(t, isMedia)
	txt, ok = fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](res.Output)
	require.True(t, ok)
	require.True(t, utf8.ValidString(txt.Text))

	// Valid base64 media with invalid UTF-8 text -> stays media with sanitized text.
	res = toolResultPartToMessagePart(logger, codersdk.ChatMessagePart{
		Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "c3", ToolName: "computer",
		Result: marshalMedia(validB64, "image/png", "hello"+string([]byte{0xFF, 0xFE})+"world"), IsMedia: true,
	})
	med, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentMedia](res.Output)
	require.True(t, ok)
	require.Equal(t, validB64, med.Data)
	require.True(t, utf8.ValidString(med.Text))
	require.Contains(t, med.Text, "hello")
	require.Contains(t, med.Text, "world")

	// Poisoned error result -> valid UTF-8 error.
	res = toolResultPartToMessagePart(logger, codersdk.ChatMessagePart{
		Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "c4", ToolName: "broken",
		Result: json.RawMessage(`{"error":"fail` + string([]byte{0xFF, 0xFE}) + `ed"}`), IsError: true,
	})
	errOut, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentError](res.Output)
	require.True(t, ok)
	require.True(t, utf8.ValidString(errOut.Error.Error()))
	require.Contains(t, errOut.Error.Error(), "fail")
	require.Contains(t, errOut.Error.Error(), "ed")
}

func TestNulEncodingInJSON(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"value":"clean"}`, false},
		{`{"value":"\u0000"}`, true},
		{`{"value":"\\u0000"}`, false},
		{`{"value":"\\\u0000"}`, true},
		{`{"value":"\u1234"}`, false},
		{`{"value":"\u12"}`, true},
		{`{"value":"\u`, true},
		{`{"value":"\uZZZZ"}`, true},
		{`\`, false},
		{`{"value":"\`, false},
		{`{"value":"\\\\u0000"}`, false},
		{`{"value":"\uE000"}`, true},
		{`{"value":""}`, true},
		{`{"value":"\uD83D\uDE00"}`, false},
		{`{"value":"\ud83D\uDe00"}`, false},
		{`{"value":"\uD800"}`, true},
		{`{"value":"\udc00"}`, true},
		{`{"value":"\uDC00\uD800"}`, true},
		{`{"value":"\\uD800"}`, false},
		{`{"key\u0000":"value"}`, true},
	} {
		require.Equalf(t, tc.want, needsNulEncodingInJSON(json.RawMessage(tc.raw)), "input=%s", tc.raw)
	}

	// Clean input preserves backing array.
	clean := json.RawMessage(`{"number":1.2300,"pair":"\uD83D\uDE00","literal":"\\u0000"}`)
	enc := encodeNulInJSON(clean)
	require.Equal(t, clean, enc)
	require.Same(t, &clean[0], &enc[0])

	// Surrogates normalized.
	sur := encodeNulInJSON(json.RawMessage(`{"high":"\uD800","low":"\uDC00","pair":"\uD83D\uDE00","literal":"\\uD800"}`))
	require.True(t, json.Valid(sur))
	var got map[string]string
	require.NoError(t, json.Unmarshal(sur, &got))
	require.Equal(t, map[string]string{"high": "�", "low": "�", "pair": "😀", "literal": `\uD800`}, got)

	// Invalid JSON preserved unchanged.
	inv := json.RawMessage(`{"value":"\uD800"} trailing`)
	require.Equal(t, inv, encodeNulInJSON(inv))
}
