package extractors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/openai/openai-go/v3/shared"
	"github.com/openai/openai-go/v3/shared/constant"
	"github.com/tidwall/gjson"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/responses"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/sse"
)

const (
	responsesRespPathID          = "id"
	responsesRespPathModel       = "model"
	responsesRespPathServiceTier = "service_tier"
	responsesRespPathStatus      = "status"
	responsesRespPathUsage       = "usage"
	responsesRespPathOutput      = "output"
	responsesRespPathError       = "error"

	responsesStatusFailed = "failed"

	// Paths relative to an output item.
	responsesItemPathID        = "id"
	responsesItemPathType      = "type"
	responsesItemPathCallID    = "call_id"
	responsesItemPathName      = "name"
	responsesItemPathArguments = "arguments"
	responsesItemPathInput     = "input"
	responsesItemPathSummary   = "summary"
	responsesItemPathRole      = "role"
	responsesItemPathPhase     = "phase"
	responsesItemPathContent   = "content"

	// Paths relative to a reasoning summary or message content part.
	responsesPartPathType = "type"
	responsesPartPathText = "text"

	// Paths relative to the usage object.
	responsesUsagePathInputTokens      = "input_tokens"
	responsesUsagePathOutputTokens     = "output_tokens"
	responsesUsagePathTotalTokens      = "total_tokens"
	responsesUsagePathInputDetails     = "input_tokens_details"
	responsesUsagePathOutputDetails    = "output_tokens_details"
	responsesUsagePathCachedTokens     = "input_tokens_details.cached_tokens"      //nolint:gosec // G101: JSON path, not a credential.
	responsesUsagePathCacheWriteTokens = "input_tokens_details.cache_write_tokens" //nolint:gosec // G101: JSON path, not a credential.
	responsesUsagePathReasoningTokens  = "output_tokens_details.reasoning_tokens"  //nolint:gosec // G101: JSON path, not a credential.

	// Paths relative to an error object or error event.
	responsesErrorPathCode    = "code"
	responsesErrorPathMessage = "message"
	responsesErrorPathParam   = "param"
	responsesErrorPathType    = "type"

	// Paths relative to a stream event.
	responsesEventPathType        = "type"
	responsesEventPathResponse    = "response"
	responsesEventPathItem        = "item"
	responsesEventPathOutputIndex = "output_index"

	// responsesEventPrefix starts the type of every Responses API stream
	// event except error.
	responsesEventPrefix = "response."
	// responsesPhaseCommentary marks an assistant message that the model
	// sends instead of a reasoning summary.
	responsesPhaseCommentary = "commentary"
	// responsesItemTypeComputerCall has no SDK constant.
	responsesItemTypeComputerCall = "computer_call"
)

// Output item and content part types.
var (
	responsesItemTypeFunctionCall   = string(constant.ValueOf[constant.FunctionCall]())
	responsesItemTypeCustomToolCall = string(constant.ValueOf[constant.CustomToolCall]())
	responsesItemTypeReasoning      = string(constant.ValueOf[constant.Reasoning]())
	responsesItemTypeMessage        = string(constant.ValueOf[constant.Message]())

	responsesPartTypeSummaryText = string(constant.ValueOf[constant.SummaryText]())
	responsesPartTypeOutputText  = string(constant.ValueOf[constant.OutputText]())
	responsesRoleAssistant       = string(constant.ValueOf[constant.Assistant]())
)

// responsesBuiltinToolTypes are the types of built-in tool calls. Like the
// interceptor, they are recorded without arguments: they carry no uniform
// arguments, and usually no name.
var responsesBuiltinToolTypes = []string{
	string(constant.ValueOf[constant.WebSearchCall]()),
	responsesItemTypeComputerCall,
	string(constant.ValueOf[constant.LocalShellCall]()),
	string(constant.ValueOf[constant.ShellCall]()),
	string(constant.ValueOf[constant.ApplyPatchCall]()),
	string(constant.ValueOf[constant.CodeInterpreterCall]()),
	string(constant.ValueOf[constant.McpCall]()),
	string(constant.ValueOf[constant.FileSearchCall]()),
	string(constant.ValueOf[constant.ImageGenerationCall]()),
}

