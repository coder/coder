// Package chatcontent encodes persisted chat messages independently of model clients.
package chatcontent

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
)

const (
	// ContentVersionV1 stores content as []codersdk.ChatMessagePart
	// JSON for all roles.
	ContentVersionV1 int16 = 1

	// CurrentContentVersion is the version used for new inserts.
	CurrentContentVersion = ContentVersionV1
)

// ParseContent decodes persisted chat message content blocks into
// SDK parts. Only version 1 content is supported.
func ParseContent(msg database.ChatMessage) ([]codersdk.ChatMessagePart, error) {
	if !msg.Content.Valid || len(msg.Content.RawMessage) == 0 {
		return nil, nil
	}

	role := codersdk.ChatMessageRole(msg.Role)

	switch msg.ContentVersion {
	case ContentVersionV1:
		return parseContentV1(role, msg.Content)
	default:
		return nil, xerrors.Errorf("unsupported content version %d", msg.ContentVersion)
	}
}

// parseContentV1 handles content version 1. Content is a JSON
// array of ChatMessagePart structs.
func parseContentV1(role codersdk.ChatMessageRole, raw pqtype.NullRawMessage) ([]codersdk.ChatMessagePart, error) {
	var parts []codersdk.ChatMessagePart
	if err := json.Unmarshal(raw.RawMessage, &parts); err != nil {
		return nil, xerrors.Errorf("parse %s content: %w", role, err)
	}
	decodeNulInParts(parts)
	return parts, nil
}

// MarshalParts encodes SDK chat message parts for persistence.
// NUL characters in free-form and opaque fields are encoded as PUA
// sentinel pairs (U+E000 U+E001) so PostgreSQL jsonb can store them.
// Structured fields such as identifiers, paths, and media types reject
// NUL because their downstream representations cannot consume it.
func MarshalParts(parts []codersdk.ChatMessagePart) (pqtype.NullRawMessage, error) {
	if len(parts) == 0 {
		return pqtype.NullRawMessage{}, nil
	}
	encoded, err := encodeNulInParts(parts)
	if err != nil {
		return pqtype.NullRawMessage{}, xerrors.Errorf("validate chat message parts: %w", err)
	}
	data, err := json.Marshal(encoded)
	if err != nil {
		return pqtype.NullRawMessage{}, xerrors.Errorf("marshal chat message parts: %w", err)
	}
	return pqtype.NullRawMessage{RawMessage: data, Valid: true}, nil
}

// encodeNulInString replaces NUL (U+0000) characters in s with
// the sentinel pair U+E000 U+E001, and doubles any pre-existing
// U+E000 to U+E000 U+E000 so the encoding is reversible.
// Operates on Unicode code points, not JSON escape sequences,
// making it safe through jsonb round-trips (jsonb stores parsed
// characters, not original escape text).
func encodeNulInString(s string) string {
	if !strings.ContainsRune(s, 0) && !strings.ContainsRune(s, '\uE000') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\uE000':
			_, _ = b.WriteRune('\uE000')
			_, _ = b.WriteRune('\uE000')
		case 0:
			_, _ = b.WriteRune('\uE000')
			_, _ = b.WriteRune('\uE001')
		default:
			_, _ = b.WriteRune(r)
		}
	}
	return b.String()
}

// decodeNulInString reverses encodeNulInString: U+E000 U+E000
// becomes U+E000, and U+E000 U+E001 becomes NUL.
func decodeNulInString(s string) string {
	if !strings.ContainsRune(s, '\uE000') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		if runes[i] == '\uE000' && i+1 < len(runes) {
			switch runes[i+1] {
			case '\uE000':
				_, _ = b.WriteRune('\uE000')
				i++
			case '\uE001':
				_, _ = b.WriteRune(0)
				i++
			default:
				// Unpaired sentinel, preserve as-is.
				_, _ = b.WriteRune(runes[i])
			}
		} else {
			_, _ = b.WriteRune(runes[i])
		}
	}
	return b.String()
}

// encodeNulInValue recursively walks a JSON value (as produced
// by json.Unmarshal with UseNumber) and applies
// encodeNulInString to every string, including map keys.
func encodeNulInValue(v any) any {
	switch val := v.(type) {
	case string:
		return encodeNulInString(val)
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, elem := range val {
			out[encodeNulInString(k)] = encodeNulInValue(elem)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = encodeNulInValue(elem)
		}
		return out
	default:
		return v // numbers, bools, nil
	}
}

// decodeNulInValue recursively walks a JSON value and applies
// decodeNulInString to every string, including map keys.
func decodeNulInValue(v any) any {
	switch val := v.(type) {
	case string:
		return decodeNulInString(val)
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, elem := range val {
			out[decodeNulInString(k)] = decodeNulInValue(elem)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = decodeNulInValue(elem)
		}
		return out
	default:
		return v
	}
}

