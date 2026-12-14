package extractors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v3/shared"
	"github.com/openai/openai-go/v3/shared/constant"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/chatcompletions"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/sse"
)

const (
	chatCompletionsReqPathStream        = "stream"
	chatCompletionsReqPathStreamOptions = "stream_options"
	chatCompletionsReqPathIncludeUsage  = "stream_options.include_usage"

	chatCompletionsRespPathID          = "id"
	chatCompletionsRespPathModel       = "model"
	chatCompletionsRespPathServiceTier = "service_tier"
	chatCompletionsRespPathUsage       = "usage"
	chatCompletionsRespPathChoices     = "choices"

	// Paths relative to a choice.
	chatCompletionsChoicePathIndex          = "index"
	chatCompletionsChoicePathToolCalls      = "message.tool_calls"
	chatCompletionsChoicePathDeltaToolCalls = "delta.tool_calls"

	// Paths relative to a tool call.
	chatCompletionsToolCallPathIndex       = "index"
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

	// chatCompletionsStreamPathError is the error object of a stream event.
	chatCompletionsStreamPathError = "error"
	// chatCompletionsStreamDone is the data of the event that ends a stream.
	chatCompletionsStreamDone = "[DONE]"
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

func (e *chatCompletionsExtractor) ExtractRequest(_ context.Context, reqBody []byte, start *recorder.InterceptionRecord) error {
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

// RewriteRequest sets stream_options.include_usage on streaming requests
// since streams omit token usage by default. The client then also receives
// the usage chunk.
func (*chatCompletionsExtractor) RewriteRequest(reqBody []byte) ([]byte, error) {
	// ExtractRequest already reports invalid requests, upstream rejects them.
	if !gjson.ValidBytes(reqBody) {
		return reqBody, nil
	}
	if gjson.GetBytes(reqBody, chatCompletionsReqPathStream).Type != gjson.True ||
		gjson.GetBytes(reqBody, chatCompletionsReqPathIncludeUsage).Type == gjson.True {
		return reqBody, nil
	}
	// sjson would replace the invalid value, hiding the error upstream reports.
	if options := gjson.GetBytes(reqBody, chatCompletionsReqPathStreamOptions); options.Type != gjson.Null && !options.IsObject() {
		return reqBody, xerrors.Errorf("unexpected %s type: %s", chatCompletionsReqPathStreamOptions, options.Type)
	}
	// sjson edits only the option, keeping the client's bytes otherwise.
	body, err := sjson.SetBytes(reqBody, chatCompletionsReqPathIncludeUsage, true)
	if err != nil {
		return reqBody, xerrors.Errorf("set %s: %w", chatCompletionsReqPathIncludeUsage, err)
	}
	return body, nil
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
		return e.extractStreaming(body)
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
	excludeChatCompletionsCacheTokens(&usage)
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
		extractErr = errors.Join(extractErr, idErr, nameErr, inputErr,
			chatCompletionsToolCallError(index, missingToolIdentity(toolCallID, toolName)))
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

// chatCompletionsStreamTool holds the facts of one streamed tool call.
type chatCompletionsStreamTool struct {
	index    int64
	id       string
	toolType string
	name     strings.Builder
	input    strings.Builder
	// invalid reports a fragment with an invalid type, which selects the name
	// and input fields. Like a blocking tool call with such a type, the call is
	// not recorded.
	invalid bool
}

// chatCompletionsStream accumulates the facts of a Chat Completions SSE
// stream. Like the SDK accumulator, it follows only the first choice.
type chatCompletionsStream struct {
	msgID       string
	model       string
	serviceTier string
	// usage holds the last valid value of each reported token count.
	// Cached tokens are removed from Input when constructing the result.
	usage         *recorder.TokenUsageRecord
	responseError error
	tools         []*chatCompletionsStreamTool // tools preserves order.
	toolsByIndex  map[int64]*chatCompletionsStreamTool
}

// extractStreaming extracts facts from a Chat Completions SSE stream. Like the
// OpenAI SDK processing stops at [DONE] or the first upstream error. Unlike the SDK,
// unknown or malformed events before the terminal event are skipped and reported
// as extraction errors.
func (e *chatCompletionsExtractor) extractStreaming(body []byte) (ResponseResult, error) {
	parser := sse.NewParser()
	var extractErr error
	if err := parser.Parse(bytes.NewReader(body)); err != nil {
		extractErr = xerrors.Errorf("parse chat completions stream: %w", err)
	}

	stream := &chatCompletionsStream{toolsByIndex: make(map[int64]*chatCompletionsStreamTool)}
	// terminal is the event that ended the stream, empty while it goes on.
	var terminal string
	var trailing int
	for _, event := range parser.Events() {
		if event.Type == sse.EventTypePing {
			continue
		}
		if terminal != "" {
			// If there are any events after the terminal one (DONE or error),
			// ignore them, count for error reporting.
			trailing++
			continue
		}
		if strings.HasPrefix(event.Data, chatCompletionsStreamDone) {
			terminal = chatCompletionsStreamDone
			continue
		}
		data := gjson.Parse(event.Data)
		valid := gjson.Valid(event.Data)
		errField := data.Get(chatCompletionsStreamPathError)
		switch {
		// An OpenAI error envelope, whatever the event type.
		case valid && data.IsObject() && errField.Type != gjson.Null:
			stream.responseError = decodeChatCompletionsStreamError(event.Data, errField)
			terminal = sse.EventTypeError

		// An error event without an OpenAI envelope, or a Gemini array of error
		// envelopes. The raw data is the message.
		case event.Type == sse.EventTypeError || (valid && data.IsArray() && data.Get("0."+chatCompletionsStreamPathError).IsObject()):
			stream.responseError = &intercept.ResponseError{ErrorObject: &shared.ErrorObject{Message: event.Data}}
			terminal = sse.EventTypeError

		// An event of an unknown type.
		case event.Type != sse.EventTypeMessage:
			extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected chat completions event type %q", event.Type))

		// A null chunk, which the SDK decodes as an empty one without facts.
		case valid && data.Type == gjson.Null:

		// A malformed chunk.
		case !valid || !data.IsObject():
			extractErr = errors.Join(extractErr, xerrors.New("chunk is not a JSON object"))

		// A completion chunk.
		default:
			extractErr = errors.Join(extractErr, stream.processChunk(data))
		}
	}
	if trailing > 0 {
		extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected events after %s: %d", terminal, trailing))
	}

	result, resultErr := stream.result(e.prompt)
	extractErr = errors.Join(extractErr, resultErr)
	if terminal == "" {
		extractErr = errors.Join(extractErr, xerrors.New("chat completions stream ended without [DONE]"))
	}
	return result, extractErr
}

// processChunk applies one completion processChunk to the stream.
func (s *chatCompletionsStream) processChunk(data gjson.Result) error {
	// A chunk whose id is not a string is reported and merged like a chunk
	// without an id, so its usage and tool calls are still recorded.
	id, idErr := stringField(data, chatCompletionsRespPathID)

	// Like the SDK accumulator, chunks of another completion are not merged.
	if s.msgID == "" {
		s.msgID = id
	} else if id != "" && id != s.msgID {
		return xerrors.Errorf("unexpected chunk of completion %q in stream of %q", id, s.msgID)
	}

	model, modelErr := stringField(data, chatCompletionsRespPathModel)
	if model != "" {
		s.model = model
	}
	serviceTier, tierErr := stringField(data, chatCompletionsRespPathServiceTier)
	if serviceTier != "" {
		s.serviceTier = serviceTier
	}
	// An invalid usage does not replace an earlier valid one.
	var usageErr error
	if usage := data.Get(chatCompletionsRespPathUsage); usage.IsObject() {
		if s.usage == nil {
			s.usage = &recorder.TokenUsageRecord{}
		}
		usageErr = updateChatCompletionsTokenUsage(s.usage, usage)
	} else if usage.Type != gjson.Null {
		usageErr = xerrors.Errorf("unexpected %s type: %s", chatCompletionsRespPathUsage, usage.Type)
	}
	extractErr := errors.Join(idErr, modelErr, tierErr, usageErr)

	choices := data.Get(chatCompletionsRespPathChoices)
	if choices.Type == gjson.Null {
		return extractErr
	}
	if !choices.IsArray() {
		return errors.Join(extractErr, xerrors.Errorf("unexpected %s type: %s", chatCompletionsRespPathChoices, choices.Type))
	}
	for _, choice := range choices.Array() {
		if !choice.IsObject() {
			extractErr = errors.Join(extractErr, xerrors.New("unexpected choice: expected object"))
			continue
		}
		// A chunk may carry deltas of other choices, choice is
		// matched by its index rather than its position.
		index, err := intField(choice, chatCompletionsChoicePathIndex, 0)
		if err != nil {
			extractErr = errors.Join(extractErr, err)
			continue
		}
		// Ignore other than first choice
		if index != 0 {
			continue
		}
		extractErr = errors.Join(extractErr, s.toolCallDeltas(choice.Get(chatCompletionsChoicePathDeltaToolCalls)))
	}
	return extractErr
}

// toolCallDeltas merges tool call fragments into the stream's tool calls.
func (s *chatCompletionsStream) toolCallDeltas(deltas gjson.Result) error {
	if deltas.Type == gjson.Null {
		return nil
	}
	if !deltas.IsArray() {
		return xerrors.Errorf("unexpected %s type: %s", chatCompletionsChoicePathDeltaToolCalls, deltas.Type)
	}
	var extractErr error
	for _, delta := range deltas.Array() {
		if !delta.IsObject() {
			extractErr = errors.Join(extractErr, xerrors.New("unexpected tool call delta: expected object"))
			continue
		}
		index, err := intField(delta, chatCompletionsToolCallPathIndex, 0)
		if err != nil {
			extractErr = errors.Join(extractErr, err)
			continue
		}
		// Like the SDK accumulator, a negative index, which AWS Bedrock sends
		// for single tool calls, is read as 0.
		// https://github.com/openai/openai-go/blob/v3.50.0/streamaccumulator.go#L197-L203
		index = max(0, index)
		tool, ok := s.toolsByIndex[index]
		if !ok {
			tool = &chatCompletionsStreamTool{index: index}
			s.toolsByIndex[index] = tool
			s.tools = append(s.tools, tool)
		}
		// The first invalid fragment was reported and drops the call.
		if tool.invalid {
			continue
		}

		id, idErr := stringField(delta, chatCompletionsToolCallPathID)
		if id != "" {
			tool.id = id
		}
		toolType, typeErr := stringField(delta, chatCompletionsToolCallPathType)
		if toolType != "" {
			tool.toolType = toolType
		}
		if idErr != nil {
			extractErr = errors.Join(extractErr, chatCompletionsToolCallError(int(index), idErr))
		}
		if typeErr != nil {
			tool.invalid = true
			extractErr = errors.Join(extractErr, chatCompletionsToolCallError(int(index), typeErr))
			continue
		}

		// The type is sent with the first fragment only.
		var namePath string
		var inputPath string
		switch tool.toolType {
		case chatCompletionsToolCallTypeFunction, "":
			namePath = chatCompletionsToolCallPathFuncName
			inputPath = chatCompletionsToolCallPathFuncArgs
		case chatCompletionsToolCallTypeCustom:
			namePath = chatCompletionsToolCallPathCustomName
			inputPath = chatCompletionsToolCallPathCustomInput
		default:
			// Calls of unsupported types are skipped here and reported once when the result is built.
			continue
		}
		// Like the SDK accumulator, name and input fragments are appended.
		name, nameErr := stringField(delta, namePath)
		input, inputErr := stringField(delta, inputPath)
		_, _ = tool.name.WriteString(name)
		_, _ = tool.input.WriteString(input)
		extractErr = errors.Join(extractErr,
			chatCompletionsToolCallError(int(index), nameErr),
			chatCompletionsToolCallError(int(index), inputErr))
	}
	return extractErr
}

// result returns the facts of the applied chunks. prompt is the request's
// last user prompt, nil when absent.
func (s *chatCompletionsStream) result(prompt *string) (ResponseResult, error) {
	result := ResponseResult{ResponseError: s.responseError}
	if prompt != nil && s.msgID != "" {
		result.Prompt = &recorder.PromptUsageRecord{MsgID: s.msgID, Prompt: *prompt}
	}
	var extractErr error
	// Like the interceptor, a stream without usage records no token usage.
	if s.usage != nil {
		usage := *s.usage
		usage.MsgID = s.msgID
		usage.ProviderModel = s.model
		excludeChatCompletionsCacheTokens(&usage)
		if s.serviceTier != "" {
			usage.Metadata = recorder.Metadata{recorder.MetadataKeyServiceTier: s.serviceTier}
		}
		result.Tokens = []recorder.TokenUsageRecord{usage}
	}
	for _, tool := range s.tools {
		// The invalid fragment was reported when it was merged.
		if tool.invalid {
			continue
		}
		var args recorder.ToolArgs
		switch tool.toolType {
		case chatCompletionsToolCallTypeFunction, "":
			args = chatCompletionsFunctionArgs(tool.input.String())
		case chatCompletionsToolCallTypeCustom:
			// Custom tool input is free-form text, so it is recorded verbatim.
			args = tool.input.String()
		default:
			extractErr = errors.Join(extractErr, xerrors.Errorf("unsupported tool call type %q at index %d", tool.toolType, tool.index))
			continue
		}
		// Identity can arrive in fragments, validate when stream has ended.
		extractErr = errors.Join(extractErr, chatCompletionsToolCallError(int(tool.index),
			missingToolIdentity(tool.id, tool.name.String())))
		result.Tools = append(result.Tools, recorder.ToolUsageRecord{
			MsgID:      s.msgID,
			ToolCallID: tool.id,
			Tool:       tool.name.String(),
			Args:       args,
		})
	}
	return result, extractErr
}

// updateChatCompletionsTokenUsage sets the record's token counts from usage.
// Values are replaced since chat completions usage contains totals, not
// increments. Omitted or invalid counts keep their previous values. Input is
// set to the prompt count, see excludeChatCompletionsCacheTokens.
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
	readInt := func(path string, previous int64) int64 {
		value, err := intField(usage, path, previous)
		usageErr = errors.Join(usageErr, err)
		return value
	}
	record.Input = readInt(chatCompletionsUsagePathPromptTokens, record.Input)
	record.Output = readInt(chatCompletionsUsagePathCompletionTokens, record.Output)
	record.CacheReadInputTokens = readInt(chatCompletionsUsagePathCachedTokens, record.CacheReadInputTokens)
	record.CacheWriteInputTokens = readInt(chatCompletionsUsagePathCacheWriteTokens, record.CacheWriteInputTokens)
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

// excludeChatCompletionsCacheTokens turns the prompt count in Input into input
// tokens. The prompt count includes cache read and write tokens, which are
// priced differently, so they are excluded from input.
func excludeChatCompletionsCacheTokens(record *recorder.TokenUsageRecord) {
	record.Input = max(0, record.Input-record.CacheReadInputTokens-record.CacheWriteInputTokens)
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

// decodeChatCompletionsStreamError decodes the error event of a stream. The
// stream already returned a success status, so the error carries none. An
// error without an OpenAI error object keeps its raw value as the message.
func decodeChatCompletionsStreamError(data string, errField gjson.Result) error {
	var envelope intercept.ResponseError
	if err := json.Unmarshal([]byte(data), &envelope); err == nil && envelope.ErrorObject != nil && envelope.ErrorObject.Message != "" {
		return &envelope
	}
	return &intercept.ResponseError{ErrorObject: &shared.ErrorObject{Message: errField.String()}}
}
