package codersdk

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
)

// UserDefaultWorkspaceSchedule is the autostart and autostop schedule that
// new workspaces of a user get when their create request sets neither.
// A user who has not saved a default gets both fields empty.
type UserDefaultWorkspaceSchedule struct {
	// AutostartSchedule is a weekly cron expression with a CRON_TZ prefix.
	// Empty means autostart is off.
	AutostartSchedule string `json:"autostart_schedule"`
	// TTLMillis is how long a workspace runs after it starts. Zero or nil
	// means the workspace uses the template's default TTL.
	TTLMillis *int64 `json:"ttl_ms,omitempty"`
	// ApplyToExistingWorkspaces, while true, makes each save of the default
	// also copy it onto the user's existing workspaces, except those in
	// ExcludedWorkspaceIDs. A workspace's own schedule can still change between
	// saves.
	ApplyToExistingWorkspaces bool        `json:"apply_to_existing_workspaces,omitempty"`
	ExcludedWorkspaceIDs      []uuid.UUID `json:"excluded_workspace_ids,omitempty" format:"uuid"`
}

// UpdateUserDefaultWorkspaceScheduleRequest saves a user's default workspace
// schedule. All fields follow UserDefaultWorkspaceSchedule, and all are saved.
type UpdateUserDefaultWorkspaceScheduleRequest struct {
	AutostartSchedule         string      `json:"autostart_schedule"`
	TTLMillis                 *int64      `json:"ttl_ms,omitempty"`
	ApplyToExistingWorkspaces bool        `json:"apply_to_existing_workspaces,omitempty"`
	ExcludedWorkspaceIDs      []uuid.UUID `json:"excluded_workspace_ids,omitempty" format:"uuid"`
}

// UserDefaultWorkspaceSchedule fetches the default workspace schedule of a
// user.
func (c *Client) UserDefaultWorkspaceSchedule(ctx context.Context, user string) (UserDefaultWorkspaceSchedule, error) {
	return requestJSON[UserDefaultWorkspaceSchedule](ctx, c, http.MethodGet, fmt.Sprintf("/api/v2/users/%s/workspace-schedule", user), http.StatusOK, nil)
}

// UpdateUserDefaultWorkspaceSchedule saves a user's default workspace schedule.
func (c *Client) UpdateUserDefaultWorkspaceSchedule(ctx context.Context, user string, req UpdateUserDefaultWorkspaceScheduleRequest) (UserDefaultWorkspaceSchedule, error) {
	return requestJSON[UserDefaultWorkspaceSchedule](ctx, c, http.MethodPut, fmt.Sprintf("/api/v2/users/%s/workspace-schedule", user), http.StatusOK, req)
}