// encodeNulInJSON walks all string values (and keys) inside a
// json.RawMessage and applies encodeNulInString. It also normalizes
// unpaired UTF-16 surrogate escapes, which PostgreSQL jsonb rejects.
// Returns the original unchanged when no transformation is needed or
// when parsing fails.
func encodeNulInJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || !needsNulEncodingInJSON(raw) || !json.Valid(raw) {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	result, err := json.Marshal(encodeNulInValue(v))
	if err != nil {
		return raw
	}
	return result
}

// needsNulEncodingInJSON reports whether valid JSON contains a string
// value or object key that encodeNulInJSON must transform. It only
// detects candidates; encoding/json owns parsing and normalization.
func needsNulEncodingInJSON(raw json.RawMessage) bool {
	// encoding/json emits U+E000 literally, while json.RawMessage may
	// contain either the literal UTF-8 bytes or a Unicode escape.
	if bytes.Contains(raw, []byte{0xEE, 0x80, 0x80}) {
		return true
	}

	inString := false
	for i := 0; i < len(raw); {
		switch raw[i] {
		case '"':
			inString = !inString
			i++
		case '\\':
			if !inString || i+1 >= len(raw) {
				i++
				continue
			}
			if raw[i+1] != 'u' {
				i += 2
				continue
			}
			value, ok := parseJSONHexEscape(raw[i+2:])
			if !ok {
				return true
			}
			switch {
			case value == 0 || value == 0xE000:
				return true
			case 0xD800 <= value && value <= 0xDBFF:
				if i+12 <= len(raw) && raw[i+6] == '\\' && raw[i+7] == 'u' {
					low, lowOK := parseJSONHexEscape(raw[i+8:])
					if lowOK && 0xDC00 <= low && low <= 0xDFFF {
						i += 12
						continue
					}
				}
				return true
			case 0xDC00 <= value && value <= 0xDFFF:
				return true
			default:
				i += 6
			}
		default:
			i++
		}
	}
	return false
}

func parseJSONHexEscape(raw []byte) (uint16, bool) {
	if len(raw) < 4 {
		return 0, false
	}
	var value uint16
	for _, c := range raw[:4] {
		value <<= 4
		switch {
		case '0' <= c && c <= '9':
			value |= uint16(c - '0')
		case 'a' <= c && c <= 'f':
			value |= uint16(c-'a') + 10
		case 'A' <= c && c <= 'F':
			value |= uint16(c-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

// decodeNulInJSON walks all string values (and keys) inside a
// json.RawMessage and applies decodeNulInString.
func decodeNulInJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	// U+E000 encoded as UTF-8 is 0xEE 0x80 0x80.
	if !bytes.Contains(raw, []byte{0xEE, 0x80, 0x80}) {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	result, err := json.Marshal(decodeNulInValue(v))
	if err != nil {
		return raw
	}
	return result
}

// nulPolicy classifies how MarshalParts treats NUL in one persisted
// ChatMessagePart field.
type nulPolicy int

const (
	// nulEncode reversibly encodes NUL as PUA sentinel pairs. Used for
	// free-form text and opaque provider data that must survive
	// persistence byte-for-byte, e.g. Gemini binary thought signatures
	// in ProviderMetadata.
	nulEncode nulPolicy = iota
	// nulReject fails MarshalParts with an actionable error. Used for
	// structured values (enums, identifiers, paths, filenames, URLs,
	// media types, OS labels, and parsed commands) whose downstream
	// consumers cannot handle NUL, so persisting an encoded form would
	// only hide invalid input.
	nulReject
)

// partNulField binds one string-bearing ChatMessagePart field to its
// NUL policy. Pointer accessors let encoding, decoding, and validation
// share the table. Exactly one accessor is set per entry; grid is only
// supported with nulReject and raw only with nulEncode. Unsupported
// combinations and missing entries for new string-bearing fields are
// caught by TestChatMessagePartNULCoverage.
type partNulField struct {
	name   string
	policy nulPolicy
	str    func(*codersdk.ChatMessagePart) *string
	raw    func(*codersdk.ChatMessagePart) *json.RawMessage
	grid   func(*codersdk.ChatMessagePart) [][]string
}

// partNulFields classifies every persisted string-bearing field of
// codersdk.ChatMessagePart. Adding a string-bearing field to the struct
// requires an entry here.
var partNulFields = []partNulField{
	{name: "Text", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.Text }},
	{name: "Args", policy: nulEncode, raw: func(p *codersdk.ChatMessagePart) *json.RawMessage { return &p.Args }},
	{name: "ArgsDelta", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.ArgsDelta }},
	{name: "Result", policy: nulEncode, raw: func(p *codersdk.ChatMessagePart) *json.RawMessage { return &p.Result }},
	{name: "ResultDelta", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.ResultDelta }},
	{name: "ReasoningDelta", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.ReasoningDelta }},
	{name: "Title", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.Title }},
	{name: "Content", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.Content }},
	{name: "ProviderMetadata", policy: nulEncode, raw: func(p *codersdk.ChatMessagePart) *json.RawMessage { return &p.ProviderMetadata }},
	{name: "ContextFileContent", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.ContextFileContent }},
	{name: "SkillDescription", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.SkillDescription }},
	{name: "SkillBody", policy: nulEncode, str: func(p *codersdk.ChatMessagePart) *string { return &p.SkillBody }},
	{name: "Type", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return (*string)(&p.Type) }},
	{name: "ToolCallID", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ToolCallID }},
	{name: "ToolName", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ToolName }},
	{name: "ParsedCommands", policy: nulReject, grid: func(p *codersdk.ChatMessagePart) [][]string { return p.ParsedCommands }},
	{name: "ProviderIdentity", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ProviderIdentity }},
	{name: "ProviderModel", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ProviderModel }},
	{name: "ProviderCredential", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ProviderCredential }},
	{name: "SourceID", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.SourceID }},
	{name: "URL", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.URL }},
	{name: "MediaType", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.MediaType }},
	{name: "Name", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.Name }},
	{name: "FileName", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.FileName }},
	{name: "ContextFilePath", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ContextFilePath }},
	{name: "ContextFileOS", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ContextFileOS }},
	{name: "ContextFileDirectory", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ContextFileDirectory }},
	{name: "ContextFileSkillMetaFile", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.ContextFileSkillMetaFile }},
	{name: "SkillName", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.SkillName }},
	{name: "SkillSource", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return (*string)(&p.SkillSource) }},
	{name: "SkillDir", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.SkillDir }},
	{name: "WorkspaceFilePath", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.WorkspaceFilePath }},
	{name: "WorkspaceFileName", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.WorkspaceFileName }},
	{name: "WorkspaceFileMediaType", policy: nulReject, str: func(p *codersdk.ChatMessagePart) *string { return &p.WorkspaceFileMediaType }},
}

