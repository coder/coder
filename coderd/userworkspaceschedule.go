package coderd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/codersdk"
)

// defaultWorkspaceSchedule is the JSON value stored in user_configs under
// the default_workspace_schedule key.
type defaultWorkspaceSchedule struct {
	AutostartSchedule string `json:"autostart_schedule"`
	// TTLMillis nil means workspaces use the template's default TTL.
	TTLMillis *int64 `json:"ttl_ms"`
}

// getDefaultWorkspaceSchedule returns the user's saved default schedule, or
// a zero value when the user has not saved one.
func getDefaultWorkspaceSchedule(ctx context.Context, db database.Store, userID uuid.UUID) (defaultWorkspaceSchedule, error) {
	value, err := db.GetUserDefaultWorkspaceSchedule(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultWorkspaceSchedule{}, nil
	}
	if err != nil {
		return defaultWorkspaceSchedule{}, xerrors.Errorf("get user default workspace schedule: %w", err)
	}
	var sched defaultWorkspaceSchedule
	if err := json.Unmarshal([]byte(value), &sched); err != nil {
		return defaultWorkspaceSchedule{}, xerrors.Errorf("unmarshal user default workspace schedule: %w", err)
	}
	return sched, nil
}

func (s defaultWorkspaceSchedule) sdk() codersdk.UserDefaultWorkspaceSchedule {
	return codersdk.UserDefaultWorkspaceSchedule{
		AutostartSchedule: s.AutostartSchedule,
		TTLMillis:         s.TTLMillis,
	}
}

// @Summary Get user default workspace schedule
// @ID get-user-default-workspace-schedule
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, name, or me"
// @Success 200 {object} codersdk.UserDefaultWorkspaceSchedule
// @Router /api/v2/users/{user}/workspace-schedule [get]
func (api *API) userDefaultWorkspaceSchedule(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
	)

	sched, err := getDefaultWorkspaceSchedule(ctx, api.Database, user.ID)
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		writeUserSettingsReadError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, sched.sdk())
}
