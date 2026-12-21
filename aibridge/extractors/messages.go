package extractors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/shared"
	"github.com/anthropics/anthropic-sdk-go/shared/constant"
	"github.com/tidwall/gjson"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/intercept/messages"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/sse"
)

const (
	messagesRespPathID      = "id"
	messagesRespPathModel   = "model"
	messagesRespPathContent = "content"
	messagesRespPathUsage   = "usage"

	// Fields relative to a content block.
	messagesRespFieldID       = "id"
	messagesRespFieldType     = "type"
	messagesRespFieldName     = "name"
	messagesRespFieldInput    = "input"
	messagesRespFieldThinking = "thinking"

	// Paths relative to the usage object.
	messagesUsagePathInputTokens           = "input_tokens"
	messagesUsagePathOutputTokens          = "output_tokens"
	messagesUsagePathCacheReadInputTokens  = "cache_read_input_tokens"
	messagesUsagePathCacheWriteInputTokens = "cache_creation_input_tokens"
	messagesUsagePathServiceTier           = "service_tier"
	messagesUsagePathServerToolUse         = "server_tool_use"
	messagesUsagePathCacheCreation         = "cache_creation"
	messagesUsagePathWebSearchRequests     = "server_tool_use.web_search_requests"
	messagesUsagePathEphemeral1hInput      = "cache_creation.ephemeral_1h_input_tokens"
	messagesUsagePathEphemeral5mInput      = "cache_creation.ephemeral_5m_input_tokens"

	// Paths relative to a stream event.
	messagesEventPathMessage      = "message"
	messagesEventPathIndex        = "index"
	messagesEventPathContentBlock = "content_block"
	messagesEventPathDelta        = "delta"
	messagesEventPathUsage        = "usage"

	// Fields relative to a content block delta.
	messagesDeltaFieldType        = "type"
	messagesDeltaFieldPartialJSON = "partial_json"
	messagesDeltaFieldThinking    = "thinking"
)

// Content block types.
var (
	messagesRespTypeThinking      = string(constant.ValueOf[constant.Thinking]())
	messagesRespTypeToolUse       = string(constant.ValueOf[constant.ToolUse]())
	messagesRespTypeServerToolUse = string(constant.ValueOf[constant.ServerToolUse]())
	messagesRespTypeMCPToolUse    = string(constant.ValueOf[constant.MCPToolUse]())
)

// Stream event and content block delta types.
var (
	messagesEventMessageStart      = string(constant.ValueOf[constant.MessageStart]())
	messagesEventMessageDelta      = string(constant.ValueOf[constant.MessageDelta]())
	messagesEventMessageStop       = string(constant.ValueOf[constant.MessageStop]())
	messagesEventContentBlockStart = string(constant.ValueOf[constant.ContentBlockStart]())
	messagesEventContentBlockDelta = string(constant.ValueOf[constant.ContentBlockDelta]())
	messagesEventContentBlockStop  = string(constant.ValueOf[constant.ContentBlockStop]())

	messagesDeltaTypeInputJSON = string(constant.ValueOf[constant.InputJSONDelta]())
	messagesDeltaTypeThinking  = string(constant.ValueOf[constant.ThinkingDelta]())
)

// messagesExtraTokenTypes maps the token usage extra types to the usage paths
// they are read from.
var messagesExtraTokenTypes = []extraTokenType{
	{key: "web_search_requests", path: messagesUsagePathWebSearchRequests},
	{key: "cache_ephemeral_1h_input", path: messagesUsagePathEphemeral1hInput},
	{key: "cache_ephemeral_5m_input", path: messagesUsagePathEphemeral5mInput},
}

// messagesExtractor extracts recording facts from Anthropic Messages API
// traffic.
type messagesExtractor struct {
	logger slog.Logger

	// prompt is the last user prompt in the request, nil when absent. It is
	// recorded once response message ID is known (PromptUsageRecord.MsgID).
	prompt *string
	// streaming reports whether the request asked for a streamed response.
	// Used as fallback, response metadata has priority.
	streaming bool
}

// messagesStreamBlock holds the facts of one streamed content block.
type messagesStreamBlock struct {
	blockType  string
	toolCallID string
	toolName   string
	toolInput  []byte
	thinking   strings.Builder
}

