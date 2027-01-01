package chattest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/testutil"
)

// OpenAIHandler handles OpenAI API requests and returns a response.
type OpenAIHandler func(req *OpenAIRequest) OpenAIResponse

// OpenAIResponse represents a response to an OpenAI request.
// Either StreamingChunks or Response should be set, not both.
type OpenAIResponse struct {
	StreamingChunks <-chan OpenAIChunk
	Response        *OpenAICompletion
	Reasoning       *OpenAIReasoningItem
	WebSearch       *OpenAIWebSearchCall
	ResponseID      string         // If set, used as the response ID in streamed events; otherwise auto-generated.
	Error           *ErrorResponse // If set, server returns this HTTP error instead of streaming/JSON.
}

// OpenAIReasoningItem configures a streamed reasoning output item for the
// Responses API test server.
type OpenAIReasoningItem struct {
	ID               string `json:"id,omitempty"`
	Summary          string `json:"summary,omitempty"`
	EncryptedContent string `json:"encrypted_content,omitempty"`
}

// OpenAIWebSearchCall configures a streamed web_search_call output item for the
// Responses API test server.
type OpenAIWebSearchCall struct {
	ID string `json:"id,omitempty"`
	// ActionType is action.type. It defaults to "search".
	ActionType string `json:"action_type,omitempty"`
	// URL is action.url for open_page and find_in_page.
	URL string `json:"url,omitempty"`
	// Pattern is action.pattern for find_in_page.
	Pattern string `json:"pattern,omitempty"`
	// Queries is action.queries.
	Queries []string `json:"queries,omitempty"`
	// Query is the deprecated action.query; OpenAI sends both.
	Query string `json:"query,omitempty"`
	// Sources are the pages the search found, reported in action.sources
	// on the item's output_item.done. Like OpenAI, the server returns them
	// only for search actions and when the request includes
	// web_search_call.action.sources.
	Sources []string `json:"sources,omitempty"`
	// SummaryOnlySources are added to a search action's action.sources
	// only in the response.completed output, as OpenAI does for pages the
	// answer cited.
	SummaryOnlySources []string `json:"summary_only_sources,omitempty"`
	// Status is the finished item's status. It defaults to "completed".
	Status string `json:"status,omitempty"`
}

// OpenAIRequest represents an OpenAI chat completion request.
type OpenAIRequest struct {
	*http.Request
	Model    string          `json:"model"`
	Messages []OpenAIMessage `json:"messages"`
	Stream   bool            `json:"stream,omitempty"`
	Tools    []OpenAITool    `json:"tools,omitempty"`
	Prompt   []interface{}   `json:"prompt,omitempty"` // Responses API input or prompt.
	Store    *bool           `json:"store,omitempty"`
	// RawBody holds the original request body so callers can inspect
	// fields the typed struct does not expose, such as the Responses
	// API "input" payload.
	RawBody []byte `json:"-"`
}

