package coderd

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/namesgenerator"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
)

// foundationIconMaxLength matches the length of foundations.icon.
const foundationIconMaxLength = 256

// foundationVersionAuditFields are the additional fields of the audit entry
// that records a new version on its foundation. Versions are not audited as
// a resource of their own.
type foundationVersionAuditFields struct {
	FoundationVersionID   uuid.UUID `json:"foundation_version_id"`
	FoundationVersionName string    `json:"foundation_version_name"`
}

// @Summary Get foundations by organization
// @ID get-foundations-by-organization
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param organization path string true "Organization ID" format(uuid)
// @Success 200 {array} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationsByOrganization(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	organization := httpmw.OrganizationParam(r)

	foundations, err := api.Database.GetFoundations(ctx, organization.ID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching foundations.",
			Detail:  err.Error(),
		})
		return
	}

	converted, err := api.convertFoundations(ctx, foundations)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting foundations.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, converted)
}

// @Summary Create foundation by organization
// @ID create-foundation-by-organization
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Templates
// @Param organization path string true "Organization ID" format(uuid)
// @Param request body codersdk.CreateFoundationRequest true "Create foundation request"
// @Success 201 {object} codersdk.Foundation
// @Router /api/experimental/organizations/{organization}/foundations [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationByOrganization(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx          = r.Context()
		organization = httpmw.OrganizationParam(r)
		apiKey       = httpmw.APIKey(r)
		auditParams  = &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionCreate,
			OrganizationID: organization.ID,
		}
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, auditParams)
		req               codersdk.CreateFoundationRequest
	)
	defer commitAudit()

	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if len(req.Icon) > foundationIconMaxLength {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid create foundation request.",
			Validations: []codersdk.ValidationError{{
				Field:  "icon",
				Detail: fmt.Sprintf("Must be at most %d characters.", foundationIconMaxLength),
			}},
		})
		return
	}
	tags, ok := foundationProvisionerTags(ctx, rw, req.ProvisionerTags)
	if !ok {
		return
	}

	foundationID := uuid.New()
	object := rbac.ResourceFoundation.WithID(foundationID).InOrg(organization.ID)
	if !api.Authorize(r, policy.ActionCreate, object) {
		httpapi.Forbidden(rw)
		return
	}
	preventDestroy := ptr.NilToDefault(req.PreventDestroyWithWorkspaces, true)
	if !preventDestroy && !api.Authorize(r, policy.ActionApply, object) {
		writeFoundationApplyRequired(ctx, rw, "Creating a foundation without destroy protection")
		return
	}

	var file database.File
	if req.FileID != uuid.Nil {
		// The first version edits the new foundation.
		if !api.Authorize(r, policy.ActionUpdate, object) {
			httpapi.Forbidden(rw)
			return
		}
		file, ok = api.foundationVersionFile(ctx, rw, req.FileID)
		if !ok {
			return
		}
	}

	var (
		created database.Foundation
		version database.FoundationVersion
	)
	err := api.Database.InTx(func(tx database.Store) error {
		now := dbtime.Now()
		var err error
		created, err = tx.InsertFoundation(ctx, database.InsertFoundationParams{
			ID:                           foundationID,
			OrganizationID:               organization.ID,
			Name:                         req.Name,
			DisplayName:                  req.DisplayName,
			Description:                  req.Description,
			Icon:                         req.Icon,
			Provisioner:                  database.ProvisionerTypeTerraform,
			ProvisionerTags:              tags,
			PreventDestroyWithWorkspaces: preventDestroy,
			CreatedBy:                    apiKey.UserID,
			CreatedAt:                    now,
			UpdatedAt:                    now,
		})
		if err != nil {
			return xerrors.Errorf("insert foundation: %w", err)
		}
		if req.FileID == uuid.Nil {
			return nil
		}
		version, err = insertFoundationVersion(ctx, tx, created, apiKey.UserID, "", "", file.ID)
		if err != nil {
			return xerrors.Errorf("insert foundation version: %w", err)
		}
		return nil
	}, database.DefaultTXOptions().WithID("postFoundation"))
	if err != nil {
		switch {
		case database.IsUniqueViolation(err, database.UniqueFoundationsOrganizationIDNameIndex):
			writeFoundationNameConflict(ctx, rw, req.Name)
		case dbauthz.IsNotAuthorizedError(err):
			httpapi.Forbidden(rw)
		default:
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error creating foundation.",
				Detail:  err.Error(),
			})
		}
		return
	}
	aReq.New = created
	if version.ID != uuid.Nil {
		auditParams.AdditionalFields = foundationVersionAuditFields{
			FoundationVersionID:   version.ID,
			FoundationVersionName: version.Name,
		}
	}

	api.writeFoundation(ctx, rw, http.StatusCreated, created)
}