// responsesExtraTokenTypes maps the token usage extra types to the usage paths
// they are read from.
var responsesExtraTokenTypes = []extraTokenType{
	{key: "output_reasoning", path: responsesUsagePathReasoningTokens},
	{key: "total_tokens", path: responsesUsagePathTotalTokens},
}

// Stream event types.
var (
	responsesEventCreated    = string(constant.ValueOf[constant.ResponseCreated]())
	responsesEventInProgress = string(constant.ValueOf[constant.ResponseInProgress]())
	responsesEventQueued     = string(constant.ValueOf[constant.ResponseQueued]())
	responsesEventCompleted  = string(constant.ValueOf[constant.ResponseCompleted]())
	responsesEventFailed     = string(constant.ValueOf[constant.ResponseFailed]())
	responsesEventIncomplete = string(constant.ValueOf[constant.ResponseIncomplete]())
	responsesEventError      = string(constant.ValueOf[constant.Error]())

	responsesEventItemAdded = string(constant.ValueOf[constant.ResponseOutputItemAdded]())
	responsesEventItemDone  = string(constant.ValueOf[constant.ResponseOutputItemDone]())
)

// responsesExtractor extracts recording facts from OpenAI Responses API
// traffic.
type responsesExtractor struct {
	logger slog.Logger

	// prompt is the last user prompt in the request, nil when absent. It is
	// recorded once response ID is known (PromptUsageRecord.MsgID).
	prompt *string
	// streaming reports whether the request asked for a streamed response.
	// Used as fallback, response metadata has priority.
	streaming bool
}

// responsesOutputItem holds the recorded fields of one output item.
type responsesOutputItem struct {
	// outputIndex is the item's position in the response output.
	outputIndex int64
	itemType    string
	id          string
	callID      string
	name        string
	// input holds the function call arguments or the custom tool call input.
	input string
	// commentary reports an assistant message in the commentary phase, whose
	// texts are recorded as thoughts.
	commentary bool
	// texts holds the reasoning summary texts, or the output texts of a
	// commentary message.
	texts []string
}

// responsesState accumulates the facts of a Responses API response, from one
// Response object or from the events of a stream.
type responsesState struct {
	msgID       string
	model       string
	serviceTier string
	// usage holds the last valid value of each reported token count.
	// Cached tokens are removed from Input when constructing the result.
	usage *recorder.TokenUsageRecord
	// items holds the latest snapshot of each output item.
	items         []*responsesOutputItem
	responseError error
}

// NewResponses returns an [Extractor] for one OpenAI Responses API request.
func NewResponses(logger slog.Logger) Extractor {
	return &responsesExtractor{logger: logger}
}

func (e *responsesExtractor) ExtractRequest(ctx context.Context, reqBody []byte, start *recorder.InterceptionRecord) error {
	payload, err := responses.NewRequestPayload(reqBody)
	if err != nil {
		return xerrors.Errorf("parse responses request: %w", err)
	}
	start.Model = payload.Model()
	start.CorrelatingToolCallID = payload.CorrelatingToolCallID()
	e.streaming = payload.Stream()

	prompt, found, err := payload.LastUserPrompt(ctx, e.logger)
	if err != nil {
		return xerrors.Errorf("read last user prompt: %w", err)
	}
	if found {
		e.prompt = &prompt
	}
	return nil
}

// RewriteRequest returns reqBody unchanged: Responses API responses carry
// every recorded fact by default.
func (*responsesExtractor) RewriteRequest(reqBody []byte) ([]byte, error) {
	return reqBody, nil
}