func (r *OpenAIRequest) UnmarshalJSON(data []byte) error {
	type openAIRequest OpenAIRequest
	decoded := struct {
		*openAIRequest
		Input []interface{} `json:"input,omitempty"`
	}{
		openAIRequest: (*openAIRequest)(r),
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	// The Responses API uses input, while older fake-server tests
	// inspected prompt. Keep exposing both shapes through Prompt.
	if r.Prompt == nil && decoded.Input != nil {
		r.Prompt = decoded.Input
	}
	return nil
}

// OpenAIMessage represents a message in an OpenAI request.
type OpenAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// UnmarshalJSON accepts both string content and the structured
// content-part array the SDK emits for multi-part messages,
// concatenating the text items with newlines.
func (m *OpenAIMessage) UnmarshalJSON(data []byte) error {
	var raw struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.Role = raw.Role
	if len(raw.Content) == 0 {
		m.Content = ""
		return nil
	}
	var text string
	if err := json.Unmarshal(raw.Content, &text); err == nil {
		m.Content = text
		return nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw.Content, &parts); err != nil {
		return xerrors.Errorf("decode message content: %w", err)
	}
	var texts []string
	for _, part := range parts {
		if part.Type == "text" && part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	m.Content = strings.Join(texts, "\n")
	return nil
}

// OpenAIToolFunction represents the function definition inside a tool.
type OpenAIToolFunction struct {
	Name string `json:"name"`
}

// OpenAITool represents a tool definition in an OpenAI request.
type OpenAITool struct {
	Type     string             `json:"type"`
	Name     string             `json:"name,omitempty"`
	Function OpenAIToolFunction `json:"function"`
}

// OpenAIToolCallFunction represents the function details in a tool call.
type OpenAIToolCallFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// OpenAIToolCall represents a tool call in a streaming chunk or completion.
type OpenAIToolCall struct {
	ID       string                 `json:"id,omitempty"`
	Type     string                 `json:"type,omitempty"`
	Function OpenAIToolCallFunction `json:"function,omitempty"`
	Index    int                    `json:"index"` // For streaming deltas
	// ExtraContent is where Gemini returns thought signatures.
	ExtraContent map[string]any `json:"extra_content,omitempty"`
	// OmitIndex drops the index field from the encoded tool call to model
	// providers such as Google's OpenAI-compatible endpoint that omit it.
	// By default MarshalJSON always encodes index, as OpenAI does.
	OmitIndex bool `json:"-"`
}

// MarshalJSON always encodes index, as OpenAI does, unless OmitIndex is set.
func (c OpenAIToolCall) MarshalJSON() ([]byte, error) {
	if !c.OmitIndex {
		type wireToolCall OpenAIToolCall
		return json.Marshal(wireToolCall(c))
	}
	return json.Marshal(struct {
		ID       string                 `json:"id,omitempty"`
		Type     string                 `json:"type,omitempty"`
		Function OpenAIToolCallFunction `json:"function,omitempty"`
	}{ID: c.ID, Type: c.Type, Function: c.Function})
}

// OpenAIChunkChoice represents a choice in a streaming chunk.
type OpenAIChunkChoice struct {
	Index          int              `json:"index"`
	Delta          string           `json:"delta,omitempty"`
	ReasoningDelta string           `json:"reasoning_delta,omitempty"`
	ToolCalls      []OpenAIToolCall `json:"tool_calls,omitempty"`
	FinishReason   string           `json:"finish_reason,omitempty"`
	// Phase labels the Responses API message item that the first delta
	// of an output index opens.
	Phase string `json:"phase,omitempty"`
}

// OpenAIChunk represents a streaming chunk from OpenAI.
type OpenAIChunk struct {
	ID      string              `json:"id"`
	Object  string              `json:"object"`
	Created int64               `json:"created"`
	Model   string              `json:"model"`
	Choices []OpenAIChunkChoice `json:"choices"`
}

// OpenAICompletionChoice represents a choice in a completion response.
type OpenAICompletionChoice struct {
	Index        int              `json:"index"`
	Message      OpenAIMessage    `json:"message"`
	ToolCalls    []OpenAIToolCall `json:"tool_calls,omitempty"`
	FinishReason string           `json:"finish_reason"`
}

// OpenAICompletionUsage represents usage information in a completion response.
type OpenAICompletionUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// OpenAICompletion represents a non-streaming OpenAI completion response.
type OpenAICompletion struct {
	ID      string                   `json:"id"`
	Object  string                   `json:"object"`
	Created int64                    `json:"created"`
	Model   string                   `json:"model"`
	Choices []OpenAICompletionChoice `json:"choices"`
	Usage   OpenAICompletionUsage    `json:"usage"`
}

// openAIServer is a test server that mocks the OpenAI API.
type openAIServer struct {
	t       testing.TB
	handler OpenAIHandler

	mu sync.Mutex
	// unstoredItems holds the ids of streamed output items served for
	// store: false requests, which OpenAI cannot resolve as item references.
	unstoredItems map[string]struct{}
}

// OpenAI creates a fake OpenAI-compatible test server with a
// sensible default handler and returns its base URL. It handles
// both the Responses API (/responses) and the Chat Completions
// API (/chat/completions).
//
// Non-streaming requests (e.g. structured-output title generation)
// receive a JSON payload satisfying the generatedTitle schema.
// Streaming requests (e.g. the main chat loop) receive a single
// text chunk. Use NewOpenAI when a test needs control over the
// response.
func OpenAI(t testing.TB) string {
	t.Helper()
	return NewOpenAI(t, func(req *OpenAIRequest) OpenAIResponse {
		if req.Stream {
			return OpenAIStreamingResponse(OpenAITextChunks("Hello from test server.")...)
		}
		return OpenAINonStreamingResponse(`{"title": "Test Chat"}`)
	})
}

// NewOpenAI creates a new OpenAI test server with a handler function.
// The handler is called for each request and should return either a streaming
// response (via channel) or a non-streaming response.
// Returns the base URL of the server.
func NewOpenAI(t testing.TB, handler OpenAIHandler) string {
	t.Helper()

	s := &openAIServer{
		t:             t,
		handler:       handler,
		unstoredItems: make(map[string]struct{}),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /chat/completions", s.handleChatCompletions)
	mux.HandleFunc("POST /responses", s.handleResponses)

	server := httptest.NewServer(mux)
	testutil.Cleanup(t, server.Close)
	return server.URL
}

func decodeOpenAIRequest(r *http.Request) (*OpenAIRequest, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var req OpenAIRequest
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&req); err != nil {
		return nil, err
	}
	req.Request = r
	req.RawBody = body
	return &req, nil
}

func (s *openAIServer) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOpenAIRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	resp := s.handler(req)
	s.writeChatCompletionsResponse(w, req, resp)
}

func (s *openAIServer) handleResponses(w http.ResponseWriter, r *http.Request) {
	req, err := decodeOpenAIRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if req.Prompt != nil {
		if errResp := s.rejectUnstoredItemReference(req); errResp != nil {
			writeErrorResponse(s.t, w, errResp)
			return
		}
		if errResp := ValidateResponsesAPIInput(req.Prompt); errResp != nil {
			writeErrorResponse(s.t, w, errResp)
			return
		}
	}

	resp := s.handler(req)
	s.writeResponsesAPIResponse(w, req, resp)
}

// rejectUnstoredItemReference returns the 404 OpenAI sends for an
// item_reference to an item from a store: false response. Like OpenAI, it
// adds the store hint only when the referencing request is unstored too.
func (s *openAIServer) rejectUnstoredItemReference(req *OpenAIRequest) *ErrorResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range req.Prompt {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := ResponsesItemReferenceID(item)
		if _, unstored := s.unstoredItems[id]; id != "" && unstored {
			message := fmt.Sprintf("Item with id '%s' not found.", id)
			if req.Store != nil && !*req.Store {
				message += " Items are not persisted when `store` is set to false. Try again with `store` set to true, or remove this item from your input."
			}
			return &ErrorResponse{
				StatusCode: http.StatusNotFound,
				Type:       "invalid_request_error",
				Message:    message,
			}
		}
	}
	return nil
}