// @Summary Get foundation by ID
// @ID get-foundation-by-id
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Success 200 {object} codersdk.Foundation
// @Router /api/experimental/foundations/{foundation} [get]
// @x-apidocgen {"skip": true}
func (api *API) foundation(rw http.ResponseWriter, r *http.Request) {
	api.writeFoundation(r.Context(), rw, http.StatusOK, httpmw.FoundationParam(r))
}

// @Summary Update foundation by ID
// @ID update-foundation-by-id
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param request body codersdk.UpdateFoundationRequest true "Update foundation request"
// @Success 200 {object} codersdk.Foundation
// @Router /api/experimental/foundations/{foundation} [patch]
// @x-apidocgen {"skip": true}
func (api *API) patchFoundation(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		current           = httpmw.FoundationParam(r)
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: current.OrganizationID,
		})
		req codersdk.UpdateFoundationRequest
	)
	defer commitAudit()
	aReq.Old = current

	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	if !api.Authorize(r, policy.ActionUpdate, current) {
		httpapi.Forbidden(rw)
		return
	}
	changeProtection := req.PreventDestroyWithWorkspaces != nil &&
		*req.PreventDestroyWithWorkspaces != current.PreventDestroyWithWorkspaces
	// Turning destroy protection off allows destroying infrastructure that
	// workspaces still use, so changing it takes the same permission as
	// Destroy.
	if changeProtection && !api.Authorize(r, policy.ActionApply, current) {
		writeFoundationApplyRequired(ctx, rw, "Changing destroy protection")
		return
	}

	icon := ptr.NilToDefault(req.Icon, current.Icon)
	if len(icon) > foundationIconMaxLength {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid update foundation request.",
			Validations: []codersdk.ValidationError{{
				Field:  "icon",
				Detail: fmt.Sprintf("Must be at most %d characters.", foundationIconMaxLength),
			}},
		})
		return
	}
	tags := current.ProvisionerTags
	if req.ProvisionerTags != nil {
		var ok bool
		tags, ok = foundationProvisionerTags(ctx, rw, *req.ProvisionerTags)
		if !ok {
			return
		}
	}
	name := ptr.NilToDefault(req.Name, current.Name)

	var updated database.Foundation
	err := api.Database.InTx(func(tx database.Store) error {
		now := dbtime.Now()
		var err error
		updated, err = tx.UpdateFoundationMetaByID(ctx, database.UpdateFoundationMetaByIDParams{
			ID:              current.ID,
			Name:            name,
			DisplayName:     ptr.NilToDefault(req.DisplayName, current.DisplayName),
			Description:     ptr.NilToDefault(req.Description, current.Description),
			Icon:            icon,
			ProvisionerTags: tags,
			UpdatedAt:       now,
		})
		if err != nil {
			return xerrors.Errorf("update foundation metadata: %w", err)
		}
		if changeProtection {
			updated, err = tx.UpdateFoundationDestroyProtectionByID(ctx, database.UpdateFoundationDestroyProtectionByIDParams{
				ID:                           current.ID,
				PreventDestroyWithWorkspaces: *req.PreventDestroyWithWorkspaces,
				UpdatedAt:                    now,
			})
			if err != nil {
				return xerrors.Errorf("update foundation destroy protection: %w", err)
			}
		}
		return nil
	}, database.DefaultTXOptions().WithID("patchFoundation"))
	if err != nil {
		switch {
		case database.IsUniqueViolation(err, database.UniqueFoundationsOrganizationIDNameIndex):
			writeFoundationNameConflict(ctx, rw, name)
		case dbauthz.IsNotAuthorizedError(err):
			httpapi.Forbidden(rw)
		default:
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error updating foundation.",
				Detail:  err.Error(),
			})
		}
		return
	}
	aReq.New = updated

	api.writeFoundation(ctx, rw, http.StatusOK, updated)
}

