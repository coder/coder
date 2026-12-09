package coderd

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationshttp"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/codersdk"
)

// registerExperimentalOrganizationFoundationRoutes mounts the Foundations
// routes of an organization; r must already extract the organization
// parameter.
func (api *API) registerExperimentalOrganizationFoundationRoutes(r chi.Router) {
	r.Route("/foundations", func(r chi.Router) {
		r.Use(httpmw.RequireExperiment(api.Experiments, codersdk.ExperimentFoundations))
		r.Get("/", api.foundationsByOrganization)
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