func (s *openAIServer) recordUnstoredItem(req *OpenAIRequest, id string) {
	if req.Store == nil || *req.Store || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unstoredItems[id] = struct{}{}
}

func (s *openAIServer) writeChatCompletionsResponse(w http.ResponseWriter, req *OpenAIRequest, resp OpenAIResponse) {
	if resp.Error != nil {
		writeErrorResponse(s.t, w, resp.Error)
		return
	}

	hasStreaming := resp.StreamingChunks != nil
	hasNonStreaming := resp.Response != nil

	switch msg := responseShapeError(req.Stream, hasStreaming, hasNonStreaming); {
	case msg != "":
		http.Error(w, msg, http.StatusInternalServerError)
	case hasStreaming:
		writeChatCompletionsStreaming(w, req.Request, resp.StreamingChunks)
	default:
		s.writeChatCompletionsNonStreaming(w, resp.Response)
	}
}

func (s *openAIServer) writeResponsesAPIResponse(w http.ResponseWriter, req *OpenAIRequest, resp OpenAIResponse) {
	if resp.Error != nil {
		writeErrorResponse(s.t, w, resp.Error)
		return
	}

	hasStreaming := resp.StreamingChunks != nil
	hasNonStreaming := resp.Response != nil

	switch msg := responseShapeError(req.Stream, hasStreaming, hasNonStreaming); {
	case msg != "":
		http.Error(w, msg, http.StatusInternalServerError)
	case hasStreaming:
		writeResponsesAPIStreaming(s.t, w, req, resp, func(id string) { s.recordUnstoredItem(req, id) })
	default:
		s.writeResponsesAPINonStreaming(w, resp.Response)
	}
}

