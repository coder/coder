package extractors

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/openai/openai-go/v3/shared"
	"github.com/openai/openai-go/v3/shared/constant"
	"github.com/tidwall/gjson"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/responses"
	"github.com/coder/coder/v2/aibridge/recorder"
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

// responsesState holds the facts of a Responses API response.
type responsesState struct {
	msgID       string
	model       string
	serviceTier string
	// usage is the usage of the final response, empty when it has none.
	usage         gjson.Result
	output        []*responsesOutputItem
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
		// TODO: Extract streaming responses. https://linear.app/codercom/issue/AIGOV-618
		return ResponseResult{}, nil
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
	state := &responsesState{}
	applyErr := state.applyFinalResponse(response)
	result, resultErr := state.result(e.prompt)
	return result, errors.Join(applyErr, resultErr)
}

// applyFinalResponse reads the metadata, usage, error and output of a response.
func (s *responsesState) applyFinalResponse(response gjson.Result) error {
	var idErr, modelErr, tierErr error
	s.msgID, idErr = stringField(response, responsesRespPathID)
	s.model, modelErr = stringField(response, responsesRespPathModel)
	s.serviceTier, tierErr = stringField(response, responsesRespPathServiceTier)
	extractErr := errors.Join(idErr, modelErr, tierErr)
	usage := response.Get(responsesRespPathUsage)
	if usage.IsObject() {
		s.usage = usage
	} else if usage.Type != gjson.Null {
		extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected %s type: %s", responsesRespPathUsage, usage.Type))
	}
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
		if item != nil {
			s.output = append(s.output, item)
		}
	}
	return extractErr
}

// result returns the accumulated facts. prompt is the request's last user
// prompt, nil when absent.
func (s *responsesState) result(prompt *string) (ResponseResult, error) {
	result := ResponseResult{ResponseError: s.responseError}
	if prompt != nil && s.msgID != "" {
		result.Prompt = &recorder.PromptUsageRecord{MsgID: s.msgID, Prompt: *prompt}
	}
	var extractErr error
	if s.usage.Exists() {
		usage := recorder.TokenUsageRecord{MsgID: s.msgID, ProviderModel: s.model}
		if s.serviceTier != "" {
			usage.Metadata = recorder.Metadata{recorder.MetadataKeyServiceTier: s.serviceTier}
		}
		extractErr = updateResponsesTokenUsage(&usage, s.usage)
		excludeOpenAICacheTokens(&usage)
		result.Tokens = []recorder.TokenUsageRecord{usage}
	}

	for _, item := range s.output {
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
// holds totals. An invalid count is reported and left at zero.
func updateResponsesTokenUsage(record *recorder.TokenUsageRecord, usage gjson.Result) error {
	var usageErr error
	for _, path := range []string{responsesUsagePathInputDetails, responsesUsagePathOutputDetails} {
		if field := usage.Get(path); field.Type != gjson.Null && !field.IsObject() {
			usageErr = errors.Join(usageErr, xerrors.Errorf("unexpected %s type: %s", path, field.Type))
		}
	}
	readInt := func(path string) int64 {
		value, err := intField(usage, path, 0)
		usageErr = errors.Join(usageErr, err)
		return value
	}
	record.Input = readInt(responsesUsagePathInputTokens)
	record.Output = readInt(responsesUsagePathOutputTokens)
	record.CacheReadInputTokens = readInt(responsesUsagePathCachedTokens)
	record.CacheWriteInputTokens = readInt(responsesUsagePathCacheWriteTokens)
	return errors.Join(usageErr, updateExtraTokenTypes(record, usage, responsesExtraTokenTypes))
}