// messagesStream accumulates the facts of a Messages SSE stream.
type messagesStream struct {
	started       bool
	msgID         string
	model         string
	usage         *recorder.TokenUsageRecord
	responseError error
	blocks        []*messagesStreamBlock // blocks preserves order.
	blocksByIndex map[int64]*messagesStreamBlock
}

// NewMessages returns an [Extractor] for one Anthropic Messages API request.
func NewMessages(logger slog.Logger) Extractor {
	return &messagesExtractor{logger: logger}
}

func (e *messagesExtractor) ExtractRequest(_ context.Context, reqBody []byte, start *recorder.InterceptionRecord) error {
	payload, err := messages.NewRequestPayload(reqBody)
	if err != nil {
		return xerrors.Errorf("parse messages request: %w", err)
	}
	start.Model = payload.Model()
	start.CorrelatingToolCallID = payload.CorrelatingToolCallID()
	e.streaming = payload.Stream()

	prompt, found, err := payload.LastUserPrompt()
	if err != nil {
		return xerrors.Errorf("read last user prompt: %w", err)
	}
	if found {
		e.prompt = &prompt
	}
	return nil
}

// RewriteRequest returns reqBody unchanged: Messages responses carry every
// recorded fact by default.
func (*messagesExtractor) RewriteRequest(reqBody []byte) ([]byte, error) {
	return reqBody, nil
}

func (e *messagesExtractor) ExtractResponse(ctx context.Context, statusCode int, header http.Header, body []byte) (ResponseResult, error) {
	// No upstream response was accepted, so there is nothing to extract.
	if body == nil {
		return ResponseResult{}, nil
	}
	// Error responses carry an error envelope whatever the request asked for.
	if statusCode >= http.StatusBadRequest {
		return ResponseResult{ResponseError: decodeMessagesError(statusCode, body)}, nil
	}
	// The response content type takes precedence over the request's stream
	// flag.
	streaming, err := streamingFromContentType(header)
	if err != nil {
		e.logger.Debug(ctx, "failed to determine response format; using request stream flag", slog.F("content_type", header.Get("Content-Type")), slog.Error(err))
		streaming = e.streaming
	}
	if streaming {
		return e.extractStreaming(body)
	}
	return e.extractBlocking(body)
}

// extractBlocking extracts facts from a JSON Message response.
func (e *messagesExtractor) extractBlocking(body []byte) (ResponseResult, error) {
	if !json.Valid(body) {
		return ResponseResult{}, xerrors.New("decode messages response: invalid JSON")
	}
	msg := gjson.ParseBytes(body)
	if !msg.IsObject() {
		return ResponseResult{}, xerrors.New("decode messages response: expected response object")
	}

	msgID, idErr := stringField(msg, messagesRespPathID)
	providerModel, modelErr := stringField(msg, messagesRespPathModel)
	extractErr := errors.Join(idErr, modelErr)
	var result ResponseResult
	if e.prompt != nil && msgID != "" {
		result.Prompt = &recorder.PromptUsageRecord{MsgID: msgID, Prompt: *e.prompt}
	}
	if usage := msg.Get(messagesRespPathUsage); usage.IsObject() {
		record := recorder.TokenUsageRecord{MsgID: msgID, ProviderModel: providerModel}
		extractErr = errors.Join(extractErr, updateMessagesTokenUsage(&record, usage))
		result.Tokens = []recorder.TokenUsageRecord{record}
	} else if usage.Type != gjson.Null {
		extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected %s type: %s", messagesRespPathUsage, usage.Type))
	}

	content := msg.Get(messagesRespPathContent)
	if content.Type != gjson.Null && !content.IsArray() {
		return result, errors.Join(extractErr, xerrors.Errorf("unexpected content type: %s", content.Type))
	}
	for index, block := range content.Array() {
		if !block.IsObject() {
			extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected content block at index %d: expected object", index))
			continue
		}
		blockType, typeErr := stringField(block, messagesRespFieldType)
		if typeErr != nil {
			extractErr = errors.Join(extractErr, typeErr)
			continue
		}
		switch blockType {
		case messagesRespTypeThinking:
			thinking, thinkingErr := stringField(block, messagesRespFieldThinking)
			extractErr = errors.Join(extractErr, thinkingErr)
			if thinking != "" {
				result.Thoughts = append(result.Thoughts, recorder.ModelThoughtRecord{
					Content:  thinking,
					Metadata: recorder.Metadata{"source": recorder.ThoughtSourceThinking},
				})
			}
		case messagesRespTypeToolUse, messagesRespTypeServerToolUse, messagesRespTypeMCPToolUse:
			// A tool call with an invalid or missing id or name is recorded
			// as received and reported.
			toolCallID, toolName, identityErr := messagesToolIdentity(block, int64(index))
			extractErr = errors.Join(extractErr, identityErr)
			var args json.RawMessage
			if input := block.Get(messagesRespFieldInput); input.Type != gjson.Null {
				args = json.RawMessage(input.Raw)
			}
			result.Tools = append(result.Tools, recorder.ToolUsageRecord{
				MsgID:      msgID,
				ToolCallID: toolCallID,
				Tool:       toolName,
				Args:       args,
			})
		}
	}
	return result, extractErr
}

