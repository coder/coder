package coderd

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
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
// @Description While apply_to_existing_workspaces is true, each save also copies the schedule onto the user's existing workspaces, except those in excluded_workspace_ids. Only the user can set it, and it returns `403` for anyone else.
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
	// Another user, such as a User Admin, can save the default but may not
	// see the user's workspaces, so applying it would silently skip them.
	if req.ApplyToExistingWorkspaces && httpmw.APIKey(r).UserID != user.ID {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "Only the user can apply their default schedule to their existing workspaces.",
		})
		return
	}
	sched := req.UserDefaultWorkspaceSchedule
	sched.TTLMillis = nil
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
	var changes []workspaceScheduleChange
	err = api.Database.InTx(func(tx database.Store) error {
		_, err := tx.UpdateUserDefaultWorkspaceSchedule(ctx, database.UpdateUserDefaultWorkspaceScheduleParams{
			UserID:                   user.ID,
			DefaultWorkspaceSchedule: string(value),
		})
		if err != nil {
			return xerrors.Errorf("update default workspace schedule: %w", err)
		}
		if !sched.ApplyToExistingWorkspaces {
			return nil
		}
		changes, err = api.applyDefaultScheduleToWorkspaces(ctx, tx, user.ID, sched.ExcludedWorkspaceIDs, sched)
		return err
	}, nil)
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
	api.auditWorkspaceScheduleChanges(ctx, r, changes)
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

type workspaceScheduleChange struct {
	old, new database.WorkspaceTable
}

// applyDefaultScheduleToWorkspaces writes the default schedule onto every
// non-deleted workspace of the owner except the excluded ones. A TTL change
// takes effect on each workspace's next build.
func (api *API) applyDefaultScheduleToWorkspaces(ctx context.Context, tx database.Store, ownerID uuid.UUID, excluded []uuid.UUID, sched codersdk.UserDefaultWorkspaceSchedule) ([]workspaceScheduleChange, error) {
	rows, err := tx.GetWorkspaces(ctx, database.GetWorkspacesParams{OwnerID: ownerID})
	if err != nil {
		return nil, xerrors.Errorf("get owner workspaces: %w", err)
	}
	var changes []workspaceScheduleChange
	for _, row := range rows {
		if slices.Contains(excluded, row.ID) {
			continue
		}
		workspace, err := tx.GetWorkspaceByID(ctx, row.ID)
		if err != nil {
			return nil, xerrors.Errorf("get workspace: %w", err)
		}
		templateSchedule, err := (*api.TemplateScheduleStore.Load()).Get(ctx, tx, workspace.TemplateID)
		// Like the workspace list, skip workspaces on templates the user can
		// no longer read, so one of them does not block the whole save.
		if httpapi.Is404Error(err) {
			continue
		}
		if err != nil {
			return nil, xerrors.Errorf("get template schedule: %w", err)
		}
		change := workspaceScheduleChange{old: workspace.WorkspaceTable(), new: workspace.WorkspaceTable()}
		if err := withDefaultSchedule(api.Clock.Now(), sched, templateSchedule, &change.new); err != nil {
			return nil, err
		}
		// A start that is due but not yet picked up by the lifecycle
		// executor would otherwise move to the next day.
		if change.new.AutostartSchedule == change.old.AutostartSchedule {
			change.new.NextStartAt = change.old.NextStartAt
		}
		// Write only what changed, so a stale read does not restore a value
		// the template admin changed meanwhile, such as an enforced TTL.
		if change.new.AutostartSchedule != change.old.AutostartSchedule || change.new.NextStartAt != change.old.NextStartAt {
			if err := tx.UpdateWorkspaceAutostart(ctx, database.UpdateWorkspaceAutostartParams{
				ID:                workspace.ID,
				AutostartSchedule: change.new.AutostartSchedule,
				NextStartAt:       change.new.NextStartAt,
			}); err != nil {
				return nil, xerrors.Errorf("update workspace autostart: %w", err)
			}
		}
		if change.new.TTL != change.old.TTL {
			if err := tx.UpdateWorkspaceTTL(ctx, database.UpdateWorkspaceTTLParams{ID: workspace.ID, TTL: change.new.TTL}); err != nil {
				return nil, xerrors.Errorf("update workspace ttl: %w", err)
			}
		}
		// Database triggers can change the row, for example clearing the next
		// start of a dormant workspace, so audit what was saved.
		saved, err := tx.GetWorkspaceByID(ctx, workspace.ID)
		if err != nil {
			return nil, xerrors.Errorf("get updated workspace: %w", err)
		}
		change.new = saved.WorkspaceTable()
		changes = append(changes, change)
	}
	return changes, nil
}

// auditWorkspaceScheduleChanges records one audit log per workspace whose
// schedule changed. Call it after the transaction commits.
func (api *API) auditWorkspaceScheduleChanges(ctx context.Context, r *http.Request, changes []workspaceScheduleChange) {
	auditor := api.Auditor.Load()
	for _, change := range changes {
		if change.old.AutostartSchedule == change.new.AutostartSchedule && change.old.TTL == change.new.TTL {
			continue
		}
		audit.BackgroundAudit(context.WithoutCancel(ctx), &audit.BackgroundAuditParams[database.WorkspaceTable]{
			Audit:          *auditor,
			Log:            api.Logger,
			UserID:         httpmw.APIKey(r).UserID,
			RequestID:      httpmw.RequestID(r),
			Status:         http.StatusOK,
			IP:             r.RemoteAddr,
			UserAgent:      r.UserAgent(),
			Action:         database.AuditActionWrite,
			OrganizationID: change.new.OrganizationID,
			Old:            change.old,
			New:            change.new,
		})
	}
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
		nextStartAt, err := nextWorkspaceStartAt(now, dbSched, templateSchedule)
		// Like an explicit schedule on create, a default with none of the
		// template's allowed days is kept, with no next start.
		if err != nil && !errors.Is(err, schedule.ErrNoAllowedAutostart) {
			return err
		}
		ws.AutostartSchedule, ws.NextStartAt = dbSched, nextStartAt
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

// nextWorkspaceStartAt returns when a workspace on the autostart schedule
// starts next, within the days the template allows. It is unset when
// autostart is off.
func nextWorkspaceStartAt(now time.Time, autostart sql.NullString, templateSchedule schedule.TemplateScheduleOptions) (sql.NullTime, error) {
	if !autostart.Valid {
		return sql.NullTime{}, nil
	}
	next, err := schedule.NextAllowedAutostart(now, autostart.String, templateSchedule)
	if err != nil {
		return sql.NullTime{}, xerrors.Errorf("calculate next autostart: %w", err)
	}
	return sql.NullTime{Valid: true, Time: dbtime.Time(next.UTC())}, nil
}
