package chatcompletions

import (
	"encoding/json"
	"slices"

	"github.com/openai/openai-go/v3/option"
	"github.com/tidwall/gjson"

	"github.com/coder/coder/v2/coderd/x/googleopenai"
)

func (i *interceptionBase) chatCompletionRequestBody() ([]byte, error) {
	isGoogle := googleopenai.ShouldPatchGoogleUpstreamRequest(i.cfg.BaseURL)
	if isGoogle {
		for toolCall, extra := range i.req.ToolCallExtraContent {
			toolCall.SetExtraFields(map[string]any{"extra_content": extra})
		}
	}
	body, err := json.Marshal(i.req.ChatCompletionNewParams)
	if err != nil {
		return nil, err
	}
	body, err = i.req.applyPreservedFields(body)
	if err != nil {
		return nil, err
	}
	if !isGoogle {
		return body, nil
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	// Reattach the extra_body passthrough dropped by the typed params so
	// Gemini settings such as thinking_config reach Google.
	if len(i.req.ExtraBody) > 0 {
		payload["extra_body"] = i.req.ExtraBody
		// Google rejects reasoning_effort next to a thinking_config.
		if gjson.GetBytes(i.req.ExtraBody, "google.thinking_config").Exists() {
			delete(payload, "reasoning_effort")
		}
	}
	googleopenai.AddThoughtSignatures(payload)
	patched, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return patched, nil
}

// chatCompletionRequestOptions reports whether the upstream body must be
// sent as raw bytes because the typed params cannot reproduce it.
func (i *interceptionBase) chatCompletionRequestOptions(opts []option.RequestOption) ([]option.RequestOption, bool, error) {
	if !googleopenai.ShouldPatchGoogleUpstreamRequest(i.cfg.BaseURL) && len(i.req.PreservedFields) == 0 {
		return opts, false, nil
	}
	body, err := i.chatCompletionRequestBody()
	if err != nil {
		return nil, false, err
	}
	updated := slices.Clone(opts)
	return append(updated, option.WithRequestBody("application/json", body)), true, nil
}
