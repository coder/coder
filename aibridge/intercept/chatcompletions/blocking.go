package chatcompletions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/tidwall/sjson"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/aibridge/credential"
	"github.com/coder/coder/v2/aibridge/intercept"
	"github.com/coder/coder/v2/aibridge/intercept/awssig"
	"github.com/coder/coder/v2/aibridge/intercept/eventstream"
	"github.com/coder/coder/v2/aibridge/keypool"
	"github.com/coder/coder/v2/aibridge/mcp"
	"github.com/coder/coder/v2/aibridge/recorder"
	"github.com/coder/coder/v2/aibridge/tracing"
	"github.com/coder/coder/v2/coderd/x/googleopenai"
)

type BlockingInterception struct {
	interceptionBase
}

func NewBlockingInterceptor(
	id uuid.UUID,
	req *ChatCompletionNewParamsWrapper,
	cfg intercept.Config,
	cred credential.Credential,
	clientHeaders http.Header,
	tracer trace.Tracer,
) *BlockingInterception {
	return buildBlockingInterceptor(id, req, cfg, cred, nil, clientHeaders, tracer)
}

func NewBedrockBlockingInterceptor(
	id uuid.UUID,
	req *ChatCompletionNewParamsWrapper,
	cfg intercept.Config,
	cred credential.Credential,
	bedrockMantle *awssig.MantleConfig,
	clientHeaders http.Header,
	tracer trace.Tracer,
) *BlockingInterception {
	return buildBlockingInterceptor(id, req, cfg, cred, bedrockMantle, clientHeaders, tracer)
}

func buildBlockingInterceptor(
	id uuid.UUID,
	req *ChatCompletionNewParamsWrapper,
	cfg intercept.Config,
	cred credential.Credential,
	bedrockMantle *awssig.MantleConfig,
	clientHeaders http.Header,
	tracer trace.Tracer,
) *BlockingInterception {
	return &BlockingInterception{interceptionBase: interceptionBase{
		id:            id,
		req:           req,
		cfg:           cfg,
		cred:          cred,
		bedrockMantle: bedrockMantle,
		clientHeaders: clientHeaders,
		tracer:        tracer,
	}}
}

func (i *BlockingInterception) Setup(logger slog.Logger, rec recorder.Recorder, mcpProxy mcp.ServerProxier) {
	i.interceptionBase.Setup(logger.Named("blocking"), rec, mcpProxy)
}

func (*BlockingInterception) Streaming() bool {
	return false
}

func (i *BlockingInterception) TraceAttributes(r *http.Request) []attribute.KeyValue {
	return i.baseTraceAttributes(r, false)
}