// extractStreaming extracts facts from a Messages SSE stream. It only reads the
// data needed for recording. It stops at message_stop or at the first error event.
// Unlike the Anthropic SDK, which reads on after message_stop and fails on a later
// error event, events after the end are dropped and reported as error.
// Unknown and malformed events are skipped and reported.
func (e *messagesExtractor) extractStreaming(body []byte) (ResponseResult, error) {
	parser := sse.NewParser()
	var extractErr error
	if err := parser.Parse(bytes.NewReader(body)); err != nil {
		extractErr = xerrors.Errorf("parse messages stream: %w", err)
	}

	events := parser.Events()
	stream := &messagesStream{blocksByIndex: make(map[int64]*messagesStreamBlock)}
	var starts, stops, trailing int
	// terminal is the event that ended the stream, empty while it goes on.
	var terminal string
	for _, event := range events {
		if event.Type == sse.EventTypePing {
			continue
		}
		if terminal != "" {
			trailing++
			continue
		}
		switch event.Type {
		case sse.EventTypeError:
			stream.responseError = decodeMessagesStreamError(event.Data)
			terminal = event.Type
			continue
		case messagesEventMessageStart, messagesEventMessageStop:
			// A malformed boundary is not a boundary.
			if _, err := messagesEventData(event); err != nil {
				extractErr = errors.Join(extractErr, err)
				continue
			}
			if event.Type == messagesEventMessageStop {
				stops++
				terminal = event.Type
				continue
			}
			starts++
		}
		// Don't merge another message's usage or tool calls into the first
		// message's record.
		if starts > 1 {
			continue
		}
		var err error
		switch event.Type {
		case messagesEventMessageStart:
			err = stream.messageStart(event)
		case messagesEventMessageDelta:
			err = stream.messageDelta(event)
		case messagesEventContentBlockStart:
			err = stream.contentBlockStart(event)
		case messagesEventContentBlockDelta:
			err = stream.contentBlockDelta(event)
		case messagesEventContentBlockStop:
			// No recording facts.
		default:
			err = xerrors.Errorf("unexpected messages event type %q", event.Type)
		}
		extractErr = errors.Join(extractErr, err)
	}
	if trailing > 0 {
		extractErr = errors.Join(extractErr, xerrors.Errorf("unexpected events after %s: %d", terminal, trailing))
	}

	result := stream.result(e.prompt)
	// An upstream error can terminate the stream before either boundary.
	if result.ResponseError != nil && starts <= 1 {
		return result, extractErr
	}
	if starts != 1 || stops != 1 {
		extractErr = errors.Join(extractErr, xerrors.Errorf("expected one message_start and one message_stop: message_start=%d, message_stop=%d", starts, stops))
	}
	return result, extractErr
}

// messageStart captures the message id, model and initial usage.
func (s *messagesStream) messageStart(event sse.Event) error {
	data, err := messagesEventData(event)
	if err != nil {
		return err
	}
	// A malformed message still starts the message that message_delta updates.
	s.started = true
	msg := data.Get(messagesEventPathMessage)
	if !msg.IsObject() {
		return xerrors.Errorf("unexpected %s message type: %s", event.Type, msg.Type)
	}
	var idErr, modelErr error
	s.msgID, idErr = stringField(msg, messagesRespPathID)
	s.model, modelErr = stringField(msg, messagesRespPathModel)
	usageErr := s.updateUsage(msg.Get(messagesRespPathUsage))
	return errors.Join(idErr, modelErr, usageErr)
}

