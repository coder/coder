package coderd

import (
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
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/schedule"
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
	if err != nil {
		httpapi.InternalServerError(rw, err)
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
		if req.ApplyToExistingWorkspaces {
			if err := linkOwnerWorkspaces(ctx, tx, user.ID, req.ExcludedWorkspaceIDs); err != nil {
				return err
			}
		}
		// Linked workspaces follow the default, so every save rewrites them.
		linked, err := tx.GetDefaultScheduleLinkedWorkspaceIDs(ctx, user.ID)
		if err != nil {
			return xerrors.Errorf("get linked workspaces: %w", err)
		}
		for _, id := range linked {
			change, err := api.applyDefaultWorkspaceSchedule(ctx, tx, id, sched)
			if err != nil {
				return err
			}
			changes = append(changes, change)
		}
		return nil
	}, nil)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error updating default workspace schedule.",
			Detail:  err.Error(),
		})
		return
	}
	api.auditWorkspaceScheduleChanges(ctx, r, changes)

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

// linkOwnerWorkspaces links every non-deleted workspace of the owner to the
// default schedule, and unlinks the excluded ones.
func linkOwnerWorkspaces(ctx context.Context, tx database.Store, ownerID uuid.UUID, excluded []uuid.UUID) error {
	workspaces, err := tx.GetWorkspaces(ctx, database.GetWorkspacesParams{OwnerID: ownerID})
	if err != nil {
		return xerrors.Errorf("get owner workspaces: %w", err)
	}
	for _, ws := range workspaces {
		if slices.Contains(excluded, ws.ID) {
			err = tx.UnlinkWorkspaceFromDefaultSchedule(ctx, ws.ID)
		} else {
			err = tx.LinkWorkspaceToDefaultSchedule(ctx, ws.ID)
		}
		if err != nil {
			return xerrors.Errorf("update default schedule link of workspace %s: %w", ws.ID, err)
		}
	}
	return nil
}

type workspaceScheduleChange struct {
	old, new database.WorkspaceTable
}

// applyDefaultWorkspaceSchedule writes the default schedule onto a
// workspace. Parts the template does not let users change are left alone. A
// TTL change takes effect on the workspace's next build.
func (api *API) applyDefaultWorkspaceSchedule(ctx context.Context, tx database.Store, workspaceID uuid.UUID, sched defaultWorkspaceSchedule) (workspaceScheduleChange, error) {
	workspace, err := tx.GetWorkspaceByID(ctx, workspaceID)
	if err != nil {
		return workspaceScheduleChange{}, xerrors.Errorf("get workspace: %w", err)
	}
	change := workspaceScheduleChange{old: workspace.WorkspaceTable(), new: workspace.WorkspaceTable()}
	if workspace.IsPrebuild() {
		return change, nil
	}
	templateSchedule, err := (*api.TemplateScheduleStore.Load()).Get(ctx, tx, workspace.TemplateID)
	if err != nil {
		return workspaceScheduleChange{}, xerrors.Errorf("get template schedule: %w", err)
	}

	if err := withDefaultSchedule(api.Clock.Now(), sched, templateSchedule, &change.new); err != nil {
		return workspaceScheduleChange{}, err
	}
	if err := tx.UpdateWorkspaceAutostart(ctx, database.UpdateWorkspaceAutostartParams{
		ID:                workspace.ID,
		AutostartSchedule: change.new.AutostartSchedule,
		NextStartAt:       change.new.NextStartAt,
	}); err != nil {
		return workspaceScheduleChange{}, xerrors.Errorf("update workspace autostart: %w", err)
	}
	if err := tx.UpdateWorkspaceTTL(ctx, database.UpdateWorkspaceTTLParams{ID: workspace.ID, Ttl: change.new.Ttl}); err != nil {
		return workspaceScheduleChange{}, xerrors.Errorf("update workspace ttl: %w", err)
	}
	return change, nil
}

