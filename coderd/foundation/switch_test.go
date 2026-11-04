package foundation_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/foundation"
)

func TestDecodeOutputMetadata(t *testing.T) {
	t.Parallel()

	metadata, err := foundation.DecodeOutputMetadata(json.RawMessage(`{"namespace":{"type":"string","sensitive":false},"token":{"type":"string","sensitive":true}}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]foundation.OutputMetadata{
		"namespace": {Type: json.RawMessage(`"string"`), Sensitive: false},
		"token":     {Type: json.RawMessage(`"string"`), Sensitive: true},
	}, metadata)

	metadata, err = foundation.DecodeOutputMetadata(json.RawMessage(`null`))
	require.NoError(t, err)
	assert.NotNil(t, metadata)
	assert.Empty(t, metadata)

	_, err = foundation.DecodeOutputMetadata(json.RawMessage(`[]`))
	require.Error(t, err)
}

func TestBreakingOutputNames(t *testing.T) {
	t.Parallel()

	output := func(typ string, sensitive bool) foundation.OutputMetadata {
		return foundation.OutputMetadata{Type: json.RawMessage(typ), Sensitive: sensitive}
	}
	current := map[string]foundation.OutputMetadata{
		"same":           output(`"string"`, false),
		"reformatted":    output(`["object",{"a":"string","b":"number"}]`, false),
		"retyped":        output(`"string"`, false),
		"now_sensitive":  output(`"string"`, false),
		"now_public":     output(`"string"`, true),
		"missing":        output(`"string"`, false),
		"missing_secret": output(`"string"`, true),
	}
	target := map[string]foundation.OutputMetadata{
		"same":          output(`"string"`, false),
		"reformatted":   output(`[ "object", { "b": "number", "a": "string" } ]`, false),
		"retyped":       output(`["list","string"]`, false),
		"now_sensitive": output(`"string"`, true),
		"now_public":    output(`"string"`, false),
		"added":         output(`"string"`, false),
	}

	assert.Equal(t,
		[]string{"missing", "missing_secret", "now_public", "now_sensitive", "retyped"},
		foundation.BreakingOutputNames(current, target))
	// A target without outputs lacks every current output.
	assert.Equal(t,
		[]string{"missing", "missing_secret", "now_public", "now_sensitive", "reformatted", "retyped", "same"},
		foundation.BreakingOutputNames(current, nil))
	// Without current outputs nothing breaks.
	assert.Equal(t, []string{}, foundation.BreakingOutputNames(nil, target))
}