func (e *responsesExtractor) ExtractResponse(ctx context.Context, statusCode int, header http.Header, body []byte) (ResponseResult, error) {
	if body == nil {
		return ResponseResult{}, nil
	}
	// Error responses carry an error envelope whatever the request asked for.
	if statusCode >= http.StatusBadRequest {
		return ResponseResult{ResponseError: decodeOpenAIHTTPError(statusCode, body)}, nil
	}
	// The response content type takes precedence over the request's stream
	// flag.
	streaming, err := streamingFromContentType(header)
	if err != nil {
		e.logger.Debug(ctx, "failed to determine response format; using request stream flag", slog.F("content_type", header.Get("Content-Type")), slog.Error(err))
		streaming = e.streaming
	}
	if streaming {
		return e.extractStreaming(ctx, body)
	}
	return e.extractBlocking(body)
}

// extractBlocking extracts facts from a JSON Response.
func (e *responsesExtractor) extractBlocking(body []byte) (ResponseResult, error) {
	if !json.Valid(body) {
		return ResponseResult{}, xerrors.New("decode responses response: invalid JSON")
	}
	response := gjson.ParseBytes(body)
	if !response.IsObject() {
		return ResponseResult{}, xerrors.New("decode responses response: expected response object")
	}
	var state responsesState
	applyErr := state.applyFinalResponse(response)
	result, resultErr := state.result(e.prompt)
	return result, errors.Join(applyErr, resultErr)
}

// applyResponse applies the metadata and any reported usage of a Response
// object.
func (s *responsesState) applyResponse(response gjson.Result) error {
	id, idErr := stringField(response, responsesRespPathID)
	if id != "" {
		s.msgID = id
	}
	model, modelErr := stringField(response, responsesRespPathModel)
	if model != "" {
		s.model = model
	}
	serviceTier, tierErr := stringField(response, responsesRespPathServiceTier)
	if serviceTier != "" {
		s.serviceTier = serviceTier
	}
	var usageErr error
	if usage := response.Get(responsesRespPathUsage); usage.IsObject() {
		if s.usage == nil {
			s.usage = &recorder.TokenUsageRecord{}
		}
		usageErr = updateResponsesTokenUsage(s.usage, usage)
	} else if usage.Type != gjson.Null {
		usageErr = xerrors.Errorf("unexpected %s type: %s", responsesRespPathUsage, usage.Type)
	}
	return errors.Join(idErr, modelErr, tierErr, usageErr)
}

// applyFinalResponse applies a blocking response, or the response of a
// stream's final event, which also carries the error and the output.
func (s *responsesState) applyFinalResponse(response gjson.Result) error {
	extractErr := s.applyResponse(response)
	responseErr, decodeErr := decodeResponsesError(response.Get(responsesRespPathError))
	extractErr = errors.Join(extractErr, decodeErr)
	if responseErr != nil {
		s.responseError = responseErr
	}
	status, statusErr := stringField(response, responsesRespPathStatus)
	extractErr = errors.Join(extractErr, statusErr)
	if status == responsesStatusFailed && s.responseError == nil {
		s.responseError = &intercept.ResponseError{ErrorObject: &shared.ErrorObject{Message: `response status "failed"`}}
	}
	output := response.Get(responsesRespPathOutput)
	if output.Type != gjson.Null && !output.IsArray() {
		return errors.Join(extractErr, xerrors.Errorf("unexpected %s type: %s", responsesRespPathOutput, output.Type))
	}
	for index, raw := range output.Array() {
		item, err := parseResponsesOutputItem(int64(index), raw)
		extractErr = errors.Join(extractErr, err)
		if item == nil {
			continue
		}
		if pos := slices.IndexFunc(s.items, item.sameIdentity); pos >= 0 {
			s.items[pos] = item
		} else {
			s.items = append(s.items, item)
		}
	}
	return extractErr
}