// @Summary Get foundation versions
// @ID get-foundation-versions
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Success 200 {array} codersdk.FoundationVersion
// @Router /api/experimental/foundations/{foundation}/versions [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationVersions(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parent := httpmw.FoundationParam(r)

	versions, err := api.Database.GetFoundationVersionsByFoundationID(ctx, parent.ID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching foundation versions.",
			Detail:  err.Error(),
		})
		return
	}
	creatorIDs := make([]uuid.UUID, 0, len(versions))
	for _, version := range versions {
		creatorIDs = append(creatorIDs, version.CreatedBy)
	}
	creators, err := api.foundationUsers(ctx, creatorIDs)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching foundation version creators.",
			Detail:  err.Error(),
		})
		return
	}

	converted := make([]codersdk.FoundationVersion, 0, len(versions))
	for _, version := range versions {
		converted = append(converted, convertFoundationVersion(version, creators))
	}
	httpapi.Write(ctx, rw, http.StatusOK, converted)
}

// @Summary Create foundation version
// @Description Saves an immutable version of the foundation's Terraform files,
// @Description either from an uploaded archive or by copying an earlier version.
// @ID create-foundation-version
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param request body codersdk.CreateFoundationVersionRequest true "Create foundation version request"
// @Success 201 {object} codersdk.FoundationVersion
// @Router /api/experimental/foundations/{foundation}/versions [post]
// @x-apidocgen {"skip": true}
func (api *API) postFoundationVersion(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx    = r.Context()
		apiKey = httpmw.APIKey(r)
		parent = httpmw.FoundationParam(r)
		// Versions are recorded as a write on their foundation, with the
		// version in the additional fields.
		auditParams = &audit.RequestParams{
			Audit:          *api.Auditor.Load(),
			Log:            api.Logger,
			Request:        r,
			Action:         database.AuditActionWrite,
			OrganizationID: parent.OrganizationID,
		}
		aReq, commitAudit = audit.InitRequest[database.Foundation](rw, auditParams)
		req               codersdk.CreateFoundationVersionRequest
	)
	defer commitAudit()
	aReq.Old = parent

	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	if !api.Authorize(r, policy.ActionUpdate, parent) {
		httpapi.Forbidden(rw)
		return
	}

	fileID := req.FileID
	if req.FromVersionID != uuid.Nil {
		from, err := api.Database.GetFoundationVersionByID(ctx, req.FromVersionID)
		if httpapi.Is404Error(err) || (err == nil && from.FoundationID != parent.ID) {
			httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
				Message: fmt.Sprintf("Foundation version %s does not exist in this foundation.", req.FromVersionID),
				Validations: []codersdk.ValidationError{{
					Field:  "from_version_id",
					Detail: "Foundation version does not exist in this foundation.",
				}},
			})
			return
		}
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error fetching foundation version.",
				Detail:  err.Error(),
			})
			return
		}
		fileID = from.FileID
	}

	file, ok := api.foundationVersionFile(ctx, rw, fileID)
	if !ok {
		return
	}

	version, err := insertFoundationVersion(ctx, api.Database, parent, apiKey.UserID, req.Name, req.Message, file.ID)
	if err != nil {
		switch {
		case database.IsUniqueViolation(err, database.UniqueFoundationVersionsFoundationIDNameKey):
			httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
				Message: fmt.Sprintf("A foundation version with name %q already exists for this foundation.", req.Name),
				Validations: []codersdk.ValidationError{{
					Field:  "name",
					Detail: "This value is already in use and should be unique.",
				}},
			})
		case dbauthz.IsNotAuthorizedError(err):
			httpapi.Forbidden(rw)
		default:
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error creating foundation version.",
				Detail:  err.Error(),
			})
		}
		return
	}
	aReq.New = parent
	auditParams.AdditionalFields = foundationVersionAuditFields{
		FoundationVersionID:   version.ID,
		FoundationVersionName: version.Name,
	}

	creators, err := api.foundationUsers(ctx, []uuid.UUID{version.CreatedBy})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching foundation version creator.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusCreated, convertFoundationVersion(version, creators))
}

