package chatd

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
)

const (
	titleGenerationOverrideContext = "title_generation"
	compactionOverrideContext      = "compaction"
	advisorOverrideContext         = "advisor"
)

var errInvalidModelOverrideMetadata = xerrors.New("invalid model override metadata")

type modelOverrideSpec struct {
	context        string
	ownerID        uuid.UUID
	organizationID uuid.UUID
	// failIfUnavailable returns an error, instead of no override, when the
	// model config or its provider is missing, disabled, not visible to the
	// owner, or invalid.
	failIfUnavailable bool
	// failIfNoProviderKey returns an error, instead of no override, when
	// the owner has no usable key for the override's provider.
	failIfNoProviderKey bool
	// preloaded, when non-nil, supplies the organization model override row
	// from a batched policy read so resolveModelOverride skips the database
	// lookup.
	preloaded *preloadedModelOverride
}

type preloadedModelOverride struct {
	modelConfigID   uuid.NullUUID
	reasoningEffort sql.NullString
}

type resolvedModelOverride struct {
	Config           database.ChatModelConfig
	ReasoningEffort  *string
	ResolvedProvider string
	ResolvedModel    string
	Set              bool
	// Unavailable reports a saved override that the owner cannot use, so Set
	// is false and callers use their default.
	Unavailable bool
}

func (p *Server) resolveModelOverride(ctx context.Context, spec modelOverrideSpec) (resolvedModelOverride, error) {
	label := modelOverrideErrorLabel(spec.context)
	var override database.ChatOrganizationModelOverride
	if spec.preloaded != nil {
		if !spec.preloaded.modelConfigID.Valid {
			return resolvedModelOverride{}, nil
		}
		override = database.ChatOrganizationModelOverride{
			OrganizationID:  spec.organizationID,
			Context:         spec.context,
			ModelConfigID:   spec.preloaded.modelConfigID.UUID,
			ReasoningEffort: spec.preloaded.reasoningEffort,
		}
	} else {
		var err error
		//nolint:gocritic // Chatd reads organization-scoped runtime configuration.
		override, err = p.db.GetChatOrganizationModelOverride(
			dbauthz.AsChatd(ctx),
			database.GetChatOrganizationModelOverrideParams{
				OrganizationID: spec.organizationID,
				Context:        spec.context,
			},
		)
		if errors.Is(err, sql.ErrNoRows) {
			return resolvedModelOverride{}, nil
		}
		if err != nil {
			return resolvedModelOverride{}, xerrors.Errorf("get %s model override: %w", label, err)
		}
	}

	resolved := resolvedModelOverride{
		ReasoningEffort: ptr.FromNullString(override.ReasoningEffort),
		Set:             true,
	}
	modelConfig, provider, err := p.resolveModelConfigAndProvider(
		ctx,
		spec.ownerID,
		override.ModelConfigID,
	)
	if err != nil {
		switch {
		case !modelConfigUnavailable(err):
			return resolved, xerrors.Errorf("resolve %s model override %s: %w", label, override.ModelConfigID, err)
		case !spec.failIfUnavailable:
			p.logger.Info(ctx,
				"model override is unavailable, using default model",
				slog.F("override_context", spec.context),
				slog.F("model_config_id", override.ModelConfigID),
				slog.Error(err),
			)
			return resolvedModelOverride{Unavailable: true}, nil
		case errors.Is(err, errInvalidModelOverrideMetadata):
			return resolved, xerrors.Errorf(
				"%s model override metadata is invalid for %s: %w",
				label,
				override.ModelConfigID,
				err,
			)
		default:
			return resolved, xerrors.Errorf("%s model override is unavailable: %s", label, override.ModelConfigID)
		}
	}

	providerName := chatprovider.NormalizeProvider(string(provider.Type))
	usable, err := p.providerAuthAvailable(ctx, spec.ownerID, provider)
	if err != nil {
		return resolvedModelOverride{}, xerrors.Errorf("check provider credentials: %w", err)
	}
	if !usable {
		if spec.failIfNoProviderKey {
			return resolved, xerrors.Errorf(
				"%s model override credentials are unavailable for provider %q",
				label,
				providerName,
			)
		}
		p.logger.Info(ctx,
			"model override credentials are unavailable, using default model",
			slog.F("override_context", spec.context),
			slog.F("model_config_id", override.ModelConfigID),
			slog.F("provider", providerName),
		)
		return resolvedModelOverride{Unavailable: true}, nil
	}

	resolvedProvider, resolvedModel, err := chatprovider.ResolveModelWithProviderHint(modelConfig.Model, providerName)
	if err != nil {
		return resolved, xerrors.Errorf("resolve %s model override identity: %w", label, err)
	}
	resolved.Config = modelConfig
	resolved.ResolvedProvider = resolvedProvider
	resolved.ResolvedModel = resolvedModel
	return resolved, nil
}

// modelConfigUnavailable reports whether err from a model config lookup means
// the config cannot be used, as opposed to a failed lookup.
func modelConfigUnavailable(err error) bool {
	return errors.Is(err, sql.ErrNoRows) ||
		errors.Is(err, errInvalidModelOverrideMetadata) ||
		dbauthz.IsNotAuthorizedError(err)
}

func modelOverrideErrorLabel(overrideContext string) string {
	return strings.ReplaceAll(overrideContext, "_", " ")
}

// resolveModelConfigAndProvider returns an enabled model config that the owner
// may read, with its enabled provider. The provider's type is one that
// chatprovider.NormalizeProvider knows.
func (p *Server) resolveModelConfigAndProvider(
	ctx context.Context,
	ownerID uuid.UUID,
	modelConfigID uuid.UUID,
) (database.ChatModelConfig, database.AIProviderSummary, error) {
	if modelConfigID == uuid.Nil {
		return database.ChatModelConfig{}, database.AIProviderSummary{}, sql.ErrNoRows
	}
	modelCtx, err := p.callerModelConfigContext(ctx, ownerID)
	if err != nil {
		return database.ChatModelConfig{}, database.AIProviderSummary{}, err
	}
	modelConfig, err := p.db.GetChatModelConfigByID(modelCtx, modelConfigID)
	if err != nil {
		return database.ChatModelConfig{}, database.AIProviderSummary{}, err
	}
	if !modelConfig.Enabled || !modelConfig.AIProviderID.Valid {
		return database.ChatModelConfig{}, database.AIProviderSummary{}, sql.ErrNoRows
	}
	//nolint:gocritic // Provider summaries hold no secret.
	provider, err := p.db.GetAIProviderSummaryByID(dbauthz.AsAIProviderMetadataReader(ctx), modelConfig.AIProviderID.UUID)
	if err != nil {
		return database.ChatModelConfig{}, database.AIProviderSummary{}, err
	}
	if err := checkModelProvider(modelConfig, provider); err != nil {
		return database.ChatModelConfig{}, database.AIProviderSummary{}, err
	}
	return modelConfig, provider, nil
}

// checkModelProvider reports whether modelConfig is usable through provider,
// with the errors that modelConfigUnavailable knows.
func checkModelProvider(modelConfig database.ChatModelConfig, provider database.AIProviderSummary) error {
	if !provider.Enabled {
		return sql.ErrNoRows
	}
	providerName := chatprovider.NormalizeProvider(string(provider.Type))
	if providerName == "" {
		return errInvalidModelOverrideMetadata
	}
	if _, _, err := chatprovider.ResolveModelWithProviderHint(modelConfig.Model, providerName); err != nil {
		return errInvalidModelOverrideMetadata
	}
	return nil
}