// sameIdentity reports whether other refers to the same output item as item,
// matching by non-empty ID or, when either lacks an ID, by non-empty call ID
// of the same item type.
func (item *responsesOutputItem) sameIdentity(other *responsesOutputItem) bool {
	if item.id != "" && other.id != "" {
		return other.id == item.id
	}
	return item.callID != "" && other.callID == item.callID && other.itemType == item.itemType
}

// applyOutputItem records a streamed item at its output index, replacing any
// earlier snapshot at that index. An item that cannot be read replaces nothing.
func (s *responsesState) applyOutputItem(index int64, raw gjson.Result) error {
	item, err := parseResponsesOutputItem(index, raw)
	if item == nil {
		return err
	}
	if pos := slices.IndexFunc(s.items, func(it *responsesOutputItem) bool { return it.outputIndex == index }); pos >= 0 {
		s.items[pos] = item
	} else {
		s.items = append(s.items, item)
	}
	return err
}

// result returns the accumulated facts. prompt is the request's last user
// prompt, nil when absent.
func (s *responsesState) result(prompt *string) (ResponseResult, error) {
	result := ResponseResult{ResponseError: s.responseError}
	if prompt != nil && s.msgID != "" {
		result.Prompt = &recorder.PromptUsageRecord{MsgID: s.msgID, Prompt: *prompt}
	}
	if s.usage != nil {
		usage := *s.usage
		usage.MsgID = s.msgID
		usage.ProviderModel = s.model
		if s.serviceTier != "" {
			usage.Metadata = recorder.Metadata{recorder.MetadataKeyServiceTier: s.serviceTier}
		}
		excludeOpenAICacheTokens(&usage)
		result.Tokens = []recorder.TokenUsageRecord{usage}
	}

	var extractErr error
	for _, item := range s.items {
		tool, thoughts, err := item.facts(s.msgID)
		extractErr = errors.Join(extractErr, err)
		if tool != nil {
			result.Tools = append(result.Tools, *tool)
		}
		result.Thoughts = append(result.Thoughts, thoughts...)
	}
	return result, extractErr
}

// facts returns the tool call or the thoughts an output item records. Other
// item types record nothing.
func (item *responsesOutputItem) facts(msgID string) (*recorder.ToolUsageRecord, []recorder.ModelThoughtRecord, error) {
	tool := &recorder.ToolUsageRecord{MsgID: msgID, ItemID: item.id, ToolCallID: item.callID, Tool: item.name}
	switch {
	case item.itemType == responsesItemTypeFunctionCall:
		tool.Args = openAIFunctionArgs(item.input)
	case item.itemType == responsesItemTypeCustomToolCall:
		// Custom tool input is free-form text, so it is recorded verbatim.
		tool.Args = item.input
	case slices.Contains(responsesBuiltinToolTypes, item.itemType):
		if tool.Tool == "" {
			tool.Tool = item.itemType
		}
		return tool, nil, nil
	case item.itemType == responsesItemTypeReasoning:
		return nil, responsesThoughts(item.texts, recorder.ThoughtSourceReasoningSummary), nil
	case item.itemType == responsesItemTypeMessage && item.commentary:
		return nil, responsesThoughts(item.texts, recorder.ThoughtSourceCommentary), nil
	default:
		return nil, nil, nil
	}
	return tool, nil, responsesOutputItemError(item.outputIndex, missingToolIdentity(tool.ToolCallID, tool.Tool))
}

// responsesThoughts returns a thought for each text.
func responsesThoughts(texts []string, source string) []recorder.ModelThoughtRecord {
	var thoughts []recorder.ModelThoughtRecord
	for _, text := range texts {
		thoughts = append(thoughts, recorder.ModelThoughtRecord{
			Content:  text,
			Metadata: recorder.Metadata{"source": source},
		})
	}
	return thoughts
}