// @Summary Get foundation version
// @ID get-foundation-version
// @Security CoderSessionToken
// @Produce json
// @Tags Templates
// @Param foundation path string true "Foundation ID" format(uuid)
// @Param foundationversion path string true "Foundation version ID" format(uuid)
// @Success 200 {object} codersdk.FoundationVersion
// @Router /api/experimental/foundations/{foundation}/versions/{foundationversion} [get]
// @x-apidocgen {"skip": true}
func (api *API) foundationVersion(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	version := httpmw.FoundationVersionParam(r)

	creators, err := api.foundationUsers(ctx, []uuid.UUID{version.CreatedBy})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching foundation version creator.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, convertFoundationVersion(version, creators))
}

// insertFoundationVersion saves a version of the foundation's files. An empty
// name gets a generated one, as template versions do.
func insertFoundationVersion(ctx context.Context, db database.Store, parent database.Foundation, createdBy uuid.UUID, name, message string, fileID uuid.UUID) (database.FoundationVersion, error) {
	if name == "" {
		name = namesgenerator.NameDigitWith("_")
	}
	return db.InsertFoundationVersion(ctx, database.InsertFoundationVersionParams{
		ID:             uuid.New(),
		FoundationID:   parent.ID,
		OrganizationID: parent.OrganizationID,
		Name:           name,
		Message:        message,
		FileID:         fileID,
		CreatedBy:      createdBy,
		CreatedAt:      dbtime.Now(),
	})
}

// foundationVersionFile fetches and validates the archive of a new foundation
// version. The caller must be able to read the file. It writes an error
// response and returns false when the file is missing or rejected.
func (api *API) foundationVersionFile(ctx context.Context, rw http.ResponseWriter, fileID uuid.UUID) (database.File, bool) {
	file, err := api.Database.GetFileByID(ctx, fileID)
	if httpapi.Is404Error(err) {
		httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
			Message: "File not found.",
			Validations: []codersdk.ValidationError{{
				Field:  "file_id",
				Detail: "File does not exist.",
			}},
		})
		return database.File{}, false
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching file.",
			Detail:  err.Error(),
		})
		return database.File{}, false
	}

	err = foundation.ValidateArchive(file.Data, HTTPFileMaxBytes)
	if foundation.IsArchiveError(err) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("Invalid foundation archive: %s.", err.Error()),
			Validations: []codersdk.ValidationError{{
				Field:  "file_id",
				Detail: err.Error(),
			}},
		})
		return database.File{}, false
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error validating foundation archive.",
			Detail:  err.Error(),
		})
		return database.File{}, false
	}
	return file, true
}

// foundationProvisionerTags adds the default scope tags to a foundation's
// provisioner tags. Foundation builds belong to the organization rather than
// a user, so user-scoped tags are rejected. It writes an error response and
// returns false when the tags are invalid.
func foundationProvisionerTags(ctx context.Context, rw http.ResponseWriter, provided map[string]string) (database.StringMap, bool) {
	tags := provisionersdk.MutateTags(uuid.Nil, provided)
	if tags[provisionersdk.TagScope] != provisionersdk.ScopeOrganization {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Foundation provisioner tags must be organization scoped.",
			Validations: []codersdk.ValidationError{{
				Field:  "provisioner_tags",
				Detail: fmt.Sprintf("The %q tag must be %q or unset.", provisionersdk.TagScope, provisionersdk.ScopeOrganization),
			}},
		})
		return nil, false
	}
	return tags, true
}

func writeFoundationNameConflict(ctx context.Context, rw http.ResponseWriter, name string) {
	httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
		Message: fmt.Sprintf("Foundation with name %q already exists.", name),
		Validations: []codersdk.ValidationError{{
			Field:  "name",
			Detail: "This value is already in use and should be unique.",
		}},
	})
}

func writeFoundationApplyRequired(ctx context.Context, rw http.ResponseWriter, operation string) {
	httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
		Message: fmt.Sprintf("%s requires permission to apply the foundation.", operation),
		Detail:  "Destroy protection guards workspaces that depend on the foundation, so changing it takes the same permission as Destroy.",
	})
}

