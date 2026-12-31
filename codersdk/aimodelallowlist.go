package codersdk

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
)

// AIModelAllowlist is the group allowlist of an AI Governance model. Members
// of a listed group may use the model through AI Gateway in the model's
// organization.
type AIModelAllowlist struct {
	AIModelID      uuid.UUID `json:"ai_model_id" format:"uuid"`
	OrganizationID uuid.UUID `json:"organization_id" format:"uuid"`
	// Groups is empty when only users with the unrestricted organization role
	// can use the model.
	Groups []AIModelAllowlistGroup `json:"groups"`
}

// AIModelAllowlistGroup is one group on an AI Governance model's allowlist.
type AIModelAllowlistGroup struct {
	ID          uuid.UUID `json:"id" format:"uuid"`
	Name        string    `json:"name"`
	DisplayName string    `json:"display_name"`
	AvatarURL   string    `json:"avatar_url"`
	AddedAt     time.Time `json:"added_at" format:"date-time"`
}

// UpdateAIModelAllowlistRequest replaces the whole allowlist of an AI
// Governance model.
type UpdateAIModelAllowlistRequest struct {
	// GroupIDs is the full allowlist. An empty list clears it. Each group must
	// be in the model's organization and listed once.
	GroupIDs []uuid.UUID `json:"group_ids" validate:"required" format:"uuid"`
}

// AIGroupAllowedModel is an active AI Governance model whose allowlist
// includes a group.
type AIGroupAllowedModel struct {
	AIModelID    uuid.UUID `json:"ai_model_id" format:"uuid"`
	ProviderID   uuid.UUID `json:"provider_id" format:"uuid"`
	ProviderName string    `json:"provider_name"`
	Model        string    `json:"model"`
	AddedAt      time.Time `json:"added_at" format:"date-time"`
}

// AIModelAllowlist returns the group allowlist of one of the organization's
// AI Governance models, in any state.
func (c *ExperimentalClient) AIModelAllowlist(ctx context.Context, organization, id uuid.UUID) (AIModelAllowlist, error) {
	return c.aiModelAllowlistRequest(ctx, http.MethodGet, organization, id, nil)
}

// UpdateAIModelAllowlist replaces the group allowlist of one of the
// organization's active AI Governance models, and returns it.
func (c *ExperimentalClient) UpdateAIModelAllowlist(ctx context.Context, organization, id uuid.UUID, req UpdateAIModelAllowlistRequest) (AIModelAllowlist, error) {
	return c.aiModelAllowlistRequest(ctx, http.MethodPut, organization, id, req)
}

func (c *ExperimentalClient) aiModelAllowlistRequest(ctx context.Context, method string, organization, id uuid.UUID, body any) (AIModelAllowlist, error) {
	res, err := c.Request(ctx, method,
		fmt.Sprintf("/api/experimental/organizations/%s/ai/models/%s/allowlist", organization.String(), id.String()),
		body,
	)
	if err != nil {
		return AIModelAllowlist{}, xerrors.Errorf("make request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AIModelAllowlist{}, ReadBodyAsError(res)
	}
	var allowlist AIModelAllowlist
	return allowlist, ReadBodyAsJSON(res, &allowlist)
}

// AddAIModelAllowlistGroup adds a group to the allowlist of one of the
// organization's active AI Governance models. Adding a group that is already
// on the allowlist succeeds without a change.
func (c *ExperimentalClient) AddAIModelAllowlistGroup(ctx context.Context, organization, id, group uuid.UUID) error {
	return c.aiModelAllowlistGroupRequest(ctx, http.MethodPut, organization, id, group)
}

// RemoveAIModelAllowlistGroup removes a group from the allowlist of one of the
// organization's active AI Governance models. Removing a group that is not on
// the allowlist succeeds without a change.
func (c *ExperimentalClient) RemoveAIModelAllowlistGroup(ctx context.Context, organization, id, group uuid.UUID) error {
	return c.aiModelAllowlistGroupRequest(ctx, http.MethodDelete, organization, id, group)
}

func (c *ExperimentalClient) aiModelAllowlistGroupRequest(ctx context.Context, method string, organization, id, group uuid.UUID) error {
	res, err := c.Request(ctx, method,
		fmt.Sprintf("/api/experimental/organizations/%s/ai/models/%s/allowlist/groups/%s", organization.String(), id.String(), group.String()),
		nil,
	)
	if err != nil {
		return xerrors.Errorf("make request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return ReadBodyAsError(res)
	}
	return nil
}

// GroupAIModels returns the organization's active AI Governance models whose
// allowlist includes the group.
func (c *ExperimentalClient) GroupAIModels(ctx context.Context, organization uuid.UUID, groupName string) ([]AIGroupAllowedModel, error) {
	res, err := c.Request(ctx, http.MethodGet,
		fmt.Sprintf("/api/experimental/organizations/%s/groups/%s/ai/models", organization.String(), url.PathEscape(groupName)),
		nil,
	)
	if err != nil {
		return nil, xerrors.Errorf("make request: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var models []AIGroupAllowedModel
	return models, ReadBodyAsJSON(res, &models)
}
