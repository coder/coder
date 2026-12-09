package coderd

import (
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations/foundationshttp"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/codersdk"
)

// @Summary List foundation versions
// @ID list-foundation-versions
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param after_id query string false "After ID" format(uuid)
// @Param limit query int false "Page limit"
// @Param offset query int false "Page offset"
// @Success 200 {array} codersdk.FoundationVersion
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/versions [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationVersions(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx        = r.Context()
		foundation = httpmw.FoundationParam(r)
	)

	pagination, ok := ParsePagination(rw, r)
	if !ok {
		return
	}
	if pagination.AfterID != uuid.Nil {
		after, err := api.Database.GetFoundationVersionByID(ctx, pagination.AfterID)
		if err != nil && !httpapi.Is404Error(err) {
			foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get version at after_id: %w", err))
			return
		}
		if err != nil || after.FoundationID != foundation.ID {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: fmt.Sprintf("Record at \"after_id\" (%q) does not exist.", pagination.AfterID.String()),
			})
			return
		}
	}

	versions, err := api.Database.GetFoundationVersionsByFoundationID(ctx, database.GetFoundationVersionsByFoundationIDParams{
		FoundationID: foundation.ID,
		AfterID:      pagination.AfterID,
		// #nosec G115 - Pagination offsets are small and fit in int32
		OffsetOpt: int32(pagination.Offset),
		// #nosec G115 - Pagination limits are small and fit in int32
		LimitOpt: int32(pagination.Limit),
	})
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get foundation versions: %w", err))
		return
	}
	apiVersions := make([]codersdk.FoundationVersion, 0, len(versions))
	for _, version := range versions {
		apiVersions = append(apiVersions, convertFoundationVersion(version))
	}
	httpapi.Write(ctx, rw, http.StatusOK, apiVersions)
}

// @Summary Get foundation version
// @ID get-foundation-version
// @Security CoderSessionToken
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param version path string true "Version ID or name"
// @Success 200 {object} codersdk.FoundationVersion
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/versions/{version} [get]
// @x-apidocgen {"skip": true}
func (*API) foundationVersion(rw http.ResponseWriter, r *http.Request) {
	httpapi.Write(r.Context(), rw, http.StatusOK, convertFoundationVersion(httpmw.FoundationVersionParam(r)))
}

func convertFoundationVersion(version database.FoundationVersion) codersdk.FoundationVersion {
	return codersdk.FoundationVersion{
		ID:            version.ID,
		FoundationID:  version.FoundationID,
		VersionNumber: version.VersionNumber,
		Name:          version.Name,
		Message:       version.Message,
		FileID:        version.FileID,
		CreatedByID:   version.CreatedBy,
		CreatedAt:     version.CreatedAt,
	}
}
