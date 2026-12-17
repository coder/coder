// Package modelcaps holds the model capability data that ships with Coder:
// what each model on an AI provider type supports. The data is generated from
// models.dev by `make gen/aibridge-prices`.
package modelcaps

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/coder/coder/v2/coderd/database"
)

// Capabilities is what the data says one model supports.
type Capabilities struct {
	// Reasoning reports whether the model reasons.
	Reasoning bool `json:"reasoning"`
	// ReasoningEfforts lists the reasoning effort levels the model accepts by
	// name, lowest first. It is empty when the data names no level.
	ReasoningEfforts []string `json:"reasoning_efforts,omitempty"`
	// DefaultReasoningEffort is the level the model runs at when a request
	// names none. It is empty when the data gives none.
	DefaultReasoningEffort string `json:"default_reasoning_effort,omitempty"`
	// ThinkingBudget is set when the model takes a thinking token budget and
	// no level name. Its Min is 0 when the model can turn thinking off.
	ThinkingBudget *TokenRange `json:"thinking_budget,omitempty"`
	// ImageInput reports whether the model takes images as input. It is nil
	// when the data does not say.
	ImageInput *bool `json:"image_input,omitempty"`
}

// TokenRange is a range of token counts. Max is 0 when the data gives no
// upper bound.
type TokenRange struct {
	Min int64 `json:"min"`
	Max int64 `json:"max,omitempty"`
}

// Catalog holds the capabilities of each model, by AI provider type and then
// by lowercase model ID.
type Catalog map[database.AIProviderType]map[string]Capabilities

//go:embed data/capabilities.json
var embeddedJSON []byte

var embedded = sync.OnceValue(func() Catalog {
	var catalog Catalog
	if err := json.Unmarshal(embeddedJSON, &catalog); err != nil {
		panic(fmt.Sprintf("modelcaps: parse embedded capabilities.json: %v", err))
	}
	return catalog
})

// Lookup returns what the data embedded in this binary says about a model on
// an AI provider of the given type.
func Lookup(providerType database.AIProviderType, modelID string) (Capabilities, bool) {
	return embedded().Lookup(providerType, modelID)
}

// makers are the AI provider types of the companies whose models other
// providers also serve. Their rows say what a model itself supports.
var makers = []database.AIProviderType{
	database.AIProviderTypeOpenai,
	database.AIProviderTypeAnthropic,
	database.AIProviderTypeGoogle,
}

// A leading decoration says where a model runs: a path, or one dotted label
// such as a Bedrock region or a vendor. A label holds no digit, so gpt-5.4
// keeps its "gpt-5.". A trailing decoration picks a release or a variant of
// the model: a number such as a build number or one part of a date, -preview,
// or a variant such as :free. A number has two digits or more, so
// claude-x-4-5 keeps its "-5".
var (
	leadingDecoration  = regexp.MustCompile(`^(.*/|[a-z-]+\.)`)
	trailingDecoration = regexp.MustCompile(`(-\d{2,}|-preview|:[a-z]+)$`)
)

// names returns a model ID as written, then with its decorations removed one
// at a time, so the most specific name comes first.
func names(id string) []string {
	var out []string
	for {
		for name := id; ; {
			out = append(out, name)
			shorter := trailingDecoration.ReplaceAllString(name, "")
			if shorter == name {
				break
			}
			name = shorter
		}
		shorter := leadingDecoration.ReplaceAllString(id, "")
		if shorter == id {
			return out
		}
		id = shorter
	}
}

// Lookup returns the capabilities of a model on an AI provider of the given
// type, and false when the catalog has no row for it. The row is the first one
// that the provider type has for one of the names of the model, and failing
// that the first one that a maker has, so apac.anthropic.claude-x on Bedrock
// reads the anthropic.claude-x row of Bedrock, and gemini-x-preview on any
// type with no row for it reads the gemini-x row of Google.
func (c Catalog) Lookup(providerType database.AIProviderType, modelID string) (Capabilities, bool) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if providerType == database.AIProviderTypeBedrock && strings.HasPrefix(id, "claude-") {
		// A Claude model on Bedrock can be configured without its vendor.
		id = "anthropic." + id
	}
	candidates := names(id)
	for _, owner := range append([]database.AIProviderType{providerType}, makers...) {
		for _, name := range candidates {
			if capabilities, ok := c[owner][name]; ok {
				return capabilities, true
			}
		}
	}
	return Capabilities{}, false
}

// Write encodes a catalog in the on-disk form of the generated artifact. Each
// model takes one line, so a refresh diff shows exactly the models that
// changed.
func Write(w io.Writer, catalog Catalog) error {
	var out bytes.Buffer
	_, _ = out.WriteString("{")
	for i, providerType := range slices.Sorted(maps.Keys(catalog)) {
		key, err := json.Marshal(providerType)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(&out, "%s\n  %s: {", separator(i), key)
		models := catalog[providerType]
		for j, modelID := range slices.Sorted(maps.Keys(models)) {
			key, err := json.Marshal(modelID)
			if err != nil {
				return err
			}
			capabilities, err := json.Marshal(models[modelID])
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(&out, "%s\n    %s: %s", separator(j), key, capabilities)
		}
		_, _ = out.WriteString("\n  }")
	}
	_, _ = out.WriteString("\n}\n")
	_, err := w.Write(out.Bytes())
	return err
}

func separator(index int) string {
	if index == 0 {
		return ""
	}
	return ","
}
