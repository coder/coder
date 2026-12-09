package coderd

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationshttp"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
)

// registerExperimentalOrganizationFoundationRoutes mounts the Foundations
// routes of an organization; r must already extract the organization
// parameter.
func (api *API) registerExperimentalOrganizationFoundationRoutes(r chi.Router) {
	r.Route("/foundations", func(r chi.Router) {
		r.Use(httpmw.RequireExperiment(api.Experiments, codersdk.ExperimentFoundations))
		r.Get("/", api.foundationsByOrganization)
		r.Post("/", api.postFoundation)
		r.Route("/{foundation}", func(r chi.Router) {
			r.Use(httpmw.ExtractFoundationParam(api.Database))
			r.Route("/versions/{version}", func(r chi.Router) {
				r.Use(httpmw.ExtractFoundationVersionParam(api.Database))
			})
			r.Route("/builds/{build}", func(r chi.Router) {
				r.Use(httpmw.ExtractFoundationBuildParam(api.Database))
			})
		})
	})
}

// @Summary List foundations
// @ID list-foundations
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Success 200 {array} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationsByOrganization(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx          = r.Context()
		organization = httpmw.OrganizationParam(r)
	)

	rows, err := api.Database.GetFoundationsByOrganizationID(ctx, database.GetFoundationsByOrganizationIDParams{
		OrganizationID: organization.ID,
		Deleted:        false,
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get foundations: %w", err))
		return
	}
	apiFoundations := make([]codersdk.Foundation, 0, len(rows))
	if len(rows) == 0 {
		httpapi.Write(ctx, rw, http.StatusOK, apiFoundations)
		return
	}

	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	summaries, err := foundations.Summaries(ctx, api.Database, ids)
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	for _, row := range rows {
		summary, ok := summaries[row.ID]
		if !ok {
			// The foundation was listed and can no longer be read.
			continue
		}
		apiFoundations = append(apiFoundations, convertFoundation(row, summary))
	}
	httpapi.Write(ctx, rw, http.StatusOK, apiFoundations)
}

// @Summary Create foundation
// @ID create-foundation
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param request body codersdk.CreateFoundationRequest true "Create foundation request"
// @Success 201 {object} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		organization      = httpmw.OrganizationParam(r)
		apiKey            = httpmw.APIKey(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, &audit.RequestParams{
			Audit:          auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionCreate,
			OrganizationID: organization.ID,
		})
	)
	defer commitAudit()

	if !api.Authorize(r, policy.ActionCreate, rbac.ResourceFoundation.InOrg(organization.ID)) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateFoundationRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if err := checkFoundationName(req.Name); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if err := foundations.CheckTexts(req.DisplayName, req.Description, req.Icon); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if err := foundations.CheckProvisionerTags(req.ProvisionerTags); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	now := dbtime.Now()
	foundation, err := api.Database.InsertFoundation(ctx, database.InsertFoundationParams{
		ID:              uuid.New(),
		CreatedAt:       now,
		UpdatedAt:       now,
		OrganizationID:  organization.ID,
		Name:            req.Name,
		DisplayName:     req.DisplayName,
		Description:     req.Description,
		Icon:            req.Icon,
		Provisioner:     database.ProvisionerTypeTerraform,
		ProvisionerTags: storedProvisionerTags(req.ProvisionerTags),
		CreatedBy:       apiKey.UserID,
	})
	if database.IsUniqueViolation(err, database.UniqueFoundationsOrganizationIDNameIndex) {
		foundationshttp.WriteError(ctx, rw, foundations.NameTakenError{Name: req.Name})
		return
	}
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("insert foundation: %w", err))
		return
	}
	aReq.New = foundation

	// A foundation that was just created has no version and no build.
	httpapi.Write(ctx, rw, http.StatusCreated, convertFoundation(foundation, foundations.Summary{FoundationID: foundation.ID}))
}

// checkFoundationName refuses a name of a foundation or of a version that
// the routes read as an ID.
func checkFoundationName(name string) error {
	if _, isID := httpmw.FoundationParamAsID(name); isID {
		return foundations.NameIsIDError{Name: name}
	}
	return nil
}

// storedProvisionerTags returns the tags as a foundation stores them: tags
// that are not given are an empty map.
func storedProvisionerTags(tags map[string]string) database.StringMap {
	if tags == nil {
		return database.StringMap{}
	}
	return tags
}

// convertFoundation converts a foundation with what its versions and builds
// say about it.
func convertFoundation(foundation database.Foundation, summary foundations.Summary) codersdk.Foundation {
	tags := map[string]string(foundation.ProvisionerTags)
	if tags == nil {
		tags = map[string]string{}
	}
	apiFoundation := codersdk.Foundation{
		ID:                           foundation.ID,
		OrganizationID:               foundation.OrganizationID,
		Name:                         foundation.Name,
		DisplayName:                  foundation.DisplayName,
		Description:                  foundation.Description,
		Icon:                         foundation.Icon,
		Provisioner:                  codersdk.ProvisionerType(foundation.Provisioner),
		ProvisionerTags:              tags,
		PreventDestroyWithWorkspaces: foundation.PreventDestroyWithWorkspaces,
		CreatedByID:                  foundation.CreatedBy,
		CreatedAt:                    foundation.CreatedAt,
		UpdatedAt:                    foundation.UpdatedAt,
		Status:                       summary.Status(),
		StateMayBeIncomplete:         summary.StateMayBeIncomplete(),
		LatestVersionID:              nil,
		AppliedBuildID:               nil,
		StateBuildID:                 nil,
		InProgressBuildID:            nil,
		Outputs:                      nil,
		Templates:                    nil,
	}
	if summary.LatestVersionID.Valid {
		apiFoundation.LatestVersionID = &summary.LatestVersionID.UUID
	}
	if summary.AppliedBuildID.Valid {
		apiFoundation.AppliedBuildID = &summary.AppliedBuildID.UUID
	}
	if summary.StateBuildID.Valid {
		apiFoundation.StateBuildID = &summary.StateBuildID.UUID
	}
	if summary.InProgress != nil {
		apiFoundation.InProgressBuildID = &summary.InProgress.ID
	}
	return apiFoundation
}