// requestIncludes reports whether a Responses API request body lists value
// in its include array.
func requestIncludes(rawBody []byte, value string) bool {
	var body struct {
		Include []string `json:"include"`
	}
	if err := json.Unmarshal(rawBody, &body); err != nil {
		return false
	}
	return slices.Contains(body.Include, value)
}

func writeChatCompletionsStreaming(w http.ResponseWriter, r *http.Request, chunks <-chan OpenAIChunk) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	writeChunk := func(chunk OpenAIChunk) bool {
		choicesData := make([]map[string]interface{}, len(chunk.Choices))
		for i, choice := range chunk.Choices {
			choiceData := map[string]interface{}{
				"index": choice.Index,
			}
			if choice.Delta != "" || choice.ReasoningDelta != "" {
				delta := map[string]interface{}{}
				if choice.Delta != "" {
					delta["content"] = choice.Delta
				}
				if choice.ReasoningDelta != "" {
					delta["reasoning_content"] = choice.ReasoningDelta
				}
				choiceData["delta"] = delta
			}
			if len(choice.ToolCalls) > 0 {
				// Tool calls come in the delta
				if choiceData["delta"] == nil {
					choiceData["delta"] = make(map[string]interface{})
				}
				delta, ok := choiceData["delta"].(map[string]interface{})
				if !ok {
					delta = make(map[string]interface{})
					choiceData["delta"] = delta
				}
				delta["tool_calls"] = choice.ToolCalls
			}
			if choice.FinishReason != "" {
				if choiceData["delta"] == nil {
					choiceData["delta"] = map[string]interface{}{}
				}
				choiceData["finish_reason"] = choice.FinishReason
			}
			choicesData[i] = choiceData
		}

		chunkData := map[string]interface{}{
			"id":      chunk.ID,
			"object":  chunk.Object,
			"created": chunk.Created,
			"model":   chunk.Model,
			"choices": choicesData,
		}

		chunkBytes, err := json.Marshal(chunkData)
		if err != nil {
			return false
		}

		if _, err := fmt.Fprintf(w, "data: %s\n\n", chunkBytes); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	seenChoiceIndexes := make(map[int]struct{})
	var templateChunk OpenAIChunk
	sawFinishReason := false
	sawToolCalls := false

	for {
		var chunk OpenAIChunk
		var ok bool
		select {
		case <-r.Context().Done():
			log.Printf("writeChatCompletionsStreaming: request context canceled, stopping stream")
			return
		case chunk, ok = <-chunks:
			if !ok {
				if !sawFinishReason && len(seenChoiceIndexes) > 0 {
					finishReason := "stop"
					if sawToolCalls {
						finishReason = "tool_calls"
					}
					choiceIndexes := make([]int, 0, len(seenChoiceIndexes))
					for index := range seenChoiceIndexes {
						choiceIndexes = append(choiceIndexes, index)
					}
					sort.Ints(choiceIndexes)
					finishChoices := make([]OpenAIChunkChoice, 0, len(choiceIndexes))
					for _, index := range choiceIndexes {
						finishChoices = append(finishChoices, OpenAIChunkChoice{Index: index, FinishReason: finishReason})
					}
					if !writeChunk(OpenAIChunk{
						ID:      templateChunk.ID,
						Object:  templateChunk.Object,
						Created: templateChunk.Created,
						Model:   templateChunk.Model,
						Choices: finishChoices,
					}) {
						return
					}
				}
				_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
				flusher.Flush()
				return
			}
		}

		templateChunk = chunk
		for _, choice := range chunk.Choices {
			seenChoiceIndexes[choice.Index] = struct{}{}
			sawToolCalls = sawToolCalls || len(choice.ToolCalls) > 0
			sawFinishReason = sawFinishReason || choice.FinishReason != ""
		}
		if !writeChunk(chunk) {
			return
		}
	}
}