func (i *BlockingInterception) ProcessRequest(w http.ResponseWriter, r *http.Request) (outErr error) {
	if i.req == nil {
		return xerrors.New("developer error: req is nil")
	}

	ctx, span := i.tracer.Start(r.Context(), "Intercept.ProcessRequest", trace.WithAttributes(tracing.InterceptionAttributesFromContext(r.Context())...))
	defer tracing.EndSpanErr(span, &outErr)

	svc := i.newCompletionsService(ctx)
	logger := i.logger.With(slog.F("model", i.req.Model))

	var (
		cumulativeUsage openai.CompletionUsage
		completion      *openai.ChatCompletion
		err             error
	)

	i.injectTools()

	prompt, err := i.req.LastUserPrompt()
	if err != nil {
		logger.Warn(ctx, "failed to retrieve last user prompt", slog.Error(err))
	}

	// Sum the key attempts across all iterations and record once when the
	// interception completes.
	var totalKeyAttempts int
	if cp, ok := credential.AsCentralizedPool(i.cred); ok {
		defer func() {
			cp.Pool.RecordAttempts(totalKeyAttempts)
		}()
	}

	for {
		// TODO add outer loop span (https://github.com/coder/aibridge/issues/67)

		var opts []option.RequestOption
		opts = append(opts, option.WithRequestTimeout(time.Second*600))

		var keyAttempts int
		completion, keyAttempts, err = i.newChatCompletion(ctx, svc, opts)
		totalKeyAttempts += keyAttempts
		if err != nil {
			break
		}

		if prompt != nil {
			_ = i.recorder.RecordPromptUsage(ctx, &recorder.PromptUsageRecord{
				CreatedAt:      time.Now().UTC(),
				InterceptionID: i.ID().String(),
				MsgID:          completion.ID,
				Prompt:         *prompt,
			})
			prompt = nil
		}

		completion.Usage = i.withThinkingTokens(completion.Usage)
		lastUsage := completion.Usage
		cumulativeUsage = sumUsage(cumulativeUsage, completion.Usage)

		i.recordTokenUsage(ctx, completion.ID, completion.Model, lastUsage, string(completion.ServiceTier))

		// Check if we have tool calls to process.
		var pendingToolCalls []openai.ChatCompletionMessageToolCallUnion
		if len(completion.Choices) > 0 && completion.Choices[0].Message.ToolCalls != nil {
			for _, toolCall := range completion.Choices[0].Message.ToolCalls {
				if i.mcpProxy != nil && i.mcpProxy.GetTool(toolCall.Function.Name) != nil {
					pendingToolCalls = append(pendingToolCalls, toolCall)
				} else {
					_ = i.recorder.RecordToolUsage(ctx, &recorder.ToolUsageRecord{
						CreatedAt:      time.Now().UTC(),
						InterceptionID: i.ID().String(),
						MsgID:          completion.ID,
						ToolCallID:     toolCall.ID,
						Tool:           toolCall.Function.Name,
						Args:           i.unmarshalArgs(toolCall.Function.Arguments),
						Injected:       false,
					})
				}
			}
		}

		// If no injected tool calls, we're done.
		if len(pendingToolCalls) == 0 {
			break
		}

		appendedPrevMsg := false
		for _, tc := range pendingToolCalls {
			if i.mcpProxy == nil {
				continue
			}

			tool := i.mcpProxy.GetTool(tc.Function.Name)
			if tool == nil {
				// Not a known tool, don't do anything.
				logger.Warn(ctx, "pending tool call for non-managed tool, skipping", slog.F("tool", tc.Function.Name))
				continue
			}
			// Only do this once.
			if !appendedPrevMsg {
				// Append the whole message from this stream as context since we'll be sending a new request with the tool results.
				i.req.Messages = append(i.req.Messages, completion.Choices[0].Message.ToParam())
				appendedPrevMsg = true
			}

			args := i.unmarshalArgs(tc.Function.Arguments)
			res, err := tool.Call(ctx, args, i.tracer)
			_ = i.recorder.RecordToolUsage(ctx, &recorder.ToolUsageRecord{
				CreatedAt:       time.Now().UTC(),
				InterceptionID:  i.ID().String(),
				MsgID:           completion.ID,
				ToolCallID:      tc.ID,
				ServerURL:       &tool.ServerURL,
				Tool:            tool.Name,
				Args:            args,
				Injected:        true,
				InvocationError: err,
			})

			if err != nil {
				// Always provide a tool result even if the tool call failed
				errorResponse := map[string]interface{}{
					// TODO: interception ID?
					"error":   true,
					"message": err.Error(),
				}
				errorJSON, _ := json.Marshal(errorResponse)
				i.req.Messages = append(i.req.Messages, openai.ToolMessage(string(errorJSON), tc.ID))
				continue
			}

			var out strings.Builder
			if err := json.NewEncoder(&out).Encode(res); err != nil {
				logger.Warn(ctx, "failed to encode tool response", slog.Error(err))
				// Always provide a tool result even if encoding failed
				errorResponse := map[string]interface{}{
					// TODO: interception ID?
					"error":   true,
					"message": err.Error(),
				}
				errorJSON, _ := json.Marshal(errorResponse)
				i.req.Messages = append(i.req.Messages, openai.ToolMessage(string(errorJSON), tc.ID))
				continue
			}

			i.req.Messages = append(i.req.Messages, openai.ToolMessage(out.String(), tc.ID))
		}
	}

	if err != nil {
		if eventstream.IsConnError(err) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return xerrors.Errorf("upstream connection closed: %w", err)
		}

		// The failover loop may return a keypool exhaustion
		// error. Check before the SDK-error path.
		var keyPoolErr *keypool.Error
		if errors.As(err, &keyPoolErr) {
			i.writeUpstreamError(w, intercept.ResponseErrorFromKeyPool(keyPoolErr))
			return xerrors.Errorf("key pool exhausted: %w", err)
		}

		if sdkErr, ok := errors.AsType[*openai.Error](err); ok {
			respErr := intercept.ResponseErrorFromAPIError(sdkErr)
			i.writeUpstreamError(w, respErr)
			// The SDK's error text has no message when it could not parse the
			// body, so add the one recovered from it.
			if sdkErr.Message == "" && respErr.Error() != "" {
				return xerrors.Errorf("openai API error: %s: %w", respErr.Error(), err)
			}
			return xerrors.Errorf("openai API error: %w", err)
		}

		http.Error(w, err.Error(), http.StatusInternalServerError)
		return xerrors.Errorf("chat completion failed: %w", err)
	}

	if completion == nil {
		return nil
	}

	// Overwrite response identifier since proxy obscures injected tool call invocations.
	completion.ID = i.ID().String()

	// Update the cumulative usage in the final response.
	if completion.Usage.CompletionTokens > 0 {
		completion.Usage = cumulativeUsage
	}

	w.Header().Set("Content-Type", "application/json")
	out, err := i.marshalCompletion(completion)
	if err != nil {
		out, _ = json.Marshal(i.newErrorResponse(xerrors.Errorf("failed to marshal response: %w", err)))
		w.WriteHeader(http.StatusInternalServerError)
	} else {
		w.WriteHeader(http.StatusOK)
	}

	_, _ = w.Write(out)

	return nil
}