// parseResponsesOutputItem reads the recorded fields of the output item at
// index. An item with an invalid type is reported and not returned: the type
// selects the other fields.
func parseResponsesOutputItem(index int64, raw gjson.Result) (*responsesOutputItem, error) {
	if !raw.IsObject() {
		return nil, responsesOutputItemError(index, xerrors.New("expected object"))
	}
	itemType, err := stringField(raw, responsesItemPathType)
	if err == nil && itemType == "" {
		err = xerrors.New("missing type")
	}
	if err != nil {
		return nil, responsesOutputItemError(index, err)
	}
	var extractErr error
	readString := func(path string) string {
		value, err := stringField(raw, path)
		extractErr = errors.Join(extractErr, responsesOutputItemError(index, err))
		return value
	}
	readTexts := func(path, partType string) []string {
		texts, err := responsesTexts(raw.Get(path), path, partType)
		extractErr = errors.Join(extractErr, responsesOutputItemError(index, err))
		return texts
	}
	item := &responsesOutputItem{
		outputIndex: index,
		itemType:    itemType,
		id:          readString(responsesItemPathID),
		callID:      readString(responsesItemPathCallID),
		name:        readString(responsesItemPathName),
	}
	switch itemType {
	case responsesItemTypeFunctionCall:
		item.input = readString(responsesItemPathArguments)
	case responsesItemTypeCustomToolCall:
		item.input = readString(responsesItemPathInput)
	case responsesItemTypeReasoning:
		item.texts = readTexts(responsesItemPathSummary, responsesPartTypeSummaryText)
	case responsesItemTypeMessage:
		// The SDK has no phase field, so it is read from the raw item.
		role := readString(responsesItemPathRole)
		phase := readString(responsesItemPathPhase)
		item.commentary = role == responsesRoleAssistant && phase == responsesPhaseCommentary
		if item.commentary {
			item.texts = readTexts(responsesItemPathContent, responsesPartTypeOutputText)
		}
	}
	return item, extractErr
}

// responsesTexts returns the non-empty texts of the parts of partType. An
// invalid part is reported and skipped.
func responsesTexts(parts gjson.Result, path string, partType string) ([]string, error) {
	if parts.Type != gjson.Null && !parts.IsArray() {
		return nil, xerrors.Errorf("unexpected %s type: %s", path, parts.Type)
	}
	var texts []string
	var extractErr error
	for index, part := range parts.Array() {
		kind := part.Get(responsesPartPathType)
		if kind.Type != gjson.String || kind.Str == "" {
			extractErr = errors.Join(extractErr, xerrors.Errorf("%s part at index %d: expected non-empty string type", path, index))
			continue
		}
		// Other parts, such as refusals, are not recorded.
		if kind.Str != partType {
			continue
		}
		text, err := stringField(part, responsesPartPathText)
		if err != nil {
			extractErr = errors.Join(extractErr, xerrors.Errorf("%s part at index %d: %w", path, index, err))
		}
		if text != "" {
			texts = append(texts, text)
		}
	}
	return texts, extractErr
}

// responsesOutputItemError adds the output index to an item error, nil when
// err is nil.
func responsesOutputItemError(index int64, err error) error {
	if err == nil {
		return nil
	}
	return xerrors.Errorf("output item at index %d: %w", index, err)
}

// extractStreaming records facts up to the first terminal event. A truncated
// stream still contributes the output items received before it ended.
func (e *responsesExtractor) extractStreaming(ctx context.Context, body []byte) (ResponseResult, error) {
	parser := sse.NewParser()
	var extractErr error
	if err := parser.Parse(bytes.NewReader(body)); err != nil {
		extractErr = xerrors.Errorf("parse responses stream: %w", err)
	}

	var state responsesState
	// terminal is the event that ended the stream, empty while it goes on.
	var terminal string
	var trailing int
	for _, event := range parser.Events() {
		done := strings.HasPrefix(event.Data, chatCompletionsStreamDone)
		switch {
		// Keepalives are ignored, and so is the [DONE] that OpenAI-compatible
		// providers send after the final event.
		case event.Type == sse.EventTypePing, done && terminal != "":
		case terminal != "":
			trailing++
		case done:
			terminal = chatCompletionsStreamDone
		default:
			var err error
			terminal, err = e.applyEvent(ctx, &state, event)
			extractErr = errors.Join(extractErr, err)
		}
	}
	if trailing > 0 {
		extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected events after %s: %d", terminal, trailing))
	}

	result, resultErr := state.result(e.prompt)
	extractErr = errors.Join(extractErr, resultErr)
	if terminal == "" {
		extractErr = errors.Join(extractErr, xerrors.New("responses stream ended without a final event"))
	}
	return result, extractErr
}

