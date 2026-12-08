package extractors

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v3/shared/constant"
	"github.com/tidwall/gjson"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/chatcompletions"
	"github.com/coder/coder/v2/aibridge/recorder"
)

const (
	chatCompletionsRespPathID          = "id"
	chatCompletionsRespPathModel       = "model"
	chatCompletionsRespPathServiceTier = "service_tier"
	chatCompletionsRespPathUsage       = "usage"
	chatCompletionsRespPathChoices     = "choices"

	// Paths relative to a choice.
	chatCompletionsChoicePathToolCalls = "message.tool_calls"

	// Paths relative to a tool call.
	chatCompletionsToolCallPathID          = "id"
	chatCompletionsToolCallPathType        = "type"
	chatCompletionsToolCallPathFuncName    = "function.name"
	chatCompletionsToolCallPathFuncArgs    = "function.arguments"
	chatCompletionsToolCallPathCustomName  = "custom.name"
	chatCompletionsToolCallPathCustomInput = "custom.input"

	// Paths relative to the usage object.
	chatCompletionsUsagePathPromptTokens            = "prompt_tokens"
	chatCompletionsUsagePathCompletionTokens        = "completion_tokens"
	chatCompletionsUsagePathPromptDetails           = "prompt_tokens_details"
	chatCompletionsUsagePathCompletionDetails       = "completion_tokens_details"
	chatCompletionsUsagePathCachedTokens            = "prompt_tokens_details.cached_tokens"      //nolint:gosec // G101: JSON path, not a credential.
	chatCompletionsUsagePathCacheWriteTokens        = "prompt_tokens_details.cache_write_tokens" //nolint:gosec // G101: JSON path, not a credential.
	chatCompletionsUsagePathPromptAudioTokens       = "prompt_tokens_details.audio_tokens"       //nolint:gosec // G101: JSON path, not a credential.
	chatCompletionsUsagePathAcceptedPredictedTokens = "completion_tokens_details.accepted_prediction_tokens"
	chatCompletionsUsagePathRejectedPredictedTokens = "completion_tokens_details.rejected_prediction_tokens"
	chatCompletionsUsagePathCompletionAudioTokens   = "completion_tokens_details.audio_tokens"
	chatCompletionsUsagePathReasoningTokens         = "completion_tokens_details.reasoning_tokens"
)

// Tool call types.
var (
	chatCompletionsToolCallTypeFunction = string(constant.ValueOf[constant.Function]())
	chatCompletionsToolCallTypeCustom   = string(constant.ValueOf[constant.Custom]())
)

// chatCompletionsExtraTokenTypes maps the token usage extra types to the
// usage paths they are read from.
var chatCompletionsExtraTokenTypes = []struct {
	key  string
	path string
}{
	{key: "prompt_audio", path: chatCompletionsUsagePathPromptAudioTokens},
	{key: "completion_accepted_prediction", path: chatCompletionsUsagePathAcceptedPredictedTokens},
	{key: "completion_rejected_prediction", path: chatCompletionsUsagePathRejectedPredictedTokens},
	{key: "completion_audio", path: chatCompletionsUsagePathCompletionAudioTokens},
	{key: "completion_reasoning", path: chatCompletionsUsagePathReasoningTokens},
}

// chatCompletionsExtractor extracts recording facts from OpenAI Chat
// Completions API traffic.
type chatCompletionsExtractor struct {
	// prompt is the last user prompt in the request, nil when absent. It is
	// recorded once response message ID is known (PromptUsageRecord.MsgID).
	prompt *string
	// streaming reports whether the request asked for a streamed response.
	// Used as fallback, response metadata has priority.
	streaming bool
}

// NewChatCompletions returns an [Extractor] for one OpenAI Chat Completions
// API request.
func NewChatCompletions() Extractor {
	return &chatCompletionsExtractor{}
}

func (e *chatCompletionsExtractor) ExtractRequest(reqBody []byte, start *recorder.InterceptionRecord) error {
	var req chatcompletions.ChatCompletionNewParamsWrapper
	if err := json.Unmarshal(reqBody, &req); err != nil {
		return xerrors.Errorf("parse chat completions request: %w", err)
	}
	start.Model = req.Model
	start.CorrelatingToolCallID = req.CorrelatingToolCallID()
	e.streaming = req.Stream

	prompt, err := req.LastUserPrompt()
	if err != nil {
		return xerrors.Errorf("read last user prompt: %w", err)
	}
	e.prompt = prompt
	return nil
}