// marshalCompletion renders the final blocking response. Google responses are
// serialized from the raw upstream body, mirroring marshalChunk on the
// streaming path, because the typed round trip drops provider-specific fields
// such as Gemini's extra_content thought metadata, which clients need to
// separate thought output from the answer. The ID and usage overrides applied
// to the typed completion are re-applied on top of the raw body.
func (i *BlockingInterception) marshalCompletion(completion *openai.ChatCompletion) ([]byte, error) {
	if !googleopenai.ShouldPatchGoogleUpstreamRequest(i.cfg.BaseURL) || completion.RawJSON() == "" {
		return json.Marshal(completion)
	}
	sj, err := sjson.Set(completion.RawJSON(), "id", completion.ID)
	if err != nil {
		return nil, xerrors.Errorf("marshal completion id failed: %w", err)
	}
	if completion.Usage.CompletionTokens > 0 {
		sj, err = sjson.Set(sj, "usage", completion.Usage)
		if err != nil {
			return nil, xerrors.Errorf("marshal completion usage failed: %w", err)
		}
	}
	return []byte(sj), nil
}

// newChatCompletion routes by credential type, returning the upstream
// completion, the number of key attempts made for this call, and any error. A
// centralized key pool fails over across keys, while BYOK authenticates with a
// single, fixed credential baked into svc, so it makes one attempt.
func (i *BlockingInterception) newChatCompletion(ctx context.Context, svc openai.ChatCompletionService, opts []option.RequestOption) (*openai.ChatCompletion, int, error) {
	if cp, ok := credential.AsCentralizedPool(i.cred); ok {
		return i.newChatCompletionWithKeyFailover(ctx, svc, cp, opts)
	}
	completion, err := i.newChatCompletionWithKey(credential.WithCredentialInfo(ctx, i.cred), svc, opts)
	return completion, 0, err
}

// newChatCompletionWithKey performs a single upstream call.
func (i *BlockingInterception) newChatCompletionWithKey(ctx context.Context, svc openai.ChatCompletionService, opts []option.RequestOption) (_ *openai.ChatCompletion, outErr error) {
	_, span := i.tracer.Start(ctx, "Intercept.ProcessRequest.Upstream", trace.WithAttributes(tracing.InterceptionAttributesFromContext(ctx)...))
	defer tracing.EndSpanErr(span, &outErr)

	requestOpts, overrideBody, err := i.chatCompletionRequestOptions(opts)
	if err != nil {
		return nil, xerrors.Errorf("prepare request body: %w", err)
	}
	params := i.req.ChatCompletionNewParams
	if overrideBody {
		params = openai.ChatCompletionNewParams{}
	}
	return svc.New(ctx, params, requestOpts...)
}

// newChatCompletionWithKeyFailover walks the centralized key pool, trying each
// key until one succeeds or the pool is exhausted. Keys are marked temporary
// on 429 and permanent on 401/403. Errors that aren't key-specific don't
// trigger failover and are returned to the caller. It returns the upstream
// completion, the number of key attempts made for this call, and any error.
func (i *BlockingInterception) newChatCompletionWithKeyFailover(ctx context.Context, svc openai.ChatCompletionService, cp *credential.CentralizedPool, opts []option.RequestOption) (*openai.ChatCompletion, int, error) {
	walker := cp.Pool.Walker()
	for {
		key, keyPoolErr := cp.NextKey(walker)
		if keyPoolErr != nil {
			return nil, walker.Attempts(), keyPoolErr
		}

		ctx = credential.WithCredentialInfo(ctx, i.cred)
		i.logger.Debug(ctx, "using centralized api key")
		requestOpts := append([]option.RequestOption{}, opts...)
		requestOpts = append(requestOpts,
			option.WithAPIKey(key.Value()),
			// Disable SDK retries because the failover loop
			// handles retries via key rotation.
			option.WithMaxRetries(0),
		)
		completion, err := i.newChatCompletionWithKey(ctx, svc, requestOpts)
		// Key-specific failure: try the next key.
		if i.markKeyOnError(ctx, key, err) {
			continue
		}
		// Either success (completion, nil) or a non-key error
		// (nil, err): nothing to retry, return as-is.
		return completion, walker.Attempts(), err
	}
}
