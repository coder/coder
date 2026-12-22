package codersdk

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// ChatAutomationKind is what starts a chat automation.
type ChatAutomationKind string

const (
	ChatAutomationKindSchedule ChatAutomationKind = "schedule"
	// ChatAutomationKindMCPEvent runs when an MCP server reports an event
	// that the automation subscribes to.
	ChatAutomationKindMCPEvent ChatAutomationKind = "mcp_event"
)

// ChatAutomationTargetMode is where a chat automation sends its prompt.
type ChatAutomationTargetMode string

const (
	// ChatAutomationTargetModeExistingChat sends every message to one chat.
	ChatAutomationTargetModeExistingChat ChatAutomationTargetMode = "existing_chat"
	// ChatAutomationTargetModeNewChat starts a new chat for each accepted run.
	ChatAutomationTargetModeNewChat ChatAutomationTargetMode = "new_chat"
)

// ChatAutomationRunOutcome is how the latest run of an automation ended.
type ChatAutomationRunOutcome string

const (
	ChatAutomationRunOutcomeAccepted ChatAutomationRunOutcome = "accepted"
	ChatAutomationRunOutcomeSkipped  ChatAutomationRunOutcome = "skipped"
	ChatAutomationRunOutcomeRefused  ChatAutomationRunOutcome = "refused"
)

// ChatAutomationLastRun is the latest run of an automation. It is one
// record, not a history.
type ChatAutomationLastRun struct {
	At      time.Time                `json:"at" format:"date-time"`
	Outcome ChatAutomationRunOutcome `json:"outcome" enums:"accepted,skipped,refused"`
	// Reason says why a run was skipped or refused. It is empty otherwise.
	Reason string     `json:"reason"`
	ChatID *uuid.UUID `json:"chat_id" format:"uuid"`
	// UnacceptedCount is how many runs were skipped or refused since the
	// last accepted run.
	UnacceptedCount int32 `json:"unaccepted_count"`
}

// ChatAutomationChat identifies a chat that an automation refers to. The API
// sets it only when the caller can read the chat.
type ChatAutomationChat struct {
	ID       uuid.UUID `json:"id" format:"uuid"`
	Title    string    `json:"title"`
	Archived bool      `json:"archived"`
}

// ChatAutomationEvent is the MCP event that an mcp_event automation
// subscribes to.
type ChatAutomationEvent struct {
	// MCPServerConfigID is null after the MCP server config is deleted.
	MCPServerConfigID *uuid.UUID     `json:"mcp_server_config_id" format:"uuid"`
	EventName         string         `json:"event_name"`
	Arguments         map[string]any `json:"arguments"`
	Delivery          string         `json:"delivery" enums:"poll,webhook"`
	// State is pending while a webhook subscribe runs, and terminated after
	// the server ends the subscription. A terminated subscription receives
	// no more events.
	State string `json:"state" enums:"pending,active,terminated"`
}

