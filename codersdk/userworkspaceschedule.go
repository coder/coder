package codersdk

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
)

// UserDefaultWorkspaceSchedule is the autostart and autostop schedule a user
// applies to their workspaces by default.
type UserDefaultWorkspaceSchedule struct {
	// Set reports whether the user has saved a default schedule.
	Set bool `json:"set"`
	// AutostartSchedule is a weekly cron expression with a CRON_TZ prefix.
	// Empty means autostart is off.
	AutostartSchedule string `json:"autostart_schedule"`
	// TTLMillis is how long a workspace runs after it starts. Nil means the
	// workspace uses the template's default TTL.
	TTLMillis *int64 `json:"ttl_ms,omitempty"`
	// LinkedWorkspaceIDs lists the user's workspaces that follow this
	// schedule. Saving the schedule updates them.
	LinkedWorkspaceIDs []uuid.UUID `json:"linked_workspace_ids" format:"uuid"`
}

// UpdateUserDefaultWorkspaceScheduleRequest saves a user's default workspace
// schedule.
type UpdateUserDefaultWorkspaceScheduleRequest struct {
	// AutostartSchedule and TTLMillis follow UserDefaultWorkspaceSchedule.
	AutostartSchedule string `json:"autostart_schedule"`
	TTLMillis         *int64 `json:"ttl_ms,omitempty"`
}

// UserDefaultWorkspaceSchedule fetches the default workspace schedule of a
// user.
func (c *Client) UserDefaultWorkspaceSchedule(ctx context.Context, user string) (UserDefaultWorkspaceSchedule, error) {
	res, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/users/%s/workspace-schedule", user), nil)
	if err != nil {
		return UserDefaultWorkspaceSchedule{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return UserDefaultWorkspaceSchedule{}, ReadBodyAsError(res)
	}
	var resp UserDefaultWorkspaceSchedule
	return resp, ReadBodyAsJSON(res, &resp)
}

// UpdateUserDefaultWorkspaceSchedule saves the default workspace schedule of
// a user.
func (c *Client) UpdateUserDefaultWorkspaceSchedule(ctx context.Context, user string, req UpdateUserDefaultWorkspaceScheduleRequest) (UserDefaultWorkspaceSchedule, error) {
	res, err := c.Request(ctx, http.MethodPut, fmt.Sprintf("/api/v2/users/%s/workspace-schedule", user), req)
	if err != nil {
		return UserDefaultWorkspaceSchedule{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return UserDefaultWorkspaceSchedule{}, ReadBodyAsError(res)
	}
	var resp UserDefaultWorkspaceSchedule
	return resp, ReadBodyAsJSON(res, &resp)
}