// applyEvent applies one stream event. It returns the event type when the
// event ends the stream, empty otherwise.
func (e *responsesExtractor) applyEvent(ctx context.Context, state *responsesState, event sse.Event) (string, error) {
	data := gjson.Parse(event.Data)
	valid := gjson.Valid(event.Data)
	object := valid && data.IsObject()
	var responseErr *intercept.ResponseError
	var extractErr error
	if object {
		responseErr, extractErr = decodeResponsesError(data.Get(responsesRespPathError))
	}
	switch {
	// An OpenAI error envelope, which any event can carry.
	case responseErr != nil:
	// An error event without an envelope, or a Gemini error array. The error
	// is read from the event's own fields, or is its raw data.
	case event.Type == sse.EventTypeError,
		object && data.Get(responsesEventPathType).Str == responsesEventError,
		valid && data.IsArray() && data.Get("0."+responsesRespPathError).IsObject():
		if object {
			var err error
			responseErr, err = decodeResponsesError(data)
			extractErr = errors.Join(extractErr, err)
		}
		if responseErr == nil {
			responseErr = &intercept.ResponseError{ErrorObject: &shared.ErrorObject{Message: event.Data}}
		} else if responseErr.ErrorObject.Type == responsesEventError {
			// The type of an error event is not an error category.
			responseErr.ErrorObject.Type = ""
		}
	case !object:
		return "", xerrors.New("event is not a JSON object")
	default:
		terminal, err := e.applyResponseEvent(ctx, state, data)
		return terminal, errors.Join(extractErr, err)
	}
	state.responseError = responseErr
	return responsesEventError, extractErr
}

// applyResponseEvent applies an event of the response. Like applyEvent, it
// returns the event type when the event ends the stream.
func (e *responsesExtractor) applyResponseEvent(ctx context.Context, state *responsesState, data gjson.Result) (string, error) {
	eventType, err := stringField(data, responsesEventPathType)
	if err != nil {
		return "", err
	}
	switch eventType {
	case responsesEventCreated, responsesEventInProgress, responsesEventQueued,
		responsesEventCompleted, responsesEventFailed, responsesEventIncomplete:
		response := data.Get(responsesEventPathResponse)
		if !response.IsObject() {
			err := xerrors.Errorf("unexpected %s response type: %s", eventType, response.Type)
			if eventType == responsesEventFailed {
				state.responseError = &intercept.ResponseError{ErrorObject: &shared.ErrorObject{Message: data.Raw}}
				return eventType, err
			}
			return "", err
		}
		// An event with an invalid ID or of another response is skipped, so
		// it never ends the stream.
		id, err := stringField(response, responsesRespPathID)
		if err != nil {
			return "", err
		}
		if id != "" && state.msgID != "" && id != state.msgID {
			return "", xerrors.Errorf("unexpected event of response %q in stream of %q", id, state.msgID)
		}
		if eventType != responsesEventCompleted && eventType != responsesEventFailed && eventType != responsesEventIncomplete {
			return "", state.applyResponse(response)
		}
		err = state.applyFinalResponse(response)
		if eventType == responsesEventFailed && state.responseError == nil {
			state.responseError = &intercept.ResponseError{ErrorObject: &shared.ErrorObject{Message: `response status "failed"`}}
		}
		if eventType == responsesEventCompleted {
			// Clients read items from the stream, so upstream may leave them
			// out of the completed output. They stay recorded.
			if omitted := len(state.items) - len(response.Get(responsesRespPathOutput).Array()); omitted > 0 {
				e.logger.Debug(ctx, "completed response omits streamed output items", slog.F("count", omitted))
			}
		}
		return eventType, err
	// Items are read from these snapshots, not from their delta events: a
	// stream cut inside an item keeps the item as it was added.
	case responsesEventItemAdded, responsesEventItemDone:
		index, err := intField(data, responsesEventPathOutputIndex, -1)
		if err == nil && index < 0 {
			err = xerrors.Errorf("missing or negative %s", responsesEventPathOutputIndex)
		}
		if err != nil {
			return "", xerrors.Errorf("decode %s event: %w", eventType, err)
		}
		return "", state.applyOutputItem(index, data.Get(responsesEventPathItem))
	}
	// Other response events, such as deltas and hosted tool progress, carry
	// no recorded facts. New ones may be added.
	if strings.HasPrefix(eventType, responsesEventPrefix) {
		return "", nil
	}
	return "", xerrors.Errorf("unexpected responses event type %q", eventType)
}