// writeFoundation converts a foundation and writes it as the response.
func (api *API) writeFoundation(ctx context.Context, rw http.ResponseWriter, status int, dbFoundation database.Foundation) {
	converted, err := api.convertFoundations(ctx, []database.Foundation{dbFoundation})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error converting foundation.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, status, converted[0])
}

// convertFoundations converts foundations for an API response. Versions,
// builds, outputs, and templates are read as the caller, so templates the
// caller cannot read are left out.
func (api *API) convertFoundations(ctx context.Context, foundations []database.Foundation) ([]codersdk.Foundation, error) {
	creatorIDs := make([]uuid.UUID, 0, len(foundations))
	for _, f := range foundations {
		creatorIDs = append(creatorIDs, f.CreatedBy)
	}
	creators, err := api.foundationUsers(ctx, creatorIDs)
	if err != nil {
		return nil, xerrors.Errorf("get foundation creators: %w", err)
	}

	converted := make([]codersdk.Foundation, 0, len(foundations))
	for _, f := range foundations {
		c, err := api.convertFoundation(ctx, f, creators)
		if err != nil {
			return nil, xerrors.Errorf("convert foundation %s: %w", f.ID, err)
		}
		converted = append(converted, c)
	}
	return converted, nil
}

func (api *API) convertFoundation(ctx context.Context, f database.Foundation, creators map[uuid.UUID]codersdk.MinimalUser) (codersdk.Foundation, error) {
	tags := map[string]string(f.ProvisionerTags)
	if tags == nil {
		tags = map[string]string{}
	}
	converted := codersdk.Foundation{
		ID:                           f.ID,
		OrganizationID:               f.OrganizationID,
		Name:                         f.Name,
		DisplayName:                  f.DisplayName,
		Description:                  f.Description,
		Icon:                         f.Icon,
		Provisioner:                  codersdk.ProvisionerType(f.Provisioner),
		ProvisionerTags:              tags,
		Status:                       codersdk.FoundationStatus(f.Status),
		PreventDestroyWithWorkspaces: f.PreventDestroyWithWorkspaces,
		StateBuildID:                 nullUUIDPtr(f.StateBuildID),
		ActiveBuildID:                nullUUIDPtr(f.ActiveBuildID),
		OutputSnapshotID:             nullUUIDPtr(f.OutputSnapshotID),
		Outputs:                      []codersdk.FoundationOutput{},
		CreatedBy:                    foundationCreator(creators, f.CreatedBy),
		CreatedAt:                    f.CreatedAt,
		UpdatedAt:                    f.UpdatedAt,
	}

	latest, err := api.Database.GetLatestFoundationVersionByFoundationID(ctx, f.ID)
	switch {
	case err == nil:
		converted.LatestVersionID = &latest.ID
	case !errors.Is(err, sql.ErrNoRows):
		return codersdk.Foundation{}, xerrors.Errorf("get latest version: %w", err)
	}

	// The state build only identifies the applied version while the state
	// came from an Apply that ran to completion or failed part way.
	if f.StateBuildID.Valid && (f.Status == database.FoundationStatusApplied || f.Status == database.FoundationStatusFailed) {
		build, err := api.Database.GetFoundationBuildByID(ctx, f.StateBuildID.UUID)
		if err != nil {
			return codersdk.Foundation{}, xerrors.Errorf("get state build: %w", err)
		}
		converted.AppliedVersionID = &build.FoundationVersionID
	}

	var lastApplyTemplateIDs []uuid.UUID
	if f.OutputSnapshotID.Valid {
		snapshot, err := api.Database.GetFoundationOutputSnapshotPublicByID(ctx, f.OutputSnapshotID.UUID)
		if err != nil {
			return codersdk.Foundation{}, xerrors.Errorf("get output snapshot: %w", err)
		}
		converted.Outputs, err = foundation.PublicOutputs(snapshot.PublicValues, snapshot.OutputMetadata)
		if err != nil {
			return codersdk.Foundation{}, xerrors.Errorf("decode output snapshot %s: %w", snapshot.ID, err)
		}
		lastApplyTemplateIDs = snapshot.TemplateIDs
	}

	converted.Templates, err = api.foundationTemplates(ctx, f.ID, lastApplyTemplateIDs)
	if err != nil {
		return codersdk.Foundation{}, xerrors.Errorf("get templates: %w", err)
	}
	return converted, nil
}

