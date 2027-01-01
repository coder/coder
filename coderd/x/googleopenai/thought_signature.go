// Package googleopenai contains compatibility helpers for Google's
// OpenAI-compatible Gemini APIs.
package googleopenai

import (
	"net/url"
	"slices"
	"strings"
)

// DummyThoughtSignature is Google's documented last-resort bypass for callers
// that cannot preserve a real Gemini thought signature through OpenAI-compatible
// serialization. See https://ai.google.dev/gemini-api/docs/thought-signatures.
const DummyThoughtSignature = "skip_thought_signature_validator"

// ShouldPatchGoogleUpstreamRequest reports whether baseURL is Google's
// OpenAI-compatible endpoint, whose requests and responses need the Gemini
// patches in this package.
func ShouldPatchGoogleUpstreamRequest(baseURL string) bool {
	return isDirectGeminiOpenAIEndpoint(baseURL)
}

// Vertex AI has different hosts and paths. Add it here only with a fixture that
// confirms it accepts the same thought-signature fallback shape.
func isDirectGeminiOpenAIEndpoint(baseURL string) bool {
	parsed, ok := parseBaseURL(baseURL)
	if !ok {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(parsed.EscapedPath())
	return host == "generativelanguage.googleapis.com" && strings.Contains(path, "/openai")
}

// parseBaseURL parses a provider base URL, handling bare hostnames without
// a scheme by prepending "https://".
func parseBaseURL(baseURL string) (*url.URL, bool) {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return nil, false
	}
	parsed, err := url.Parse(baseURL)
	if err == nil && parsed.Hostname() == "" && !strings.Contains(baseURL, "://") {
		parsed, err = url.Parse("https://" + baseURL)
	}
	if err != nil {
		return nil, false
	}
	return parsed, true
}

// AddThoughtSignatures patches the tool calls of every turn. Google validates
// only the current turn, but Gemini caches prompts by prefix: signing only the
// current turn would change the previous turn's messages as soon as the user
// replies, and the whole turn would be billed as uncached input again.
func AddThoughtSignatures(payload map[string]any) bool {
	messages, ok := payload["messages"].([]any)
	if !ok {
		return false
	}

	changed := false
	for _, raw := range messages {
		message, ok := raw.(map[string]any)
		if !ok || !isAssistantRole(message["role"]) {
			continue
		}
		toolCalls, ok := message["tool_calls"].([]any)
		if !ok || len(toolCalls) == 0 {
			continue
		}
		// Google signs only the first call of a parallel batch, so one real
		// signature covers the batch. Without one, every call needs the dummy.
		if slices.ContainsFunc(toolCalls, hasThoughtSignature) {
			continue
		}
		for _, rawToolCall := range toolCalls {
			toolCall, ok := rawToolCall.(map[string]any)
			if !ok {
				continue
			}
			addDummyThoughtSignature(toolCall)
			changed = true
		}
	}
	return changed
}

// Gemini can serialize assistant messages with its native "model" role.
func isAssistantRole(role any) bool {
	roleValue, _ := role.(string)
	return roleValue == "assistant" || roleValue == "model"
}

func hasThoughtSignature(raw any) bool {
	toolCall, _ := raw.(map[string]any)
	extraContent, _ := toolCall["extra_content"].(map[string]any)
	google, _ := extraContent["google"].(map[string]any)
	signature, _ := google["thought_signature"].(string)
	return signature != ""
}

func addDummyThoughtSignature(toolCall map[string]any) {
	extraContent, _ := toolCall["extra_content"].(map[string]any)
	google, _ := extraContent["google"].(map[string]any)
	if extraContent == nil {
		extraContent = map[string]any{}
		toolCall["extra_content"] = extraContent
	}
	if google == nil {
		google = map[string]any{}
		extraContent["google"] = google
	}
	google["thought_signature"] = DummyThoughtSignature
}
