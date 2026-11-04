package coderd

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
)

// @Summary Get foundation impact
// @Description Estimates what an Apply or Destroy of the foundation affects:
// @Description dependent workspaces per template, including templates the
// @Description Apply drops, the changes of a Plan of the version against the
// @Description current state, and template versions that may use changed
// @Description outputs. Counts include workspaces the caller cannot read.
// @ID get-foundation-impact
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param action query string true "Build action" Enums(apply,destroy)
// @Param version_id query string false "Version to Apply, the latest by default. Destroy rejects it." format(uuid)
// @Success 200 {object} codersdk.FoundationImpact
// @Router /api/experimental/foundations/{foundation}/impact [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationImpact(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx       = r.Context()
		current   = httpmw.FoundationParam(r)
		vals      = r.URL.Query()
		parser    = httpapi.NewQueryParamParser()
		action    = database.FoundationBuildAction(parser.String(vals, "", "action"))
		versionID = parser.UUID(vals, uuid.Nil, "version_id")
	)
	parser.ErrorExcessParams(vals)
	switch action {
	case database.FoundationBuildActionApply, database.FoundationBuildActionDestroy:
	default:
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field:  "action",
			Detail: `Must be "apply" or "destroy".`,
		})
	}
	if action == database.FoundationBuildActionDestroy && versionID != uuid.Nil {
		parser.Errors = append(parser.Errors, codersdk.ValidationError{
			Field:  "version_id",
			Detail: "Destroy always uses the version that produced the current state.",
		})
	}
	if len(parser.Errors) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Query parameters have invalid values.",
			Validations: parser.Errors,
		})
		return
	}

	impact, err := api.assessFoundationImpact(ctx, current, action, versionID)
	if err != nil {
		if _, ok := httperror.IsResponder(err); ok {
			httperror.WriteResponseError(ctx, rw, err)
			return
		}
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error assessing foundation impact.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, impact)
}

// assessFoundationImpact estimates what an Apply or Destroy of the foundation
// would affect. It picks the version the same way creating the build does.
func (api *API) assessFoundationImpact(ctx context.Context, current database.Foundation, action database.FoundationBuildAction, versionID uuid.UUID) (codersdk.FoundationImpact, error) {
	version, err := foundationBuildVersion(ctx, api.Database, current, foundationBuildParams{
		action:    action,
		versionID: versionID,
	}, nil)
	if err != nil {
		return codersdk.FoundationImpact{}, err
	}

	impact := codersdk.FoundationImpact{
		Action:          codersdk.FoundationBuildAction(action),
		VersionID:       version.ID,
		ResourceChanges: []codersdk.FoundationResourceChange{},
		OutputChanges:   []codersdk.FoundationOutputChange{},
		References:      []codersdk.FoundationOutputReference{},
	}

	var lastApplyTemplateIDs []uuid.UUID
	if current.OutputSnapshotID.Valid {
		snapshot, err := api.Database.GetFoundationOutputSnapshotPublicByID(ctx, current.OutputSnapshotID.UUID)
		if err != nil {
			return codersdk.FoundationImpact{}, xerrors.Errorf("get output snapshot: %w", err)
		}
		lastApplyTemplateIDs = snapshot.TemplateIDs
	}
	impact.Templates, err = api.foundationImpactTemplates(ctx, current.ID, lastApplyTemplateIDs)
	if err != nil {
		return codersdk.FoundationImpact{}, err
	}

	// A Destroy removes everything, so there are no changes to list.
	if action == database.FoundationBuildActionDestroy {
		if current.PreventDestroyWithWorkspaces {
			dependents, err := api.Database.CountFoundationDependentWorkspaces(ctx, current.ID)
			if err != nil {
				return codersdk.FoundationImpact{}, xerrors.Errorf("count dependent workspaces: %w", err)
			}
			impact.DestroyBlocked = dependents > 0
		}
		return impact, nil
	}

	plan, ok, err := currentFoundationPlan(ctx, api.Database, current, version)
	if err != nil {
		return codersdk.FoundationImpact{}, err
	}
	if !ok {
		// Without a Plan against the current state, changes are unknown.
		return impact, nil
	}
	summary, err := decodeFoundationPlanSummary(plan.PlanSummary.RawMessage)
	if err != nil {
		return codersdk.FoundationImpact{}, xerrors.Errorf("decode plan summary of build %s: %w", plan.ID, err)
	}
	impact.PlanBuildID = &plan.ID
	impact.ResourceChanges = summary.ResourceChanges
	impact.OutputChanges = summary.OutputChanges

	changed := foundation.ChangedOutputNames(summary.OutputChanges)
	if len(changed) == 0 {
		return impact, nil
	}
	consumers, err := api.Database.GetFoundationConsumerTemplateVersions(ctx, current.ID)
	if err != nil {
		return codersdk.FoundationImpact{}, xerrors.Errorf("get consumer template versions: %w", err)
	}
	versions := make([]foundation.ConsumerVersion, 0, len(consumers))
	for _, consumer := range consumers {
		versions = append(versions, foundation.ConsumerVersion{
			TemplateID:        consumer.TemplateID,
			TemplateVersionID: consumer.TemplateVersionID,
			FileID:            consumer.FileID.UUID,
			FileSize:          consumer.FileSize,
		})
	}
	impact.References, err = foundation.FindOutputReferences(ctx, versions, changed, foundation.DefaultReferenceScanLimits, api.foundationConsumerArchive)
	if err != nil {
		return codersdk.FoundationImpact{}, xerrors.Errorf("find output references: %w", err)
	}
	return impact, nil
}