func (e *chatCompletionsExtractor) ExtractResponse(_ context.Context, statusCode int, header http.Header, body []byte) (ResponseResult, error) {
	if body == nil {
		return ResponseResult{}, nil
	}
	// Error responses carry an error envelope whatever the request asked for.
	if statusCode >= http.StatusBadRequest {
		return ResponseResult{ResponseError: decodeChatCompletionsError(statusCode, body)}, nil
	}
	// The response content type takes precedence over the request's stream
	// flag. A missing or unsupported content type falls back to the flag.
	streaming, err := streamingFromContentType(header)
	if err != nil {
		streaming = e.streaming
	}
	if streaming {
		// TODO: extract streaming responses.
		return ResponseResult{}, nil
	}
	return e.extractBlocking(body)
}

// extractBlocking extracts facts from a JSON ChatCompletion response.
func (e *chatCompletionsExtractor) extractBlocking(body []byte) (ResponseResult, error) {
	if !json.Valid(body) {
		return ResponseResult{}, xerrors.New("decode chat completions response: invalid JSON")
	}
	completion := gjson.ParseBytes(body)
	if !completion.IsObject() {
		return ResponseResult{}, xerrors.New("decode chat completions response: expected response object")
	}

	msgID, idErr := stringField(completion, chatCompletionsRespPathID)
	providerModel, modelErr := stringField(completion, chatCompletionsRespPathModel)
	serviceTier, tierErr := stringField(completion, chatCompletionsRespPathServiceTier)
	extractErr := errors.Join(idErr, modelErr, tierErr)
	var result ResponseResult
	if e.prompt != nil && msgID != "" {
		result.Prompt = &recorder.PromptUsageRecord{MsgID: msgID, Prompt: *e.prompt}
	}
	usage := recorder.TokenUsageRecord{MsgID: msgID, ProviderModel: providerModel}
	if serviceTier != "" {
		usage.Metadata = recorder.Metadata{recorder.MetadataKeyServiceTier: serviceTier}
	}
	usageErr := updateChatCompletionsTokenUsage(&usage, completion.Get(chatCompletionsRespPathUsage))
	result.Tokens = []recorder.TokenUsageRecord{usage}
	extractErr = errors.Join(extractErr, usageErr)

	tools, toolsErr := chatCompletionsToolCalls(msgID, completion.Get(chatCompletionsRespPathChoices))
	result.Tools = tools
	return result, errors.Join(extractErr, toolsErr)
}

// chatCompletionsToolCalls returns the tool calls of the first choice. Like
// the interceptor, other choices are not recorded: clients act on one choice,
// so recording every choice would overcount.
func chatCompletionsToolCalls(msgID string, choices gjson.Result) ([]recorder.ToolUsageRecord, error) {
	if choices.Type == gjson.Null {
		return nil, nil
	}
	if !choices.IsArray() {
		return nil, xerrors.Errorf("unexpected %s type: %s", chatCompletionsRespPathChoices, choices.Type)
	}
	choice := choices.Get("0")
	if !choice.Exists() {
		return nil, nil
	}
	if !choice.IsObject() {
		return nil, xerrors.New("unexpected choice at index 0: expected object")
	}
	toolCalls := choice.Get(chatCompletionsChoicePathToolCalls)
	if toolCalls.Type == gjson.Null {
		return nil, nil
	}
	if !toolCalls.IsArray() {
		return nil, xerrors.Errorf("unexpected %s type: %s", chatCompletionsChoicePathToolCalls, toolCalls.Type)
	}

	var (
		tools      []recorder.ToolUsageRecord
		extractErr error
	)
	for index, toolCall := range toolCalls.Array() {
		if !toolCall.IsObject() {
			extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected tool call at index %d: expected object", index))
			continue
		}
		toolCallID, idErr := stringField(toolCall, chatCompletionsToolCallPathID)
		idErr = chatCompletionsToolCallError(index, idErr)
		toolType, typeErr := stringField(toolCall, chatCompletionsToolCallPathType)
		// An invalid type is not read as a missing one, the fields it
		// would select are unknown.
		if typeErr != nil {
			extractErr = errors.Join(extractErr, idErr, chatCompletionsToolCallError(index, typeErr))
			continue
		}
		var toolName string
		var input string
		var nameErr error
		var inputErr error
		var args recorder.ToolArgs
		switch toolType {
		// The interceptor reads function fields whatever the type, so a
		// missing type is read as a function call.
		case chatCompletionsToolCallTypeFunction, "":
			toolName, nameErr = stringField(toolCall, chatCompletionsToolCallPathFuncName)
			input, inputErr = stringField(toolCall, chatCompletionsToolCallPathFuncArgs)
			args = chatCompletionsFunctionArgs(input)
		case chatCompletionsToolCallTypeCustom:
			toolName, nameErr = stringField(toolCall, chatCompletionsToolCallPathCustomName)
			input, inputErr = stringField(toolCall, chatCompletionsToolCallPathCustomInput)
			// Custom tool input is free-form text, so it is recorded verbatim.
			args = input
		default:
			extractErr = errors.Join(extractErr, idErr, xerrors.Errorf("unsupported tool call type %q at index %d", toolType, index))
			continue
		}
		nameErr = chatCompletionsToolCallError(index, nameErr)
		inputErr = chatCompletionsToolCallError(index, inputErr)
		extractErr = errors.Join(extractErr, idErr, nameErr, inputErr)
		if idErr != nil || nameErr != nil || toolCallID == "" {
			continue
		}
		tools = append(tools, recorder.ToolUsageRecord{
			MsgID:      msgID,
			ToolCallID: toolCallID,
			Tool:       toolName,
			Args:       args,
		})
	}
	return tools, extractErr
}