func writeNamedSSEEvent(w http.ResponseWriter, eventType string, v interface{}) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\n", eventType); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", data)
	return err
}

func writeResponsesAPIStreaming(t testing.TB, w http.ResponseWriter, req *OpenAIRequest, resp OpenAIResponse, servedItem func(id string)) {
	r := req.Request
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	responseID := resp.ResponseID
	if responseID == "" {
		responseID = fmt.Sprintf("resp_%s", uuid.New().String()[:8])
	}
	responseModel := "gpt-4"
	sequenceNumber := int64(0)
	textOffset := 0
	// completedOutput holds output items that response.completed reports
	// beyond the streamed text and function calls.
	completedOutput := []interface{}{}
	// outputs tracks per-output-index state so the done-event emission
	// at stream close can distinguish message items (text) from
	// function_call items (tool invocation).
	type outputItemState struct {
		itemType  string // "message" or "function_call"
		itemID    string
		text      string // accumulated text for message items
		phase     string // phase for message items
		callID    string // call_id for function_call items
		toolName  string // function name for function_call items
		arguments string // accumulated arguments for function_call items
	}
	outputs := make(map[int]*outputItemState)

	writeEvent := func(eventType string, payload map[string]interface{}) bool {
		if item, ok := payload["item"].(map[string]any); ok && eventType == "response.output_item.done" {
			servedItem(StringResponseField(item, "id"))
		}
		payload["type"] = eventType
		payload["sequence_number"] = sequenceNumber
		sequenceNumber++
		if err := writeNamedSSEEvent(w, eventType, payload); err != nil {
			t.Logf("writeResponsesAPIStreaming: failed to write %s: %v", eventType, err)
			return false
		}
		flusher.Flush()
		return true
	}

	if !writeEvent("response.created", map[string]interface{}{
		"response": map[string]interface{}{
			"id":     responseID,
			"object": "response",
			"model":  responseModel,
			"status": "in_progress",
			"output": []interface{}{},
		},
	}) {
		return
	}

	if resp.Reasoning != nil {
		outputIndex := textOffset
		reasoningID := resp.Reasoning.ID
		if reasoningID == "" {
			reasoningID = fmt.Sprintf("rs_%s", uuid.New().String()[:8])
		}
		summary := resp.Reasoning.Summary
		encryptedContent := resp.Reasoning.EncryptedContent
		if encryptedContent == "" {
			encryptedContent = "encrypted_data_here"
		}

		if !writeEvent("response.output_item.added", map[string]interface{}{
			"output_index": outputIndex,
			"item": map[string]interface{}{
				"type":              "reasoning",
				"id":                reasoningID,
				"summary":           []interface{}{},
				"encrypted_content": "",
			},
		}) {
			return
		}

		if summary != "" {
			if !writeEvent("response.reasoning_summary_part.added", map[string]interface{}{
				"item_id":       reasoningID,
				"output_index":  outputIndex,
				"summary_index": 0,
				"part": map[string]interface{}{
					"type": "summary_text",
					"text": "",
				},
			}) {
				return
			}
			if !writeEvent("response.reasoning_summary_text.added", map[string]interface{}{
				"item_id":       reasoningID,
				"output_index":  outputIndex,
				"summary_index": 0,
			}) {
				return
			}
			if !writeEvent("response.reasoning_summary_text.delta", map[string]interface{}{
				"item_id":       reasoningID,
				"output_index":  outputIndex,
				"summary_index": 0,
				"delta":         summary,
			}) {
				return
			}
			if !writeEvent("response.reasoning_summary_text.done", map[string]interface{}{
				"item_id":       reasoningID,
				"output_index":  outputIndex,
				"summary_index": 0,
				"text":          summary,
			}) {
				return
			}
			if !writeEvent("response.reasoning_summary_part.done", map[string]interface{}{
				"item_id":       reasoningID,
				"output_index":  outputIndex,
				"summary_index": 0,
				"part": map[string]interface{}{
					"type": "summary_text",
					"text": summary,
				},
			}) {
				return
			}
		}

		summaryItems := []interface{}{}
		if summary != "" {
			summaryItems = append(summaryItems, map[string]interface{}{
				"type": "summary_text",
				"text": summary,
			})
		}
		if !writeEvent("response.output_item.done", map[string]interface{}{
			"output_index": outputIndex,
			"item": map[string]interface{}{
				"type":              "reasoning",
				"id":                reasoningID,
				"summary":           summaryItems,
				"encrypted_content": encryptedContent,
			},
		}) {
			return
		}
		textOffset++
	}

	if resp.WebSearch != nil {
		outputIndex := textOffset
		itemID := resp.WebSearch.ID
		if itemID == "" {
			itemID = fmt.Sprintf("ws_%s", uuid.New().String()[:8])
		}
		status := resp.WebSearch.Status
		if status == "" {
			status = "completed"
		}
		includeSources := requestIncludes(req.RawBody, "web_search_call.action.sources")
		newAction := func(sourceURLs []string) map[string]interface{} {
			actionType := resp.WebSearch.ActionType
			if actionType == "" {
				actionType = "search"
			}
			action := map[string]any{"type": actionType}
			if resp.WebSearch.URL != "" {
				action["url"] = resp.WebSearch.URL
			}
			if resp.WebSearch.Pattern != "" {
				action["pattern"] = resp.WebSearch.Pattern
			}
			if len(resp.WebSearch.Queries) > 0 {
				action["queries"] = resp.WebSearch.Queries
			}
			if resp.WebSearch.Query != "" {
				action["query"] = resp.WebSearch.Query
			}
			// OpenAI returns sources only on search actions.
			if actionType == "search" && includeSources && len(sourceURLs) > 0 {
				sources := make([]interface{}, 0, len(sourceURLs))
				for _, source := range sourceURLs {
					sources = append(sources, map[string]interface{}{"type": "url", "url": source})
				}
				action["sources"] = sources
			}
			return action
		}

		if !writeEvent("response.output_item.added", map[string]interface{}{
			"output_index": outputIndex,
			"item": map[string]interface{}{
				"type":   "web_search_call",
				"id":     itemID,
				"status": "in_progress",
			},
		}) {
			return
		}
		if !writeEvent("response.output_item.done", map[string]interface{}{
			"output_index": outputIndex,
			"item": map[string]interface{}{
				"type":   "web_search_call",
				"id":     itemID,
				"status": status,
				"action": newAction(resp.WebSearch.Sources),
			},
		}) {
			return
		}
		completedAction := newAction(append(slices.Clone(resp.WebSearch.Sources), resp.WebSearch.SummaryOnlySources...))
		completedOutput = append(completedOutput, map[string]interface{}{
			"type":   "web_search_call",
			"id":     itemID,
			"status": status,
			"action": completedAction,
		})
		textOffset++
	}

	for {
		var chunk OpenAIChunk
		var ok bool
		select {
		case <-r.Context().Done():
			log.Printf("writeResponsesAPIStreaming: request context canceled, stopping stream")
			return
		case chunk, ok = <-resp.StreamingChunks:
			if !ok {
				indices := make([]int, 0, len(outputs))
				for outputIndex := range outputs {
					indices = append(indices, outputIndex)
				}
				sort.Ints(indices)
				for _, outputIndex := range indices {
					state := outputs[outputIndex]
					switch state.itemType {
					case "function_call":
						if !writeEvent("response.function_call_arguments.done", map[string]interface{}{
							"item_id":      state.itemID,
							"output_index": outputIndex,
							"arguments":    state.arguments,
						}) {
							return
						}
						if !writeEvent("response.output_item.done", map[string]interface{}{
							"output_index": outputIndex,
							"item": map[string]interface{}{
								"type":      "function_call",
								"id":        state.itemID,
								"status":    "completed",
								"call_id":   state.callID,
								"name":      state.toolName,
								"arguments": state.arguments,
							},
						}) {
							return
						}
					default:
						if !writeEvent("response.output_text.done", map[string]interface{}{
							"item_id":       state.itemID,
							"output_index":  outputIndex,
							"content_index": 0,
							"text":          state.text,
							"logprobs":      []interface{}{},
						}) {
							return
						}
						if !writeEvent("response.content_part.done", map[string]interface{}{
							"item_id":       state.itemID,
							"output_index":  outputIndex,
							"content_index": 0,
							"part": map[string]interface{}{
								"type": "output_text",
								"text": state.text,
							},
						}) {
							return
						}
						if !writeEvent("response.output_item.done", map[string]interface{}{
							"output_index": outputIndex,
							"item": withMessagePhase(map[string]interface{}{
								"type":   "message",
								"id":     state.itemID,
								"role":   "assistant",
								"status": "completed",
								"content": []interface{}{
									map[string]interface{}{
										"type": "output_text",
										"text": state.text,
									},
								},
							}, state.phase),
						}) {
							return
						}
					}
				}
				if !writeEvent("response.completed", map[string]interface{}{
					"response": map[string]interface{}{
						"id":     responseID,
						"object": "response",
						"model":  responseModel,
						"status": "completed",
						"output": completedOutput,
						"usage":  map[string]interface{}{},
					},
				}) {
					return
				}
				return
			}
		}

		if chunk.Model != "" {
			responseModel = chunk.Model
		}

		for outputIndex, choice := range chunk.Choices {
			if choice.Index != 0 {
				outputIndex = choice.Index
			}
			outputIndex += textOffset

			if len(choice.ToolCalls) > 0 {
				for _, tc := range choice.ToolCalls {
					// Each tool call within a chunk owns a distinct
					// output item, so discriminate by the streaming
					// tc.Index. Without this, multiple tool calls in
					// one chunk collide on outputIndex and later
					// calls inherit the first call's id and name.
					toolOutputIndex := outputIndex + tc.Index
					state, found := outputs[toolOutputIndex]
					if !found {
						state = &outputItemState{
							itemType: "function_call",
							itemID:   fmt.Sprintf("fc_%s", uuid.New().String()[:8]),
							callID:   tc.ID,
							toolName: tc.Function.Name,
						}
						outputs[toolOutputIndex] = state
						if !writeEvent("response.output_item.added", map[string]interface{}{
							"output_index": toolOutputIndex,
							"item": map[string]interface{}{
								"type":      "function_call",
								"id":        state.itemID,
								"status":    "in_progress",
								"call_id":   state.callID,
								"name":      state.toolName,
								"arguments": "",
							},
						}) {
							return
						}
					}
					if tc.Function.Arguments != "" {
						state.arguments += tc.Function.Arguments
						if !writeEvent("response.function_call_arguments.delta", map[string]interface{}{
							"item_id":      state.itemID,
							"output_index": toolOutputIndex,
							"delta":        tc.Function.Arguments,
						}) {
							return
						}
					}
				}
				continue
			}

			state, found := outputs[outputIndex]
			if !found {
				state = &outputItemState{
					itemType: "message",
					itemID:   fmt.Sprintf("msg_%s", uuid.New().String()[:8]),
					phase:    choice.Phase,
				}
				outputs[outputIndex] = state
				if !writeEvent("response.output_item.added", map[string]interface{}{
					"output_index": outputIndex,
					"item": withMessagePhase(map[string]interface{}{
						"type":    "message",
						"id":      state.itemID,
						"role":    "assistant",
						"status":  "in_progress",
						"content": []interface{}{},
					}, state.phase),
				}) {
					return
				}
				if !writeEvent("response.content_part.added", map[string]interface{}{
					"item_id":       state.itemID,
					"output_index":  outputIndex,
					"content_index": 0,
					"part": map[string]interface{}{
						"type": "output_text",
						"text": "",
					},
				}) {
					return
				}
			}

			state.text += choice.Delta
			if !writeEvent("response.output_text.delta", map[string]interface{}{
				"item_id":       state.itemID,
				"output_index":  outputIndex,
				"content_index": 0,
				"delta":         choice.Delta,
			}) {
				return
			}
		}
	}
}