// foundationImpactTemplates counts the foundation's dependent workspaces per
// template. Templates the last Apply covered that are no longer attached are
// listed even without workspaces, since the next Apply drops them. Like the
// counts, templates are listed whether or not the caller can read them.
func (api *API) foundationImpactTemplates(ctx context.Context, foundationID uuid.UUID, lastApplyTemplateIDs []uuid.UUID) ([]codersdk.FoundationImpactTemplate, error) {
	inLastApply := make(map[uuid.UUID]bool, len(lastApplyTemplateIDs))
	for _, id := range lastApplyTemplateIDs {
		inLastApply[id] = true
	}

	rows, err := api.Database.GetFoundationDependentWorkspaceCountsByTemplate(ctx, foundationID)
	if err != nil {
		return nil, xerrors.Errorf("get dependent workspace counts: %w", err)
	}
	templates := make([]codersdk.FoundationImpactTemplate, 0, len(rows))
	listed := make(map[uuid.UUID]bool, len(rows))
	for _, row := range rows {
		templates = append(templates, codersdk.FoundationImpactTemplate{
			TemplateID:   row.TemplateID,
			TemplateName: row.TemplateName,
			Associated:   row.Associated,
			InLastApply:  inLastApply[row.TemplateID],
			Running:      row.Running,
			Stopped:      row.Stopped,
			Other:        row.Other,
		})
		listed[row.TemplateID] = true
	}

	var unlisted []uuid.UUID
	for _, id := range slice.Unique(lastApplyTemplateIDs) {
		if !listed[id] {
			unlisted = append(unlisted, id)
		}
	}
	if len(unlisted) > 0 {
		//nolint:gocritic // Operators see every template losing coverage, as with the dependent counts.
		detached, err := api.Database.GetTemplatesWithFilter(dbauthz.AsSystemRestricted(ctx), database.GetTemplatesWithFilterParams{
			IDs: unlisted,
		})
		if err != nil {
			return nil, xerrors.Errorf("get templates of the last apply: %w", err)
		}
		for _, template := range detached {
			// An attached template without workspaces keeps its coverage
			// and has nothing to count.
			if template.FoundationID.Valid && template.FoundationID.UUID == foundationID {
				continue
			}
			templates = append(templates, codersdk.FoundationImpactTemplate{
				TemplateID:   template.ID,
				TemplateName: template.Name,
				Associated:   false,
				InLastApply:  true,
			})
		}
	}

	slices.SortFunc(templates, func(a, b codersdk.FoundationImpactTemplate) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.TemplateName), strings.ToLower(b.TemplateName)),
			strings.Compare(a.TemplateID.String(), b.TemplateID.String()),
		)
	})
	return templates, nil
}

// currentFoundationPlan returns the newest successful Plan of the version if
// it still describes what an Apply would do: it ran against the current state
// with the currently attached templates, the same checks an Apply of a
// reviewed Plan makes.
func currentFoundationPlan(ctx context.Context, db database.Store, current database.Foundation, version database.FoundationVersion) (database.FoundationBuild, bool, error) {
	plan, err := db.GetLatestSucceededFoundationPlanBuild(ctx, database.GetLatestSucceededFoundationPlanBuildParams{
		FoundationID:        current.ID,
		FoundationVersionID: version.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return database.FoundationBuild{}, false, nil
	}
	if err != nil {
		return database.FoundationBuild{}, false, xerrors.Errorf("get latest plan: %w", err)
	}
	if !plan.PlanSummary.Valid {
		return database.FoundationBuild{}, false, nil
	}
	templateIDs, err := foundationAttachedTemplateIDs(ctx, db, current.ID)
	if err != nil {
		return database.FoundationBuild{}, false, err
	}
	if checkFoundationPlanCurrent(current, version, plan, templateIDs) != nil {
		return database.FoundationBuild{}, false, nil
	}
	return plan, true, nil
}

// foundationConsumerArchive loads a template version archive for the output
// reference scan. Only the names of referenced outputs leave the scan, so it
// reads archives the caller may not be able to read.
func (api *API) foundationConsumerArchive(ctx context.Context, fileID uuid.UUID) ([]byte, error) {
	//nolint:gocritic // The scan reports output names, never file contents.
	file, err := api.Database.GetFileByID(dbauthz.AsSystemRestricted(ctx), fileID)
	if err != nil {
		api.Logger.Warn(ctx, "failed to load template version archive for foundation impact",
			slog.F("file_id", fileID), slog.Error(err))
		return nil, xerrors.Errorf("get file: %w", err)
	}
	return file.Data, nil
}

// decodeFoundationPlanSummary decodes a stored plan summary, with empty lists
// in place of missing ones.
func decodeFoundationPlanSummary(raw json.RawMessage) (codersdk.FoundationPlanSummary, error) {
	var summary codersdk.FoundationPlanSummary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return codersdk.FoundationPlanSummary{}, err
	}
	if summary.ResourceChanges == nil {
		summary.ResourceChanges = []codersdk.FoundationResourceChange{}
	}
	if summary.OutputChanges == nil {
		summary.OutputChanges = []codersdk.FoundationOutputChange{}
	}
	return summary, nil
}