// messageDelta updates the message's cumulative usage.
func (s *messagesStream) messageDelta(event sse.Event) error {
	data, err := messagesEventData(event)
	if err != nil {
		return err
	}
	if !s.started {
		return xerrors.New("message_delta without message_start")
	}
	return s.updateUsage(data.Get(messagesEventPathUsage))
}

func (s *messagesStream) updateUsage(usage gjson.Result) error {
	if usage.Type == gjson.Null {
		return nil
	}
	if !usage.IsObject() {
		return xerrors.Errorf("unexpected usage type: %s", usage.Type)
	}
	if s.usage == nil {
		s.usage = &recorder.TokenUsageRecord{}
	}
	return updateMessagesTokenUsage(s.usage, usage)
}

// contentBlockStart adds a content block to the current message.
func (s *messagesStream) contentBlockStart(event sse.Event) error {
	data, index, err := messagesBlockEventData(event)
	if err != nil {
		return err
	}
	if _, ok := s.blocksByIndex[index]; ok {
		return xerrors.Errorf("duplicate content block at index %d", index)
	}
	content := data.Get(messagesEventPathContentBlock)
	if !content.IsObject() {
		return xerrors.Errorf("unexpected content block at index %d: expected object", index)
	}
	blockType, err := stringField(content, messagesRespFieldType)
	if err != nil {
		return err
	}
	block := &messagesStreamBlock{blockType: blockType}
	switch blockType {
	case messagesRespTypeThinking:
		thinking, thinkingErr := stringField(content, messagesRespFieldThinking)
		err = thinkingErr
		_, _ = block.thinking.WriteString(thinking)
	case messagesRespTypeToolUse, messagesRespTypeServerToolUse, messagesRespTypeMCPToolUse:
		// Messages deltas carry input, never identity fragments.
		block.toolCallID, block.toolName, err = messagesToolIdentity(content, index)
		if input := content.Get(messagesRespFieldInput); input.Type != gjson.Null {
			block.toolInput = []byte(input.Raw)
		}
	}
	s.blocksByIndex[index] = block
	s.blocks = append(s.blocks, block)
	return err
}

// contentBlockDelta appends a fragment to a content block of the current
// message.
func (s *messagesStream) contentBlockDelta(event sse.Event) error {
	data, index, err := messagesBlockEventData(event)
	if err != nil {
		return err
	}
	block, ok := s.blocksByIndex[index]
	if !ok {
		return xerrors.Errorf("%s for unknown content block at index %d", event.Type, index)
	}
	delta := data.Get(messagesEventPathDelta)
	deltaType, err := stringField(delta, messagesDeltaFieldType)
	if err != nil {
		return err
	}
	switch deltaType {
	case messagesDeltaTypeInputJSON:
		partial, err := stringField(delta, messagesDeltaFieldPartialJSON)
		if partial == "" {
			return err
		}
		// Like the SDK accumulator, the first fragment replaces the empty
		// input object the start event carries.
		// https://github.com/anthropics/anthropic-sdk-go/blob/v2.15.0/messageutil.go#L83-L90
		if string(block.toolInput) == "{}" {
			block.toolInput = nil
		}
		block.toolInput = append(block.toolInput, partial...)
		return err
	case messagesDeltaTypeThinking:
		thinking, err := stringField(delta, messagesDeltaFieldThinking)
		_, _ = block.thinking.WriteString(thinking)
		return err
	}
	return nil
}

// decodeMessagesStreamError decodes the error event of a stream. The stream
// already returned a success status, so the error carries none. Like the SDK,
// an event that is not a Messages error envelope keeps its raw data as the
// message.
func decodeMessagesStreamError(data string) error {
	if err := decodeMessagesError(0, []byte(data)); err != nil {
		return err
	}
	return &messages.ResponseError{ErrorResponse: &anthropic.ErrorResponse{Error: shared.ErrorObjectUnion{Message: data}}}
}

