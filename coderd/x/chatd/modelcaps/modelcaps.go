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
	// ThinkingBudget is set when the model takes a thinking token budget and
	// no level name. Its Min is 0 when the model can turn thinking off.
	ThinkingBudget *TokenRange `json:"thinking_budget,omitempty"`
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

// snapshotDate matches the date that ends the ID of a dated snapshot of a
// model, such as gpt-5.4-2026-03-05 or claude-haiku-4-5-20251001.
var snapshotDate = regexp.MustCompile(`-\d{4}-?\d{2}-?\d{2}$`)

// makers are the AI provider types of the companies whose models other
// providers also serve. Their rows say what a model itself supports.
var makers = []database.AIProviderType{
	database.AIProviderTypeOpenai,
	database.AIProviderTypeAnthropic,
	database.AIProviderTypeGoogle,
}

// Lookup returns the capabilities of a model on an AI provider of the given
// type, and false when the catalog has no row for it. A dated snapshot with no
// row of its own takes the row of its model. A model with no row on its
// provider type takes the row that the maker of the model has for the last
// path segment of the ID, so google/gemini-x on another provider type and
// models/gemini-x on Google both read the gemini-x row of Google.
func (c Catalog) Lookup(providerType database.AIProviderType, modelID string) (Capabilities, bool) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if capabilities, ok := c.row(providerType, id); ok {
		return capabilities, true
	}
	name := id[strings.LastIndex(id, "/")+1:]
	for _, maker := range makers {
		if capabilities, ok := c.row(maker, name); ok {
			return capabilities, true
		}
	}
	return Capabilities{}, false
}

func (c Catalog) row(providerType database.AIProviderType, id string) (Capabilities, bool) {
	models := c[providerType]
	if providerType == database.AIProviderTypeBedrock {
		// An ARN ends in the model ID, and a Claude model can be configured
		// without its vendor prefix.
		id = id[strings.LastIndex(id, "/")+1:]
		if strings.HasPrefix(id, "claude-") {
			id = "anthropic." + id
		}
	}
	if capabilities, ok := models[id]; ok {
		return capabilities, true
	}
	capabilities, ok := models[snapshotDate.ReplaceAllString(id, "")]
	return capabilities, ok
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