// encode applies the reversible NUL encoding to a nulEncode field.
func (f partNulField) encode(p *codersdk.ChatMessagePart) {
	switch {
	case f.str != nil:
		*f.str(p) = encodeNulInString(*f.str(p))
	case f.raw != nil:
		*f.raw(p) = encodeNulInJSON(*f.raw(p))
	}
}

// decode reverses encode.
func (f partNulField) decode(p *codersdk.ChatMessagePart) {
	switch {
	case f.str != nil:
		*f.str(p) = decodeNulInString(*f.str(p))
	case f.raw != nil:
		*f.raw(p) = decodeNulInJSON(*f.raw(p))
	}
}

// validateNulFree returns an actionable error when a nulReject field
// contains NUL.
func (f partNulField) validateNulFree(partIndex int, p *codersdk.ChatMessagePart) error {
	switch {
	case f.str != nil:
		if nul := strings.IndexByte(*f.str(p), 0); nul >= 0 {
			return xerrors.Errorf(
				"chat message part %d field %s contains NUL at byte %d",
				partIndex,
				f.name,
				nul,
			)
		}
	case f.grid != nil:
		for i, values := range f.grid(p) {
			for j, value := range values {
				if nul := strings.IndexByte(value, 0); nul >= 0 {
					return xerrors.Errorf(
						"chat message part %d field %s[%d][%d] contains NUL at byte %d",
						partIndex,
						f.name,
						i,
						j,
						nul,
					)
				}
			}
		}
	}
	return nil
}

// encodeNulInParts returns a copy of parts with every nulEncode field
// encoded and every nulReject field validated per partNulFields. The
// caller's values are not modified.
//
// Content version 1 cannot distinguish sentinel pairs written by this
// codec from matching natural text stored before a field was covered, so
// matching historical values in encoded fields decode as NUL.
func encodeNulInParts(parts []codersdk.ChatMessagePart) ([]codersdk.ChatMessagePart, error) {
	encoded := make([]codersdk.ChatMessagePart, len(parts))
	copy(encoded, parts)
	for i := range encoded {
		p := &encoded[i]
		for _, f := range partNulFields {
			switch f.policy {
			case nulEncode:
				f.encode(p)
			case nulReject:
				if err := f.validateNulFree(i, p); err != nil {
					return nil, err
				}
			}
		}
	}
	return encoded, nil
}

// decodeNulInParts reverses encodeNulInParts in place.
func decodeNulInParts(parts []codersdk.ChatMessagePart) {
	for i := range parts {
		for _, f := range partNulFields {
			if f.policy == nulEncode {
				f.decode(&parts[i])
			}
		}
	}
}