// result returns the facts of the applied events. prompt is the request's
// last user prompt, nil when absent.
func (s *messagesStream) result(prompt *string) ResponseResult {
	result := ResponseResult{ResponseError: s.responseError}
	if s.usage != nil {
		usage := *s.usage
		usage.MsgID = s.msgID
		usage.ProviderModel = s.model
		result.Tokens = []recorder.TokenUsageRecord{usage}
	}
	if prompt != nil && s.msgID != "" {
		result.Prompt = &recorder.PromptUsageRecord{MsgID: s.msgID, Prompt: *prompt}
	}
	for _, block := range s.blocks {
		switch block.blockType {
		case messagesRespTypeThinking:
			if block.thinking.Len() > 0 {
				result.Thoughts = append(result.Thoughts, recorder.ModelThoughtRecord{
					Content:  block.thinking.String(),
					Metadata: recorder.Metadata{"source": recorder.ThoughtSourceThinking},
				})
			}
		case messagesRespTypeToolUse, messagesRespTypeServerToolUse, messagesRespTypeMCPToolUse:
			// Truncated input is recorded as received rather than completed.
			var args recorder.ToolArgs = json.RawMessage(block.toolInput)
			if len(block.toolInput) > 0 && !json.Valid(block.toolInput) {
				args = string(block.toolInput)
			}
			result.Tools = append(result.Tools, recorder.ToolUsageRecord{
				MsgID:      s.msgID,
				ToolCallID: block.toolCallID,
				Tool:       block.toolName,
				Args:       args,
			})
		}
	}
	return result
}

// messagesToolIdentity reads the id and name of a tool use block. Invalid or
// missing fields are reported, and the call is still recorded.
func messagesToolIdentity(block gjson.Result, index int64) (id, name string, err error) {
	id, idErr := stringField(block, messagesRespFieldID)
	name, nameErr := stringField(block, messagesRespFieldName)
	if err := errors.Join(idErr, nameErr, missingToolIdentity(id, name)); err != nil {
		return id, name, xerrors.Errorf("content block at index %d: %w", index, err)
	}
	return id, name, nil
}

// messagesEventData decodes the JSON object an SSE event carries.
func messagesEventData(event sse.Event) (gjson.Result, error) {
	if !gjson.Valid(event.Data) {
		return gjson.Result{}, xerrors.Errorf("decode %s event: invalid JSON", event.Type)
	}
	data := gjson.Parse(event.Data)
	if !data.IsObject() {
		return gjson.Result{}, xerrors.Errorf("decode %s event: expected object", event.Type)
	}
	return data, nil
}

// messagesBlockEventData decodes a content block event and its block index.
func messagesBlockEventData(event sse.Event) (gjson.Result, int64, error) {
	data, err := messagesEventData(event)
	if err != nil {
		return gjson.Result{}, 0, err
	}
	if field := data.Get(messagesEventPathIndex); field.Type != gjson.Number {
		return gjson.Result{}, 0, xerrors.Errorf("decode %s event: %s must be a number, got %s", event.Type, messagesEventPathIndex, field.Type)
	}
	index, err := intField(data, messagesEventPathIndex, 0)
	if err != nil {
		return gjson.Result{}, 0, xerrors.Errorf("decode %s event: %w", event.Type, err)
	}
	return data, index, nil
}

// updateMessagesTokenUsage applies the reported counts as totals. Fields
// omitted by a later stream event retain their last reported values.
func updateMessagesTokenUsage(record *recorder.TokenUsageRecord, usage gjson.Result) error {
	var usageErr error
	for _, path := range []string{messagesUsagePathServerToolUse, messagesUsagePathCacheCreation} {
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
	record.Input = readInt(messagesUsagePathInputTokens, record.Input)
	record.Output = readInt(messagesUsagePathOutputTokens, record.Output)
	record.CacheReadInputTokens = readInt(messagesUsagePathCacheReadInputTokens, record.CacheReadInputTokens)
	record.CacheWriteInputTokens = readInt(messagesUsagePathCacheWriteInputTokens, record.CacheWriteInputTokens)
	serviceTier, tierErr := stringField(usage, messagesUsagePathServiceTier)
	usageErr = errors.Join(usageErr, tierErr)
	if serviceTier != "" {
		record.Metadata = recorder.Metadata{recorder.MetadataKeyServiceTier: serviceTier}
	}
	return errors.Join(usageErr, updateExtraTokenTypes(record, usage, messagesExtraTokenTypes))
}

// decodeMessagesError decodes the Messages API error envelope of an HTTP
// error response. It returns nil when body has no error message, which leaves
// classification to the response status and raw body.
func decodeMessagesError(statusCode int, body []byte) error {
	var envelope anthropic.ErrorResponse
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Error.Message == "" {
		return nil
	}
	return &messages.ResponseError{ErrorResponse: &envelope, StatusCode: statusCode}
}
