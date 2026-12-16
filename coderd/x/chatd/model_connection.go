package chatd

import (
	"context"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/codersdk"
)

// modelConnectionTestMaxOutputTokens caps the output of a model connection
// test, and so its cost, whatever the model's reasoning settings. It matches
// the quickgen caps, which every supported provider accepts with the model's
// configured reasoning options.
const modelConnectionTestMaxOutputTokens = int64(1024)

const modelConnectionTestPrompt = "Reply with OK."

// ModelConnectionTest describes a model configuration to send one test
// request for. The configuration does not need to be saved.
type ModelConnectionTest struct {
	// UserID is the user the request runs as. AI Gateway checks the user's
	// membership and budget in OrganizationID, and records the usage.
	UserID         uuid.UUID
	OrganizationID uuid.UUID
	Provider       database.AIProviderSummary
	Model          string
	CallConfig     codersdk.ChatModelCallConfig
}

// TestModelConnection sends one small request for the model through AI
// Gateway and returns how the request failed, or the zero value when it
// succeeded. The client is built as a chat turn builds it, with the
// provider's central credentials: the user's own provider key is never sent.
// AI Gateway meters and records the request like any other. The returned
// error is set only when the request could not be attempted.
func (p *Server) TestModelConnection(ctx context.Context, test ModelConnectionTest) (chaterror.ClassifiedError, error) {
	apiKeyID, err := p.ensureSyntheticAPIKeyID(ctx, test.UserID)
	if err != nil {
		return chaterror.ClassifiedError{}, xerrors.Errorf("ensure gateway API key: %w", err)
	}

	maxOutputTokens := modelConnectionTestMaxOutputTokens
	if configured := test.CallConfig.MaxOutputTokens; configured != nil && *configured > 0 && *configured < maxOutputTokens {
		maxOutputTokens = *configured
	}
	spec := modelCallSpec{
		purpose: "model_connection_test",
		// The request belongs to no chat. CoderHeaders leaves out the chat ID
		// header for a chat without an ID, so it is recorded without a session.
		chat: database.Chat{
			OwnerID:        test.UserID,
			OrganizationID: test.OrganizationID,
		},
		maxOutputTokens: ptr.Ref(maxOutputTokens),
		buildOptions:    modelBuildOptions{ActiveAPIKeyID: apiKeyID},
	}
	source := modelCallSource{
		dbConfig: database.ChatModelConfig{
			Model:          test.Model,
			OrganizationID: test.OrganizationID,
			AIProviderID:   uuid.NullUUID{UUID: test.Provider.ID, Valid: true},
		},
		parsedOptions: test.CallConfig,
		// No provider auth headers, so AI Gateway uses the provider's
		// central credentials.
		route: newAIGatewayModelRoute(test.Provider, string(test.Provider.Type), aiGatewayProviderAuth{}),
	}
	resolved, err := p.newModelCall(ctx, spec, source)
	if err != nil {
		return chaterror.Classify(err).WithProvider(string(test.Provider.Type)), nil
	}

	call := resolved.newCall()
	call.Prompt = fantasy.Prompt{{
		Role:    fantasy.MessageRoleUser,
		Content: []fantasy.MessagePart{fantasy.TextPart{Text: modelConnectionTestPrompt}},
	}}
	if err := streamModelConnectionTest(ctx, resolved.model.LanguageModel(), call); err != nil {
		return chaterror.Classify(err).WithProvider(resolved.resolvedProvider), nil
	}
	return chaterror.ClassifiedError{}, nil
}

// streamModelConnectionTest streams the call to the end, as a chat turn does,
// so AI Gateway records a completed request. It returns the first error the
// stream reports.
func streamModelConnectionTest(ctx context.Context, model fantasy.LanguageModel, call fantasy.Call) error {
	stream, err := model.Stream(ctx, call)
	if err != nil {
		return err
	}
	for part := range stream {
		if part.Type != fantasy.StreamPartTypeError {
			continue
		}
		if part.Error == nil {
			return xerrors.New("model returned an error part")
		}
		return part.Error
	}
	return ctx.Err()
}