// withDefaultSchedule sets the autostart schedule, next start, and TTL of a
// workspace from the default schedule. Parts the template does not let users
// change are left alone. An unset default TTL means the template's default.
func withDefaultSchedule(now time.Time, sched defaultWorkspaceSchedule, templateSchedule schedule.TemplateScheduleOptions, ws *database.WorkspaceTable) error {
	if templateSchedule.UserAutostartEnabled {
		dbSched, err := validWorkspaceSchedule(&sched.AutostartSchedule)
		if err != nil {
			return xerrors.Errorf("parse default autostart schedule: %w", err)
		}
		ws.AutostartSchedule, ws.NextStartAt = dbSched, sql.NullTime{}
		if dbSched.Valid {
			next, err := schedule.NextAllowedAutostart(now, dbSched.String, templateSchedule)
			if err != nil {
				return xerrors.Errorf("calculate next autostart: %w", err)
			}
			ws.NextStartAt = sql.NullTime{Valid: true, Time: dbtime.Time(next.UTC())}
		}
	}
	if templateSchedule.UserAutostopEnabled {
		ttl, err := validWorkspaceTTLMillis(sched.TTLMillis, templateSchedule.DefaultTTL)
		if err != nil {
			return xerrors.Errorf("parse default ttl: %w", err)
		}
		ws.Ttl = ttl
	}
	return nil
}

// auditWorkspaceScheduleChanges records one audit log per workspace whose
// schedule changed. Call it after the transaction commits.
func (api *API) auditWorkspaceScheduleChanges(ctx context.Context, r *http.Request, changes []workspaceScheduleChange) {
	auditor := api.Auditor.Load()
	actor := httpmw.APIKey(r).UserID
	requestID := httpmw.RequestID(r)
	for _, change := range changes {
		if change.old.AutostartSchedule == change.new.AutostartSchedule && change.old.Ttl == change.new.Ttl {
			continue
		}
		audit.BackgroundAudit(context.WithoutCancel(ctx), &audit.BackgroundAuditParams[database.WorkspaceTable]{
			Audit:          *auditor,
			Log:            api.Logger,
			UserID:         actor,
			RequestID:      requestID,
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

var errNoDefaultWorkspaceSchedule = xerrors.New("no default workspace schedule")

// @Summary Make a workspace follow its owner's default schedule
// @ID link-workspace-to-default-schedule
// @Security CoderSessionToken
// @Tags Workspaces
// @Param workspace path string true "Workspace ID" format(uuid)
// @Success 204
// @Router /api/v2/workspaces/{workspace}/default-schedule [put]
func (api *API) putWorkspaceDefaultSchedule(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx       = r.Context()
		workspace = httpmw.WorkspaceParam(r)
	)

	var change workspaceScheduleChange
	err := api.Database.InTx(func(tx database.Store) error {
		sched, set, err := getDefaultWorkspaceSchedule(ctx, tx, workspace.OwnerID)
		if err != nil {
			return err
		}
		if !set {
			// Also covers prebuilt workspaces: their owner has no default.
			return errNoDefaultWorkspaceSchedule
		}
		if err := tx.LinkWorkspaceToDefaultSchedule(ctx, workspace.ID); err != nil {
			return xerrors.Errorf("link workspace: %w", err)
		}
		change, err = api.applyDefaultWorkspaceSchedule(ctx, tx, workspace.ID, sched)
		return err
	}, nil)
	switch {
	case errors.Is(err, errNoDefaultWorkspaceSchedule):
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "The workspace owner has not saved a default workspace schedule.",
		})
		return
	case httpapi.Is404Error(err):
		httpapi.ResourceNotFound(rw)
		return
	case err != nil:
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error applying default workspace schedule.",
			Detail:  err.Error(),
		})
		return
	}
	api.auditWorkspaceScheduleChanges(ctx, r, []workspaceScheduleChange{change})
	rw.WriteHeader(http.StatusNoContent)
}
