package coderd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/schedule"
	"github.com/coder/coder/v2/coderd/schedule/cron"
	"github.com/coder/coder/v2/codersdk"
)

// getDefaultWorkspaceSchedule returns the user's saved default schedule, or
// a zero value when the user has not saved one. The schedule is stored in
// user_configs under the default_workspace_schedule key as SDK JSON.
func getDefaultWorkspaceSchedule(ctx context.Context, db database.Store, userID uuid.UUID) (codersdk.UserDefaultWorkspaceSchedule, error) {
	value, err := db.GetUserDefaultWorkspaceSchedule(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return codersdk.UserDefaultWorkspaceSchedule{}, nil
	}
	if err != nil {
		return codersdk.UserDefaultWorkspaceSchedule{}, xerrors.Errorf("get user default workspace schedule: %w", err)
	}
	var sched codersdk.UserDefaultWorkspaceSchedule
	if err := json.Unmarshal([]byte(value), &sched); err != nil {
		return codersdk.UserDefaultWorkspaceSchedule{}, xerrors.Errorf("unmarshal user default workspace schedule: %w", err)
	}
	return sched, nil
}

// @Summary Get user default workspace schedule
// @Description Returns the schedule that the user's new workspaces get when created without one, or an empty schedule if none is saved.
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
	httpapi.Write(ctx, rw, http.StatusOK, sched)
}

// @Summary Update user default workspace schedule
// @Description Saves the schedule that the user's new workspaces get when created without one. An empty autostart schedule turns autostart off, and an omitted TTL keeps each template's default.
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

	var req defaultWorkspaceScheduleRequestBody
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
	// Save the timezone explicitly. A schedule without one runs in UTC, and
	// a client that fills in a missing timezone would otherwise move it.
	if req.AutostartSchedule != "" {
		sched, err := cron.Weekly(req.AutostartSchedule)
		if err != nil {
			httpapi.InternalServerError(rw, err)
			return
		}
		req.AutostartSchedule = sched.String()
	}
	// A zero default keeps an omitted TTL unset, so each template's default applies.
	ttl, err := validWorkspaceTTLMillis(req.TTLMillis, 0)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid time until shutdown.",
			Validations: []codersdk.ValidationError{{Field: "ttl_ms", Detail: err.Error()}},
		})
		return
	}
	sched := codersdk.UserDefaultWorkspaceSchedule{AutostartSchedule: req.AutostartSchedule}
	if ttl.Valid {
		millis := time.Duration(ttl.Int64).Milliseconds()
		sched.TTLMillis = &millis
	}

	value, err := json.Marshal(sched)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error encoding default workspace schedule.",
			Detail:  err.Error(),
		})
		return
	}
	_, err = api.Database.UpdateUserDefaultWorkspaceSchedule(ctx, database.UpdateUserDefaultWorkspaceScheduleParams{
		UserID:                   user.ID,
		DefaultWorkspaceSchedule: string(value),
	})
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error updating default workspace schedule.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, sched)
}

// defaultWorkspaceScheduleRequestBody rejects a null body, which would
// otherwise decode to an empty request and clear the saved default.
type defaultWorkspaceScheduleRequestBody struct {
	codersdk.UpdateUserDefaultWorkspaceScheduleRequest
}

func (b *defaultWorkspaceScheduleRequestBody) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return xerrors.New("request body must be an object, not null")
	}
	return json.Unmarshal(data, &b.UpdateUserDefaultWorkspaceScheduleRequest)
}

// withDefaultSchedule sets the autostart schedule, next start, and TTL of a
// workspace from the default schedule. Parts the template does not let users
// change are left alone. An unset default TTL means the template's default.
func withDefaultSchedule(now time.Time, sched codersdk.UserDefaultWorkspaceSchedule, templateSchedule schedule.TemplateScheduleOptions, ws *database.WorkspaceTable) error {
	if templateSchedule.UserAutostartEnabled {
		dbSched, err := validWorkspaceSchedule(&sched.AutostartSchedule)
		if err != nil {
			return xerrors.Errorf("parse default autostart schedule: %w", err)
		}
		ws.AutostartSchedule, ws.NextStartAt = dbSched, sql.NullTime{}
		if dbSched.Valid {
			next, err := schedule.NextAllowedAutostart(now, dbSched.String, templateSchedule)
			// Like an explicit schedule on create, a default with none of the
			// template's allowed days is kept, with no next start.
			if err != nil && !errors.Is(err, schedule.ErrNoAllowedAutostart) {
				return xerrors.Errorf("calculate next autostart: %w", err)
			}
			if err == nil {
				ws.NextStartAt = sql.NullTime{Valid: true, Time: dbtime.Time(next.UTC())}
			}
		}
	}
	if templateSchedule.UserAutostopEnabled {
		ttl, err := validWorkspaceTTLMillis(sched.TTLMillis, templateSchedule.DefaultTTL)
		if err != nil {
			return xerrors.Errorf("parse default ttl: %w", err)
		}
		ws.TTL = ttl
	}
	return nil
}
