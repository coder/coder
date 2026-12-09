package coderd

import (
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationshttp"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/namesgenerator"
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

// @Summary Create foundation version
// @ID create-foundation-version
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Organizations
// @Param organization path string true "Organization ID or name"
// @Param foundation path string true "Foundation ID or name"
// @Param request body codersdk.CreateFoundationVersionRequest true "Create foundation version request"
// @Success 201 {object} codersdk.FoundationVersion
// @Router /api/experimental/organizations/{organization}/foundations/{foundation}/versions [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationVersion(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		foundation        = httpmw.FoundationParam(r)
		apiKey            = httpmw.APIKey(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.FoundationVersion](rw, &audit.RequestParams{
			Audit:          auditor,
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionCreate,
			OrganizationID: foundation.OrganizationID,
		})
	)
	defer commitAudit()

	// The files are read before the foundation is locked.
	if !api.Authorize(r, policy.ActionUpdate, foundation) {
		httpapi.Forbidden(rw)
		return
	}

	var req codersdk.CreateFoundationVersionRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if req.Name == "" {
		req.Name = namesgenerator.NameDigitWith("_")
	}
	if err := checkFoundationName(req.Name); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	if err := foundations.CheckVersionMessage(req.Message); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	file, err := api.Database.GetFileByID(ctx, req.FileID)
	if httpapi.Is404Error(err) {
		foundationshttp.WriteError(ctx, rw, foundations.ErrVersionFileNotFound)
		return
	}
	if err != nil {
		foundationshttp.WriteError(ctx, rw, xerrors.Errorf("get file: %w", err))
		return
	}
	if err := foundations.CheckVersionFiles(ctx, api.Logger.Named("foundation_version_files"), api.CacheDir, file); err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}

	var version database.FoundationVersion
	err = foundations.WithLock(ctx, api.Database, api.Authorizer, foundation, policy.ActionUpdate, func(tx database.Store, locked *foundations.Locked) error {
		var err error
		version, err = tx.InsertFoundationVersion(ctx, database.InsertFoundationVersionParams{
			ID:             uuid.New(),
			FoundationID:   locked.Foundation().ID,
			OrganizationID: locked.Foundation().OrganizationID,
			Name:           req.Name,
			Message:        req.Message,
			FileID:         file.ID,
			CreatedBy:      apiKey.UserID,
			CreatedAt:      dbtime.Now(),
		})
		if err != nil {
			return xerrors.Errorf("insert foundation version: %w", err)
		}
		return nil
	})
	if database.IsUniqueViolation(err, database.UniqueFoundationVersionsFoundationIDNameKey) {
		foundationshttp.WriteError(ctx, rw, foundations.VersionNameTakenError{Name: req.Name})
		return
	}
	if err != nil {
		foundationshttp.WriteError(ctx, rw, err)
		return
	}
	aReq.New = version

	httpapi.Write(ctx, rw, http.StatusCreated, convertFoundationVersion(version))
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