// ChatAutomation sends a saved prompt to a chat as its owner, on a schedule
// or when an MCP event arrives.
type ChatAutomation struct {
	ID              uuid.UUID                `json:"id" format:"uuid"`
	OrganizationID  uuid.UUID                `json:"organization_id" format:"uuid"`
	OwnerID         uuid.UUID                `json:"owner_id" format:"uuid"`
	Owner           MinimalUser              `json:"owner"`
	Name            string                   `json:"name"`
	Kind            ChatAutomationKind       `json:"kind" enums:"schedule,mcp_event"`
	Enabled         bool                     `json:"enabled"`
	TargetMode      ChatAutomationTargetMode `json:"target_mode" enums:"existing_chat,new_chat"`
	TargetChatID    *uuid.UUID               `json:"target_chat_id" format:"uuid"`
	TargetChat      *ChatAutomationChat      `json:"target_chat"`
	CreatedByChatID *uuid.UUID               `json:"created_by_chat_id" format:"uuid"`
	CreatedByChat   *ChatAutomationChat      `json:"created_by_chat"`
	// NewChatModelConfigID and ProjectID apply to new_chat automations.
	NewChatModelConfigID *uuid.UUID `json:"new_chat_model_config_id" format:"uuid"`
	ProjectID            *uuid.UUID `json:"project_id" format:"uuid"`
	Prompt               string     `json:"prompt"`
	ScheduleCron         *string    `json:"schedule_cron"`
	ScheduleTimeZone     *string    `json:"schedule_time_zone"`
	// Event is set for mcp_event automations.
	Event *ChatAutomationEvent `json:"event"`
	// ScheduleNextRunAt is the occurrence that the scheduler runs next.
	ScheduleNextRunAt *time.Time `json:"schedule_next_run_at" format:"date-time"`
	// NextRunTimes lists up to five upcoming runs of an enabled schedule.
	NextRunTimes []time.Time `json:"next_run_times" format:"date-time" typescript:",notnull"`
	// LastRun is null until the first run.
	LastRun   *ChatAutomationLastRun `json:"last_run"`
	CreatedAt time.Time              `json:"created_at" format:"date-time"`
	UpdatedAt time.Time              `json:"updated_at" format:"date-time"`
}

// CreateChatAutomationRequest creates a schedule automation that the caller
// owns. The only validate tag is required: the request reader echoes the
// value of a field that fails a tag, and a missing field has an empty value.
type CreateChatAutomationRequest struct {
	Name string `json:"name" validate:"required"`
	// Enabled defaults to true.
	Enabled    *bool                    `json:"enabled,omitempty"`
	TargetMode ChatAutomationTargetMode `json:"target_mode" validate:"required" enums:"existing_chat,new_chat"`
	// TargetChatID is the root chat, owned by the caller, of an
	// existing_chat automation.
	TargetChatID *uuid.UUID `json:"target_chat_id,omitempty" format:"uuid"`
	// NewChatModelConfigID and ProjectID apply to new_chat automations.
	NewChatModelConfigID *uuid.UUID `json:"new_chat_model_config_id,omitempty" format:"uuid"`
	ProjectID            *uuid.UUID `json:"project_id,omitempty" format:"uuid"`
	// ScheduleCron is a five-field cron expression that runs at most every
	// five minutes, and ScheduleTimeZone is an IANA time zone name.
	ScheduleCron     string `json:"schedule_cron" validate:"required"`
	ScheduleTimeZone string `json:"schedule_time_zone" validate:"required"`
	Prompt           string `json:"prompt" validate:"required"`
}

// UpdateChatAutomationRequest changes only the supplied fields. Only the
// owner may edit settings other than Enabled. Supplying TargetMode replaces
// the entire target, including clearing an omitted project.
type UpdateChatAutomationRequest struct {
	Enabled              *bool                     `json:"enabled,omitempty"`
	Name                 *string                   `json:"name,omitempty"`
	Prompt               *string                   `json:"prompt,omitempty"`
	ScheduleCron         *string                   `json:"schedule_cron,omitempty"`
	ScheduleTimeZone     *string                   `json:"schedule_time_zone,omitempty"`
	TargetMode           *ChatAutomationTargetMode `json:"target_mode,omitempty" enums:"existing_chat,new_chat"`
	TargetChatID         *uuid.UUID                `json:"target_chat_id,omitempty" format:"uuid"`
	NewChatModelConfigID *uuid.UUID                `json:"new_chat_model_config_id,omitempty" format:"uuid"`
	ProjectID            *uuid.UUID                `json:"project_id,omitempty" format:"uuid"`
}

// ChatAutomationRunResult is the outcome of a Run now request.
type ChatAutomationRunResult struct {
	Outcome ChatAutomationRunOutcome `json:"outcome" enums:"accepted,skipped,refused"`
	// Reason says why the run was skipped or refused. It is empty otherwise.
	Reason string `json:"reason"`
	// ChatID is the target chat, or the chat a new_chat run created.
	ChatID *uuid.UUID `json:"chat_id" format:"uuid"`
}