func withMessagePhase(item map[string]interface{}, phase string) map[string]interface{} {
	if phase != "" {
		item["phase"] = phase
	}
	return item
}

func (s *openAIServer) writeChatCompletionsNonStreaming(w http.ResponseWriter, resp *OpenAICompletion) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		s.t.Errorf("writeChatCompletionsNonStreaming: failed to encode response: %v", err)
	}
}

func (s *openAIServer) writeResponsesAPINonStreaming(w http.ResponseWriter, resp *OpenAICompletion) {
	// Convert all choices to output format
	outputs := make([]map[string]interface{}, len(resp.Choices))
	for i, choice := range resp.Choices {
		outputs[i] = map[string]interface{}{
			"id":   uuid.New().String(),
			"type": "message",
			"role": "assistant",
			"content": []map[string]interface{}{
				{
					"type": "output_text",
					"text": choice.Message.Content,
				},
			},
		}
	}

	response := map[string]interface{}{
		"id":      resp.ID,
		"object":  "response",
		"created": resp.Created,
		"model":   resp.Model,
		"output":  outputs,
		"usage": map[string]interface{}{
			"input_tokens":  resp.Usage.PromptTokens,
			"output_tokens": resp.Usage.CompletionTokens,
			"total_tokens":  resp.Usage.TotalTokens,
		},
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		s.t.Errorf("writeResponsesAPINonStreaming: failed to encode response: %v", err)
	}
}