// decodeResponsesError decodes an error value. It is evidence of an upstream
// failure, and returned, when it is a non-empty string or an object with a
// message, code or type. Any other non-null value is only reported.
func decodeResponsesError(errField gjson.Result) (*intercept.ResponseError, error) {
	if !errField.IsObject() {
		var responseErr *intercept.ResponseError
		var extractErr error
		if errField.Str != "" {
			responseErr = &intercept.ResponseError{ErrorObject: &shared.ErrorObject{Message: errField.Str}}
		}
		if errField.Type != gjson.Null {
			extractErr = xerrors.Errorf("unexpected %s type: %s", responsesRespPathError, errField.Type)
		}
		return responseErr, extractErr
	}
	message, messageErr := stringField(errField, responsesErrorPathMessage)
	code, codeErr := stringField(errField, responsesErrorPathCode)
	param, paramErr := stringField(errField, responsesErrorPathParam)
	errType, typeErr := stringField(errField, responsesErrorPathType)
	extractErr := errors.Join(messageErr, codeErr, paramErr, typeErr)
	if message == "" {
		if code == "" && errType == "" && extractErr == nil {
			return nil, xerrors.Errorf("unexpected %s object: no message, code or type", responsesRespPathError)
		}
		message = errField.Raw
	}
	return &intercept.ResponseError{ErrorObject: &shared.ErrorObject{
		Code:    code,
		Message: message,
		Param:   param,
		Type:    errType,
	}}, extractErr
}

// updateResponsesTokenUsage sets the record's token counts from usage, which
// holds totals. Omitted or invalid counts keep their previous values. Input is
// set to the total input count, see excludeOpenAICacheTokens.
func updateResponsesTokenUsage(record *recorder.TokenUsageRecord, usage gjson.Result) error {
	var usageErr error
	for _, path := range []string{responsesUsagePathInputDetails, responsesUsagePathOutputDetails} {
		if field := usage.Get(path); field.Type != gjson.Null && !field.IsObject() {
			usageErr = errors.Join(usageErr, xerrors.Errorf("unexpected %s type: %s", path, field.Type))
		}
	}
	readInt := func(path string, previous int64) int64 {
		value, err := intField(usage, path, previous)
		usageErr = errors.Join(usageErr, err)
		return value
	}
	record.Input = readInt(responsesUsagePathInputTokens, record.Input)
	record.Output = readInt(responsesUsagePathOutputTokens, record.Output)
	record.CacheReadInputTokens = readInt(responsesUsagePathCachedTokens, record.CacheReadInputTokens)
	record.CacheWriteInputTokens = readInt(responsesUsagePathCacheWriteTokens, record.CacheWriteInputTokens)
	return errors.Join(usageErr, updateExtraTokenTypes(record, usage, responsesExtraTokenTypes))
}