// foundationTemplates lists the templates attached to a foundation and those
// included in its last Apply, as far as the caller can read them.
func (api *API) foundationTemplates(ctx context.Context, foundationID uuid.UUID, lastApplyTemplateIDs []uuid.UUID) ([]codersdk.FoundationTemplate, error) {
	inLastApply := make(map[uuid.UUID]bool, len(lastApplyTemplateIDs))
	for _, id := range lastApplyTemplateIDs {
		inLastApply[id] = true
	}

	attached, err := api.Database.GetTemplatesByFoundationID(ctx, foundationID)
	if err != nil {
		return nil, xerrors.Errorf("get attached templates: %w", err)
	}
	templates := make([]codersdk.FoundationTemplate, 0, len(attached))
	listed := make(map[uuid.UUID]bool, len(attached))
	for _, template := range attached {
		templates = append(templates, convertFoundationTemplate(template, true, inLastApply[template.ID]))
		listed[template.ID] = true
	}

	// Templates detached since the last Apply still rely on its resources
	// until the next Apply drops them.
	var detachedIDs []uuid.UUID
	for _, id := range slice.Unique(lastApplyTemplateIDs) {
		if !listed[id] {
			detachedIDs = append(detachedIDs, id)
		}
	}
	if len(detachedIDs) > 0 {
		detached, err := api.Database.GetTemplatesWithFilter(ctx, database.GetTemplatesWithFilterParams{
			IDs: detachedIDs,
		})
		if err != nil {
			return nil, xerrors.Errorf("get detached templates: %w", err)
		}
		for _, template := range detached {
			if listed[template.ID] {
				continue
			}
			templates = append(templates, convertFoundationTemplate(template, false, true))
			listed[template.ID] = true
		}
	}

	slices.SortFunc(templates, func(a, b codersdk.FoundationTemplate) int {
		return cmp.Or(
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.ID.String(), b.ID.String()),
		)
	})
	return templates, nil
}

func convertFoundationTemplate(template database.Template, associated, inLastApply bool) codersdk.FoundationTemplate {
	return codersdk.FoundationTemplate{
		ID:          template.ID,
		Name:        template.Name,
		DisplayName: template.DisplayName,
		Icon:        template.Icon,
		Associated:  associated,
		InLastApply: inLastApply,
	}
}

func convertFoundationVersion(version database.FoundationVersion, creators map[uuid.UUID]codersdk.MinimalUser) codersdk.FoundationVersion {
	return codersdk.FoundationVersion{
		ID:             version.ID,
		FoundationID:   version.FoundationID,
		OrganizationID: version.OrganizationID,
		Name:           version.Name,
		Message:        version.Message,
		FileID:         version.FileID,
		CreatedBy:      foundationCreator(creators, version.CreatedBy),
		CreatedAt:      version.CreatedAt,
	}
}

// foundationUsers returns the users who created foundations or versions,
// keyed by ID. Anyone who can read a foundation sees its creators, the same
// way template readers see template authors, so the lookup does not require
// permission to read the users.
func (api *API) foundationUsers(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]codersdk.MinimalUser, error) {
	users := make(map[uuid.UUID]codersdk.MinimalUser, len(ids))
	ids = slice.Unique(ids)
	if len(ids) == 0 {
		return users, nil
	}
	//nolint:gocritic // Only the minimal user is returned, as for template authors.
	rows, err := api.Database.GetUsersByIDs(dbauthz.AsSystemRestricted(ctx), ids)
	if err != nil {
		return nil, xerrors.Errorf("get users: %w", err)
	}
	for _, row := range rows {
		users[row.ID] = db2sdk.MinimalUser(row)
	}
	return users, nil
}

func foundationCreator(creators map[uuid.UUID]codersdk.MinimalUser, id uuid.UUID) codersdk.MinimalUser {
	if creator, ok := creators[id]; ok {
		return creator
	}
	return codersdk.MinimalUser{ID: id}
}

func nullUUIDPtr(id uuid.NullUUID) *uuid.UUID {
	if !id.Valid {
		return nil
	}
	return &id.UUID
}