// OpenAIStreamingResponse creates a streaming response from chunks.
func OpenAIStreamingResponse(chunks ...OpenAIChunk) OpenAIResponse {
	ch := make(chan OpenAIChunk, len(chunks))
	go func() {
		for _, chunk := range chunks {
			ch <- chunk
		}
		close(ch)
	}()
	return OpenAIResponse{StreamingChunks: ch}
}

// OpenAINonStreamingResponse creates a non-streaming response with the given text.
func OpenAINonStreamingResponse(text string) OpenAIResponse {
	return OpenAIResponse{
		Response: &OpenAICompletion{
			ID:      fmt.Sprintf("chatcmpl-%s", uuid.New().String()[:8]),
			Object:  "chat.completion",
			Created: time.Now().Unix(),
			Model:   "gpt-4",
			Choices: []OpenAICompletionChoice{
				{
					Index: 0,
					Message: OpenAIMessage{
						Role:    "assistant",
						Content: text,
					},
					FinishReason: "stop",
				},
			},
			Usage: OpenAICompletionUsage{
				PromptTokens:     10,
				CompletionTokens: 5,
				TotalTokens:      15,
			},
		},
	}
}

// OpenAITextChunks creates streaming chunks with text deltas.
// Each delta string becomes a separate chunk with a single choice.
// Returns a slice of chunks, one per delta, with each choice having its index (0, 1, 2, ...).
func OpenAITextChunks(deltas ...string) []OpenAIChunk {
	if len(deltas) == 0 {
		return nil
	}

	chunkID := fmt.Sprintf("chatcmpl-%s", uuid.New().String()[:8])
	now := time.Now().Unix()
	chunks := make([]OpenAIChunk, len(deltas))

	for i, delta := range deltas {
		chunks[i] = OpenAIChunk{
			ID:      chunkID,
			Object:  "chat.completion.chunk",
			Created: now,
			Model:   "gpt-4",
			Choices: []OpenAIChunkChoice{
				{
					Index: i,
					Delta: delta,
				},
			},
		}
	}

	return chunks
}

// OpenAIToolCallChunk creates a streaming chunk with a tool call.
// Takes the tool name and arguments JSON string, creates a tool call for choice index 0.
func OpenAIToolCallChunk(toolName, arguments string) OpenAIChunk {
	return OpenAIChunk{
		ID:      fmt.Sprintf("chatcmpl-%s", uuid.New().String()[:8]),
		Object:  "chat.completion.chunk",
		Created: time.Now().Unix(),
		Model:   "gpt-4",
		Choices: []OpenAIChunkChoice{
			{
				Index: 0,
				ToolCalls: []OpenAIToolCall{
					{
						Index: 0,
						ID:    fmt.Sprintf("call_%s", uuid.New().String()[:8]),
						Type:  "function",
						Function: OpenAIToolCallFunction{
							Name:      toolName,
							Arguments: arguments,
						},
					},
				},
			},
		},
	}
}