// chatCompletionsToolCallError adds the tool call index to a field error, nil
// when err is nil.
func chatCompletionsToolCallError(index int, err error) error {
	if err == nil {
		return nil
	}
	return xerrors.Errorf("tool call at index %d: %w", index, err)
}

// chatCompletionsFunctionArgs returns valid JSON as json.RawMessage so the
// recorder does not double-encode.
// Invalid JSON falls back to a string and empty arguments to nil.
func chatCompletionsFunctionArgs(input string) recorder.ToolArgs {
	if strings.TrimSpace(input) == "" {
		return nil
	}
	if json.Valid([]byte(input)) {
		// Unlike decoding into any, which the interceptor does, the RawMessage
		// keeps the key order and number precision from the response.
		return json.RawMessage(input)
	}
	return input
}

// updateChatCompletionsTokenUsage sets the record's token counts from usage.
// Values are replaced since chat completions usage contains totals, not increments.
func updateChatCompletionsTokenUsage(record *recorder.TokenUsageRecord, usage gjson.Result) error {
	if usage.Type != gjson.Null && !usage.IsObject() {
		return xerrors.Errorf("unexpected usage type: %s", usage.Type)
	}
	var usageErr error
	for _, path := range []string{chatCompletionsUsagePathPromptDetails, chatCompletionsUsagePathCompletionDetails} {
		field := usage.Get(path)
		if field.Type != gjson.Null && !field.IsObject() {
			usageErr = errors.Join(usageErr, xerrors.Errorf("unexpected %s type: %s", path, field.Type))
		}
	}
	readInt := func(path string) int64 {
		value, err := intField(usage, path, 0)
		usageErr = errors.Join(usageErr, err)
		return value
	}
	promptTokens := readInt(chatCompletionsUsagePathPromptTokens)
	record.Output = readInt(chatCompletionsUsagePathCompletionTokens)
	record.CacheReadInputTokens = readInt(chatCompletionsUsagePathCachedTokens)
	record.CacheWriteInputTokens = readInt(chatCompletionsUsagePathCacheWriteTokens)
	// The prompt count includes cache read and write tokens, which are priced
	// differently, so they are excluded from input.
	record.Input = max(0, promptTokens-record.CacheReadInputTokens-record.CacheWriteInputTokens)
	for _, extra := range chatCompletionsExtraTokenTypes {
		if usage.Get(extra.path).Type == gjson.Null {
			continue
		}
		count, err := intField(usage, extra.path, 0)
		if err != nil {
			usageErr = errors.Join(usageErr, err)
			continue
		}
		if record.ExtraTokenTypes == nil {
			record.ExtraTokenTypes = make(map[string]int64)
		}
		record.ExtraTokenTypes[extra.key] = count
	}
	return usageErr
}

// decodeChatCompletionsError decodes the OpenAI error envelope of an HTTP
// error response. It returns nil when body has no error message, which leaves
// classification to the response status and raw body.
func decodeChatCompletionsError(statusCode int, body []byte) error {
	var envelope intercept.ResponseError
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.ErrorObject == nil || envelope.ErrorObject.Message == "" {
		return nil
	}
	envelope.StatusCode = statusCode
	return &envelope
}