func chatAutomationsPath(organizationID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/organizations/%s/chats/automations", organizationID)
}

// CreateChatAutomation creates a schedule automation that the caller owns.
func (c *ExperimentalClient) CreateChatAutomation(ctx context.Context, organizationID uuid.UUID, req CreateChatAutomationRequest) (ChatAutomation, error) {
	return requestJSON[ChatAutomation](ctx, c.Client, http.MethodPost, chatAutomationsPath(organizationID), http.StatusCreated, req)
}

// ChatAutomations lists the chat automations that the caller can read in an
// organization. owner is "me", a user ID or a username, or empty for every
// owner.
func (c *ExperimentalClient) ChatAutomations(ctx context.Context, organizationID uuid.UUID, owner string) ([]ChatAutomation, error) {
	return c.ChatAutomationsWithFilter(ctx, organizationID, ChatAutomationsFilter{Owner: owner})
}

// ChatAutomationsFilter narrows the automations within an organization.
type ChatAutomationsFilter struct {
	Owner   string `json:"owner,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
	Search  string `json:"q,omitempty"`
}

// ChatAutomationsWithFilter lists matching automations the caller can read.
func (c *ExperimentalClient) ChatAutomationsWithFilter(ctx context.Context, organizationID uuid.UUID, filter ChatAutomationsFilter) ([]ChatAutomation, error) {
	opts := []RequestOption{WithQueryParam("owner", filter.Owner), WithQueryParam("q", filter.Search)}
	if filter.Enabled != nil {
		opts = append(opts, WithQueryParam("enabled", strconv.FormatBool(*filter.Enabled)))
	}
	return requestJSON[[]ChatAutomation](ctx, c.Client, http.MethodGet, chatAutomationsPath(organizationID), http.StatusOK, nil, opts...)
}

// ChatAutomationsForChat lists readable automations targeting the chat and the
// automation that created it, including paused automations.
func (c *ExperimentalClient) ChatAutomationsForChat(ctx context.Context, chatID uuid.UUID) ([]ChatAutomation, error) {
	return requestJSON[[]ChatAutomation](ctx, c.Client, http.MethodGet, fmt.Sprintf("/api/experimental/chats/%s/automations", chatID), http.StatusOK, nil)
}

// ChatAutomation gets a chat automation.
func (c *ExperimentalClient) ChatAutomation(ctx context.Context, organizationID, automationID uuid.UUID) (ChatAutomation, error) {
	return requestJSON[ChatAutomation](ctx, c.Client, http.MethodGet, fmt.Sprintf("%s/%s", chatAutomationsPath(organizationID), automationID), http.StatusOK, nil)
}

// DeleteChatAutomation deletes a chat automation.
func (c *ExperimentalClient) DeleteChatAutomation(ctx context.Context, organizationID, automationID uuid.UUID) error {
	return requestNoContent(ctx, c.Client, http.MethodDelete, fmt.Sprintf("%s/%s", chatAutomationsPath(organizationID), automationID), nil)
}

// UpdateChatAutomation edits a chat automation.
func (c *ExperimentalClient) UpdateChatAutomation(ctx context.Context, organizationID, automationID uuid.UUID, req UpdateChatAutomationRequest) (ChatAutomation, error) {
	return requestJSON[ChatAutomation](ctx, c.Client, http.MethodPatch, fmt.Sprintf("%s/%s", chatAutomationsPath(organizationID), automationID), http.StatusOK, req)
}

// RunChatAutomation sends the saved prompt of an enabled schedule now and
// returns the outcome.
func (c *ExperimentalClient) RunChatAutomation(ctx context.Context, organizationID, automationID uuid.UUID) (ChatAutomationRunResult, error) {
	return requestJSON[ChatAutomationRunResult](ctx, c.Client, http.MethodPost, fmt.Sprintf("%s/%s/runs", chatAutomationsPath(organizationID), automationID), http.StatusOK, nil)
}
