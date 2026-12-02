package coderd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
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

// getDefaultWorkspaceSchedule returns the user's saved default schedule.
// The boolean is false when the user has not saved one.
func getDefaultWorkspaceSchedule(ctx context.Context, db database.Store, userID uuid.UUID) (defaultWorkspaceSchedule, bool, error) {
	value, err := db.GetUserDefaultWorkspaceSchedule(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultWorkspaceSchedule{}, false, nil
	}
	if err != nil {
		return defaultWorkspaceSchedule{}, false, xerrors.Errorf("get user default workspace schedule: %w", err)
	}
	var sched defaultWorkspaceSchedule
	if err := json.Unmarshal([]byte(value), &sched); err != nil {
		return defaultWorkspaceSchedule{}, false, xerrors.Errorf("unmarshal user default workspace schedule: %w", err)
	}
	return sched, true, nil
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

	resp, err := userDefaultWorkspaceScheduleResponse(ctx, api.Database, user.ID)
	if err != nil {
		writeUserSettingsReadError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// @Summary Update user default workspace schedule
// @ID update-user-default-workspace-schedule
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Users
// @Param user path string true "User ID, name, or me"
// @Param request body codersdk.UpdateUserDefaultWorkspaceScheduleRequest true "New default workspace schedule"
// @Success 200 {object} codersdk.UserDefaultWorkspaceSchedule
// @Router /api/v2/users/{user}/workspace-schedule [put]
func (api *API) putUserDefaultWorkspaceSchedule(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
	)

	var req codersdk.UpdateUserDefaultWorkspaceScheduleRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if _, err := validWorkspaceSchedule(&req.AutostartSchedule); err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid autostart schedule.",
			Validations: []codersdk.ValidationError{{Field: "autostart_schedule", Detail: err.Error()}},
		})
		return
	}
	// A zero template default keeps an omitted TTL unset, so the template's
	// own default applies to each workspace.
	ttl, err := validWorkspaceTTLMillis(req.TTLMillis, 0)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid time until shutdown.",
			Validations: []codersdk.ValidationError{{Field: "ttl_ms", Detail: err.Error()}},
		})
		return
	}
	sched := defaultWorkspaceSchedule{AutostartSchedule: req.AutostartSchedule}
	if ttl.Valid {
		millis := time.Duration(ttl.Int64).Milliseconds()
		sched.TTLMillis = &millis
	}

	value, err := json.Marshal(sched)
	if err == nil {
		_, err = api.Database.UpdateUserDefaultWorkspaceSchedule(ctx, database.UpdateUserDefaultWorkspaceScheduleParams{
			UserID:                   user.ID,
			DefaultWorkspaceSchedule: string(value),
		})
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error updating default workspace schedule.",
			Detail:  err.Error(),
		})
		return
	}

	resp, err := userDefaultWorkspaceScheduleResponse(ctx, api.Database, user.ID)
	if err != nil {
		writeUserSettingsReadError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

func userDefaultWorkspaceScheduleResponse(ctx context.Context, db database.Store, userID uuid.UUID) (codersdk.UserDefaultWorkspaceSchedule, error) {
	sched, set, err := getDefaultWorkspaceSchedule(ctx, db, userID)
	if err != nil {
		return codersdk.UserDefaultWorkspaceSchedule{}, err
	}
	linked, err := db.GetDefaultScheduleLinkedWorkspaceIDs(ctx, userID)
	if err != nil {
		return codersdk.UserDefaultWorkspaceSchedule{}, xerrors.Errorf("get linked workspaces: %w", err)
	}
	return codersdk.UserDefaultWorkspaceSchedule{
		Set:                set,
		AutostartSchedule:  sched.AutostartSchedule,
		TTLMillis:          sched.TTLMillis,
		LinkedWorkspaceIDs: append([]uuid.UUID{}, linked...),
	}, nil
}
