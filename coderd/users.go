package coderd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/gitsshkey"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/searchquery"
	"github.com/coder/coder/v2/coderd/telemetry"
	"github.com/coder/coder/v2/coderd/userpassword"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/codersdk"
)

// userDebugOIDC returns the OIDC debug context for the user.
// Not going to expose this via swagger as the return payload is not guaranteed
// to be consistent between releases.
//
// @Summary Debug OIDC context for a user
// @ID debug-oidc-context-for-a-user
// @Security CoderSessionToken
// @Tags Agents
// @Success 200 "Success"
// @Param user path string true "User ID, name, or me"
// @Router /api/v2/debug/{user}/debug-link [get]
// @x-apidocgen {"skip": true}
func (api *API) userDebugOIDC(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
	)

	if user.LoginType != database.LoginTypeOIDC {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "User is not an OIDC user.",
		})
		return
	}

	link, err := api.Database.GetUserLinkByUserIDLoginType(ctx, database.GetUserLinkByUserIDLoginTypeParams{
		UserID:    user.ID,
		LoginType: database.LoginTypeOIDC,
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get user links.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, link.Claims)
}

// Returns the merged OIDC claims for the authenticated user.
//
// @Summary Get OIDC claims for the authenticated user
// @Description Returns the merged OpenID Connect (OIDC) claims from your last OIDC login, where userinfo claims take precedence over ID token claims.
// @Description Returns `400` unless your account uses the `oidc` login type.
// @ID get-oidc-claims-for-the-authenticated-user
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Success 200 {object} codersdk.OIDCClaimsResponse
// @Router /api/v2/users/oidc-claims [get]
func (api *API) userOIDCClaims(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx    = r.Context()
		apiKey = httpmw.APIKey(r)
	)

	user, err := api.Database.GetUserByID(ctx, apiKey.UserID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get user.",
			Detail:  err.Error(),
		})
		return
	}

	if user.LoginType != database.LoginTypeOIDC {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "User is not an OIDC user.",
		})
		return
	}

	//nolint:gocritic // GetUserLinkByUserIDLoginType requires reading
	// rbac.ResourceSystem. The endpoint is scoped to the authenticated
	// user's own identity via apiKey, so this is safe.
	link, err := api.Database.GetUserLinkByUserIDLoginType(
		dbauthz.AsSystemRestricted(ctx),
		database.GetUserLinkByUserIDLoginTypeParams{
			UserID:    user.ID,
			LoginType: database.LoginTypeOIDC,
		},
	)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get user link.",
			Detail:  err.Error(),
		})
		return
	}

	claims := link.Claims.MergedClaims
	if claims == nil {
		claims = map[string]interface{}{}
	}
	httpapi.Write(ctx, rw, http.StatusOK, codersdk.OIDCClaimsResponse{
		Claims: claims,
	})
}

// Returns whether the initial user has been created or not.
//
// @Summary Check initial user created
// @Description Returns `200` when the deployment already has its initial user and `404` when it doesn't.
// @Description Doesn't require a session token.
// @ID check-initial-user-created
// @Produce json
// @Tags Users
// @Success 200 {object} codersdk.Response
// @Router /api/v2/users/first [get]
func (api *API) firstUser(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// nolint:gocritic // Getting user count is a system function.
	userCount, err := api.Database.GetUserCount(dbauthz.AsSystemRestricted(ctx), false)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user count.",
			Detail:  err.Error(),
		})
		return
	}

	if userCount == 0 {
		httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
			Message: "The initial user has not been created!",
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.Response{
		Message: "The initial user has already been created!",
	})
}

// Creates the initial user for a Coder deployment.
//
// @Summary Create initial user
// @Description Creates the initial user in the default organization and gives the user the Owner role.
// @Description Works only while the deployment has no users, and returns `409` after that.
// @Description Doesn't require a session token.
// @ID create-initial-user
// @Accept json
// @Produce json
// @Tags Users
// @Param request body codersdk.CreateFirstUserRequest true "Initial user account to create. `email`, `username`, and `password` are required."
// @Success 201 {object} codersdk.CreateFirstUserResponse
// @Router /api/v2/users/first [post]
func (api *API) postFirstUser(rw http.ResponseWriter, r *http.Request) {
	// The first user can also be created via oidc, so if making changes to the flow,
	// ensure that the oidc flow is also updated. Both flows call
	// lockFirstUserSetup so that only one request creates the first user.
	ctx := r.Context()
	var createUser codersdk.CreateFirstUserRequest
	if !httpapi.Read(ctx, rw, r, &createUser) {
		return
	}

	// This should only function for the first user.
	// nolint:gocritic // Getting user count is a system function.
	userCount, err := api.Database.GetUserCount(dbauthz.AsSystemRestricted(ctx), false)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user count.",
			Detail:  err.Error(),
		})
		return
	}

	// If a user already exists, the initial admin user no longer can be created.
	if userCount != 0 {
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "The initial user has already been created.",
		})
		return
	}

	if api.setupTokenRequired() && !api.setupTokenMatches(createUser.SetupToken) {
		httpapi.Write(ctx, rw, http.StatusForbidden, setupTokenRefused())
		return
	}

	err = userpassword.Validate(createUser.Password)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Password is invalid",
			Validations: []codersdk.ValidationError{{
				Field:  "password",
				Detail: err.Error(),
			}},
		})
		return
	}

	if createUser.Trial && api.TrialGenerator != nil {
		err = api.TrialGenerator(ctx, codersdk.LicensorTrialRequest{
			Email:       createUser.Email,
			FirstName:   createUser.TrialInfo.FirstName,
			LastName:    createUser.TrialInfo.LastName,
			PhoneNumber: createUser.TrialInfo.PhoneNumber,
			JobTitle:    createUser.TrialInfo.JobTitle,
			CompanyName: createUser.TrialInfo.CompanyName,
			Country:     createUser.TrialInfo.Country,
			Developers:  createUser.TrialInfo.Developers,
			Source:      codersdk.LicensorTrialSourceNewUser,
		})
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Failed to generate trial",
				Detail:  err.Error(),
			})
			return
		}
	}

	//nolint:gocritic // needed to create first user
	defaultOrg, err := api.Database.GetDefaultOrganization(dbauthz.AsSystemRestricted(ctx))
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching default organization. If you are encountering this error, you will have to restart the Coder deployment.",
			Detail:  err.Error(),
		})
		return
	}

	var user database.User
	err = api.Database.InTx(func(tx database.Store) error {
		// Another request can pass the count above at the same time, so
		// the count that decides is the one taken under the lock.
		userCount, err := lockFirstUserSetup(ctx, tx)
		if err != nil {
			return err
		}
		if userCount != 0 {
			return errFirstUserExists
		}

		//nolint:gocritic // needed to create first user
		user, err = api.CreateUser(dbauthz.AsSystemRestricted(ctx), tx, CreateUserRequest{
			CreateUserRequestWithOrgs: codersdk.CreateUserRequestWithOrgs{
				Email:    createUser.Email,
				Username: createUser.Username,
				Name:     createUser.Name,
				Password: createUser.Password,
				// There's no reason to create the first user as dormant, since you have
				// to login immediately anyways.
				UserStatus:      new(codersdk.UserStatusActive),
				OrganizationIDs: []uuid.UUID{defaultOrg.ID},
			},
			LoginType:          database.LoginTypePassword,
			RBACRoles:          []string{rbac.RoleOwner().String()},
			accountCreatorName: "coder",
		})
		return err
	}, firstUserSetupTxOptions())
	if errors.Is(err, errFirstUserExists) {
		api.Logger.Warn(ctx, "refused a first user request because another request created the first user at the same time",
			slog.F("remote_addr", r.RemoteAddr))
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "The initial user has already been created.",
		})
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error creating user.",
			Detail:  err.Error(),
		})
		return
	}

	if api.RefreshEntitlements != nil {
		err = api.RefreshEntitlements(ctx)
		if err != nil {
			api.Logger.Error(ctx, "failed to refresh entitlements after generating trial license")
			return
		}
	} else {
		api.Logger.Debug(ctx, "entitlements will not be refreshed")
	}

	telemetryUser := telemetry.ConvertUser(user)
	// Send the initial users email address!
	telemetryUser.Email = &user.Email
	// Only populate onboarding data when the client actually sent it. A nil
	// OnboardingInfo means the request came from an older client, the CLI, or
	// the OIDC flow — not from a user who answered "no" to every question.
	var onboarding *telemetry.FirstUserOnboarding
	if createUser.OnboardingInfo != nil {
		onboarding = &telemetry.FirstUserOnboarding{
			NewsletterMarketing: createUser.OnboardingInfo.NewsletterMarketing,
			NewsletterReleases:  createUser.OnboardingInfo.NewsletterReleases,
		}
	}
	api.Telemetry.Report(&telemetry.Snapshot{
		Users:               []telemetry.User{telemetryUser},
		FirstUserOnboarding: onboarding,
	})

	httpapi.Write(ctx, rw, http.StatusCreated, codersdk.CreateFirstUserResponse{
		UserID:         user.ID,
		OrganizationID: defaultOrg.ID,
	})
}

// @Summary Get users
// @Description Returns the users you can read, filtered by the `q` search query and paged with `limit`, `offset`, or `after_id`.
// @Description Use it to find users by status, role, or login type, for example `status:active role:owner`.
// @ID get-users
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param q query string false "Search query in the format `key:value`. Available keys are: `name`, `username`, `email`, `status`, `service_account`, `role`, `last_seen_after`, `last_seen_before`, `created_after`, `created_before`, `github_com_user_id`, `login_type`, and `search`. Text without a key, or with the `search` key, matches the username, name, or email. Other keys return `400`."
// @Param after_id query string false "ID of the last result on the previous page. Returns the results after it, which pages faster than `offset`." format(uuid)
// @Param limit query int false "Maximum number of results to return. The default, `0`, returns all results."
// @Param offset query int false "Number of results to skip, for paging through results with `limit`."
// @Success 200 {object} codersdk.GetUsersResponse
// @Router /api/v2/users [get]
func (api *API) users(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, userCount, ok := api.GetUsers(rw, r)
	if !ok {
		return
	}

	userIDs := make([]uuid.UUID, 0, len(users))
	for _, user := range users {
		userIDs = append(userIDs, user.ID)
	}
	organizationIDsByMemberIDsRows, err := api.Database.GetOrganizationIDsByMemberIDs(ctx, userIDs)
	if xerrors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user's organizations.",
			Detail:  err.Error(),
		})
		return
	}
	organizationIDsByUserID := map[uuid.UUID][]uuid.UUID{}
	for _, organizationIDsByMemberIDsRow := range organizationIDsByMemberIDsRows {
		organizationIDsByUserID[organizationIDsByMemberIDsRow.UserID] = organizationIDsByMemberIDsRow.OrganizationIDs
	}

	var aiSeatSet map[uuid.UUID]struct{}
	if api.Entitlements.Enabled(codersdk.FeatureAIGovernanceUserLimit) {
		var aiSeatUserIDs []uuid.UUID
		//nolint:gocritic // AI seat state is a system-level read gated by entitlement.
		aiSeatUserIDs, err = api.Database.GetUserAISeatStates(dbauthz.AsSystemRestricted(ctx), userIDs)
		if err != nil {
			if !xerrors.Is(err, sql.ErrNoRows) {
				api.Logger.Warn(
					ctx,
					"failed to fetch AI seat states for users",
					slog.F("user_count", len(userIDs)),
					slog.Error(err),
				)
			}
			aiSeatUserIDs = nil
		}

		aiSeatSet = make(map[uuid.UUID]struct{}, len(aiSeatUserIDs))
		for _, uid := range aiSeatUserIDs {
			aiSeatSet[uid] = struct{}{}
		}
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.GetUsersResponse{
		Users: convertUsers(users, organizationIDsByUserID, aiSeatSet),
		Count: int(userCount),
	})
}

func (api *API) GetUsers(rw http.ResponseWriter, r *http.Request) ([]database.User, int64, bool) {
	ctx := r.Context()
	query := r.URL.Query().Get("q")
	params, errs := searchquery.Users(query)
	if len(errs) > 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message:     "Invalid user search query.",
			Validations: errs,
		})
		return nil, -1, false
	}

	paginationParams, ok := ParsePagination(rw, r)
	if !ok {
		return nil, -1, false
	}

	userRows, err := api.Database.GetUsers(ctx, database.GetUsersParams{
		AfterID:          paginationParams.AfterID,
		Search:           params.Search,
		Name:             params.Name,
		ExactUsername:    params.ExactUsername,
		ExactEmail:       params.ExactEmail,
		Status:           params.Status,
		IsServiceAccount: params.IsServiceAccount,
		RbacRole:         params.RbacRole,
		LastSeenBefore:   params.LastSeenBefore,
		LastSeenAfter:    params.LastSeenAfter,
		CreatedAfter:     params.CreatedAfter,
		CreatedBefore:    params.CreatedBefore,
		GithubComUserID:  params.GithubComUserID,
		LoginType:        params.LoginType,
		IncludeSystem:    params.IncludeSystem,
		// #nosec G115 - Pagination offsets are small and fit in int32
		OffsetOpt: int32(paginationParams.Offset),
		// #nosec G115 - Pagination limits are small and fit in int32
		LimitOpt: int32(paginationParams.Limit),
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching users.",
			Detail:  err.Error(),
		})
		return nil, -1, false
	}

	// GetUsers does not return ErrNoRows because it uses a window function to get the count.
	// So we need to check if the userRows is empty and return an empty array if so.
	if len(userRows) == 0 {
		return []database.User{}, 0, true
	}

	users := database.ConvertUserRows(userRows)
	return users, userRows[0].Count, true
}

// Creates a new user.
//
// @Summary Create new user
// @Description Creates a user account, or a service account for automation when `service_account` is `true`.
// @Description Requires permission to create users.
// @Description Creating a service account also requires a Premium license.
// @ID create-new-user
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Users
// @Param request body codersdk.CreateUserRequest true "User account to create. Set `organization_ids` to at least one organization, or `service_account` to `true` for a service account, which can't have an email or password."
// @Success 201 {object} codersdk.User
// @Router /api/v2/users [post]
func (api *API) postUser(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	auditor := *api.Auditor.Load()
	aReq, commitAudit := audit.InitRequest[database.User](rw, &audit.RequestParams{
		Audit:   auditor,
		Log:     api.Logger,
		Request: r,
		Action:  database.AuditActionCreate,
	})
	defer commitAudit()

	var req codersdk.CreateUserRequestWithOrgs
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}

	// Service accounts must use login_type 'none' and have no password
	// or email.
	if req.ServiceAccount {
		// The client can omit login type for a service account and it will be
		// set for them below. But if they request the wrong one, we have to let
		// them know.
		if req.UserLoginType != "" && req.UserLoginType != codersdk.LoginTypeNone {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Service accounts must use login type 'none'.",
			})
			return
		}
		if req.Password != "" {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Password cannot be set for service accounts.",
			})
			return
		}
		if req.Email != "" {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Email cannot be set for service accounts.",
			})
			return
		}
		if req.UserStatus != nil && *req.UserStatus == codersdk.UserStatusDormant {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Service accounts can't be dormant.",
			})
			return
		}

		req.UserLoginType = codersdk.LoginTypeNone

		// Service accounts are a Premium feature.
		if !api.Entitlements.Enabled(codersdk.FeatureServiceAccounts) {
			httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
				Message: fmt.Sprintf("%s is a Premium feature. Contact sales!", codersdk.FeatureServiceAccounts.Humanize()),
			})
			return
		}
	} else if req.UserLoginType == "" {
		// Default to password auth
		req.UserLoginType = codersdk.LoginTypePassword
	}

	if !req.ServiceAccount && req.UserLoginType == codersdk.LoginTypeNone {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Login type 'none' requires a service account.",
		})
		return
	}

	if req.UserLoginType != codersdk.LoginTypePassword && req.Password != "" {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("Password cannot be set for non-password (%q) authentication.", req.UserLoginType),
		})
		return
	}

	// If password auth is disabled, don't allow new users to be
	// created with a password!
	if api.DeploymentValues.DisablePasswordAuth && req.UserLoginType == codersdk.LoginTypePassword {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "Password based authentication is disabled! Unable to provision new users with password authentication.",
		})
		return
	}

	if len(req.OrganizationIDs) == 0 {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "No organization specified to place the user as a member of. It is required to specify at least one organization id to place the user in.",
			Detail:  "required at least 1 value for the array 'organization_ids'",
			Validations: []codersdk.ValidationError{
				{
					Field:  "organization_ids",
					Detail: "Missing values, this cannot be empty",
				},
			},
		})
		return
	}

	// TODO: @emyrk Authorize the organization create if the createUser will do that.

	_, err := api.Database.GetUserByEmailOrUsername(ctx, database.GetUserByEmailOrUsernameParams{
		Username: req.Username,
		Email:    req.Email,
	})
	if err == nil {
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "User already exists.",
		})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user.",
			Detail:  err.Error(),
		})
		return
	}

	// If an organization was provided, make sure it exists.
	for i, orgID := range req.OrganizationIDs {
		var orgErr error
		if orgID != uuid.Nil {
			_, orgErr = api.Database.GetOrganizationByID(ctx, orgID)
		} else {
			var defaultOrg database.Organization
			defaultOrg, orgErr = api.Database.GetDefaultOrganization(ctx)
			if orgErr == nil {
				// converts uuid.Nil --> default org.ID
				req.OrganizationIDs[i] = defaultOrg.ID
			}
		}
		if orgErr != nil {
			if httpapi.Is404Error(orgErr) {
				httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
					Message: fmt.Sprintf("Organization does not exist with the provided id %q.", orgID),
				})
				return
			}

			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error fetching organization.",
				Detail:  orgErr.Error(),
			})
			return
		}
	}

	var loginType database.LoginType
	switch req.UserLoginType {
	case codersdk.LoginTypeNone:
		loginType = database.LoginTypeNone
	case codersdk.LoginTypePassword:
		err = userpassword.Validate(req.Password)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Password is invalid",
				Validations: []codersdk.ValidationError{{
					Field:  "password",
					Detail: err.Error(),
				}},
			})
			return
		}
		loginType = database.LoginTypePassword
	case codersdk.LoginTypeOIDC:
		if api.OIDCConfig == nil {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "You must configure OIDC before creating OIDC users.",
			})
			return
		}
		loginType = database.LoginTypeOIDC
	case codersdk.LoginTypeGithub:
		loginType = database.LoginTypeGithub
	default:
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("Unsupported login type %q for manually creating new users.", req.UserLoginType),
		})
		return
	}

	apiKey := httpmw.APIKey(r)

	accountCreator, err := api.Database.GetUserByID(ctx, apiKey.UserID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Unable to determine the details of the actor creating the account.",
		})
		return
	}

	user, err := api.CreateUser(ctx, api.Database, CreateUserRequest{
		CreateUserRequestWithOrgs: req,
		LoginType:                 loginType,
		accountCreatorName:        accountCreator.Name,
		RBACRoles:                 req.Roles,
	})

	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "You are not authorized to create users.",
		})
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error creating user.",
			Detail:  err.Error(),
		})
		return
	}

	aReq.New = user

	// Report when users are added!
	api.Telemetry.Report(&telemetry.Snapshot{
		Users: []telemetry.User{telemetry.ConvertUser(user)},
	})

	sdkUser := db2sdk.User(user, req.OrganizationIDs)
	api.enrichUserAISeat(ctx, &sdkUser)
	httpapi.Write(ctx, rw, http.StatusCreated, sdkUser)
}

// @Summary Delete user
// @Description Deletes a user account and notifies the deployment's user admins.
// @Description Requires permission to delete users.
// @Description You can't delete yourself or a user who still has workspaces, so delete their workspaces first.
// @ID delete-user
// @Security CoderSessionToken
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200
// @Router /api/v2/users/{user} [delete]
func (api *API) deleteUser(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	auditor := *api.Auditor.Load()
	user := httpmw.UserParam(r)
	auth := httpmw.UserAuthorization(r.Context())
	aReq, commitAudit := audit.InitRequest[database.User](rw, &audit.RequestParams{
		Audit:   auditor,
		Log:     api.Logger,
		Request: r,
		Action:  database.AuditActionDelete,
	})
	aReq.Old = user
	defer commitAudit()

	if auth.ID == user.ID.String() {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "You cannot delete yourself!",
		})
		return
	}

	apiKey := httpmw.APIKey(r)
	accountDeleter, err := api.Database.GetUserByID(ctx, apiKey.UserID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Unable to determine the details of the actor deleting the account.",
		})
		return
	}
	if slices.Contains(user.RBACRoles, rbac.RoleOwner().String()) &&
		!slices.Contains(accountDeleter.RBACRoles, rbac.RoleOwner().String()) {
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "Only owners can delete an owner.",
		})
		return
	}

	// This query is ONLY done to get the workspace count, so we use a system
	// context to return ALL workspaces. Not just workspaces the user can view.
	// nolint:gocritic
	workspaces, err := api.Database.GetWorkspaces(dbauthz.AsSystemRestricted(ctx), database.GetWorkspacesParams{
		OwnerID: user.ID,
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching workspaces.",
			Detail:  err.Error(),
		})
		return
	}
	if len(workspaces) > 0 {
		httpapi.Write(ctx, rw, http.StatusExpectationFailed, codersdk.Response{
			Message: "You cannot delete a user that has workspaces. Delete their workspaces and try again!",
		})
		return
	}

	err = api.Database.UpdateUserDeletedByID(ctx, user.ID)
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error deleting user.",
			Detail:  err.Error(),
		})
		return
	}
	user.Deleted = true
	aReq.New = user

	userAdmins, err := findUserAdmins(ctx, api.Database)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user admins.",
			Detail:  err.Error(),
		})
		return
	}

	for _, u := range userAdmins {
		// nolint: gocritic // Need notifier actor to enqueue notifications
		if _, err := api.NotificationsEnqueuer.Enqueue(dbauthz.AsNotifier(ctx), u.ID, notifications.TemplateUserAccountDeleted,
			map[string]string{
				"deleted_account_name":      user.Username,
				"deleted_account_user_name": user.Name,
				"initiator":                 accountDeleter.Name,
				"account_type":              accountTypeLabel(user),
			},
			"api-users-delete",
			user.ID,
		); err != nil {
			api.Logger.Warn(ctx, "unable to notify about deleted user", slog.F("deleted_user", user.Username), slog.Error(err))
		}
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.Response{
		Message: "User has been deleted!",
	})
}

// Returns the parameterized user requested. All validation
// is completed in the middleware for this route.
//
// @Summary Get user by name
// @Description Returns a user's account details, including status, login type, and organization IDs.
// @Description You can read your own account, and reading other users requires permission to read users.
// @ID get-user-by-name
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.User
// @Router /api/v2/users/{user} [get]
func (api *API) userByName(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)
	organizationIDs, err := userOrganizationIDs(ctx, api, user)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user's organizations.",
			Detail:  err.Error(),
		})
		return
	}

	sdkUser := db2sdk.User(user, organizationIDs)
	api.enrichUserAISeat(ctx, &sdkUser)
	httpapi.Write(ctx, rw, http.StatusOK, sdkUser)
}

// Returns the user's login type. This only works if the api key for authorization
// and the requested user match. Eg: 'me'
//
// @Summary Get user login type
// @Description Returns the user's login type, such as `password`, `github`, or `oidc`.
// @Description You can only query your own login type, so use `me` or your own user ID.
// @Description For any other user, the call returns `403` if you can read that user and `404` otherwise.
// @ID get-user-login-type
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.UserLoginType
// @Router /api/v2/users/{user}/login-type [get]
func (*API) userLoginType(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
		key  = httpmw.APIKey(r)
	)

	if key.UserID != user.ID {
		// Currently this is only valid for querying yourself.
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: "You are not authorized to view this user's login type.",
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.UserLoginType{
		LoginType: codersdk.LoginType(user.LoginType),
	})
}

type updateUserEmailAuditFields struct {
	OldEmail string `json:"old_email,omitempty"`
	NewEmail string `json:"new_email,omitempty"`
}

// putUserEmailExperimental updates a user's email address and revokes all of
// their Coder credentials.
//
// @Summary Update user email
// @ID update-user-email-experimental
// @Security CoderSessionToken
// @Accept json
// @Tags Users
// @Param request body codersdk.UpdateUserEmailRequest true "Update email request"
// @Success 204
// @Router /api/experimental/users/email [put]
// @x-apidocgen {"skip": true}
func (api *API) putUserEmailExperimental(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx         = r.Context()
		apiKey      = httpmw.APIKey(r)
		auditor     = *api.Auditor.Load()
		auditFields = &updateUserEmailAuditFields{}
		aReq, done  = audit.InitRequest[database.User](rw, &audit.RequestParams{
			Audit:            auditor,
			Log:              api.Logger,
			Request:          r,
			Action:           database.AuditActionWrite,
			AdditionalFields: auditFields,
		})
	)
	defer done()

	actor, err := api.Database.GetUserByID(ctx, apiKey.UserID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Failed to get acting user.",
			Detail:  err.Error(),
		})
		return
	}
	aReq.Old = actor

	if !slices.Contains(actor.RBACRoles, rbac.RoleOwner().String()) {
		httpapi.ResourceNotFound(rw)
		return
	}

	var rawReq struct {
		OldEmail string `json:"old_email"`
		NewEmail string `json:"new_email"`
	}
	if !httpapi.Read(ctx, rw, r, &rawReq) {
		return
	}
	auditFields.OldEmail = rawReq.OldEmail
	auditFields.NewEmail = rawReq.NewEmail

	req := codersdk.UpdateUserEmailRequest{
		OldEmail: rawReq.OldEmail,
		NewEmail: rawReq.NewEmail,
	}
	if err := httpapi.Validate.Struct(req); err != nil {
		var validationErrors validator.ValidationErrors
		if errors.As(err, &validationErrors) {
			apiErrors := make([]codersdk.ValidationError, 0, len(validationErrors))
			for _, validationError := range validationErrors {
				apiErrors = append(apiErrors, codersdk.ValidationError{
					Field:  validationError.Field(),
					Detail: fmt.Sprintf("Validation failed for tag %q with value: \"%v\"", validationError.Tag(), validationError.Value()),
				})
			}
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message:     "Validation failed.",
				Validations: apiErrors,
			})
			return
		}
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error validating request body payload.",
			Detail:  err.Error(),
		})
		return
	}

	var updated database.User
	err = api.Database.InTx(func(tx database.Store) error {
		target, err := tx.GetUserByEmailOrUsername(ctx, database.GetUserByEmailOrUsernameParams{
			Email: req.OldEmail,
		})
		if err != nil {
			return err
		}
		aReq.Old = target

		if target.ID == actor.ID {
			return errUpdateUserEmailSelf
		}
		if strings.EqualFold(req.OldEmail, req.NewEmail) {
			return errUpdateUserEmailUnchanged
		}

		updated, err = tx.UpdateUserEmail(ctx, database.UpdateUserEmailParams{
			OldEmail:  req.OldEmail,
			NewEmail:  req.NewEmail,
			UpdatedAt: dbtime.Now(),
		})
		if err != nil {
			return xerrors.Errorf("update user email: %w", err)
		}

		//nolint:gocritic // This break-glass operation must revoke all API keys
		// owned by the target user, not only keys visible to the acting owner.
		return tx.DeleteAPIKeysByUserID(dbauthz.AsAPIKeyRevoker(ctx, target.ID), target.ID)
	}, nil)
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			httpapi.ResourceNotFound(rw)
		case errors.Is(err, errUpdateUserEmailSelf):
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "You cannot update your own email address.",
			})
		case errors.Is(err, errUpdateUserEmailUnchanged):
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "The old and new email addresses must differ beyond letter casing.",
			})
		case database.IsUniqueViolation(err, database.UniqueIndexUsersEmail),
			database.IsUniqueViolation(err, database.UniqueUsersEmailLowerIndex):
			httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
				Message: "A user with the new email address already exists.",
			})
		default:
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Failed to update user email.",
				Detail:  err.Error(),
			})
		}
		return
	}

	aReq.New = updated
	rw.WriteHeader(http.StatusNoContent)
}

var (
	errUpdateUserEmailSelf      = xerrors.New("cannot update own email")
	errUpdateUserEmailUnchanged = xerrors.New("old and new email are equal")
)

// @Summary Update user profile
// @Description Updates a user's username, display name, and avatar URL.
// @Description Changing a username, including your own, requires permission to update users, and updating another user's profile requires permission to update personal user data.
// @Description The avatar URL applies only to users with the `password` or `none` login type.
// @ID update-user-profile
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param request body codersdk.UpdateUserProfileRequest true "Updated profile. `username` is required. `avatar_url` is ignored for users whose login type isn't `password` or `none`."
// @Success 200 {object} codersdk.User
// @Router /api/v2/users/{user}/profile [put]
func (api *API) putUserProfile(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		user              = httpmw.UserParam(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.User](rw, &audit.RequestParams{
			Audit:   auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionWrite,
		})
	)
	defer commitAudit()
	aReq.Old = user

	var params codersdk.UpdateUserProfileRequest
	if !httpapi.Read(ctx, rw, r, &params) {
		return
	}

	// If caller wants to update user's username, they need "update_users" permission.
	// This is restricted to user admins only.
	if params.Username != user.Username && !api.Authorize(r, policy.ActionUpdate, user) {
		httpapi.ResourceNotFound(rw)
		return
	}

	existentUser, err := api.Database.GetUserByEmailOrUsername(ctx, database.GetUserByEmailOrUsernameParams{
		Username: params.Username,
	})
	isDifferentUser := existentUser.ID != user.ID

	if err == nil && isDifferentUser {
		responseErrors := []codersdk.ValidationError{{
			Field:  "username",
			Detail: "This username is already in use.",
		}}
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message:     "A user with this username already exists.",
			Validations: responseErrors,
		})
		return
	}
	if !errors.Is(err, sql.ErrNoRows) && isDifferentUser {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user.",
			Detail:  err.Error(),
		})
		return
	}

	// Avatars for password and none login types are managed manually. For
	// other login types the avatar is synced from the identity provider on
	// login, so we preserve the existing value and ignore any submitted one.
	avatarURL := user.AvatarURL
	if user.LoginType == database.LoginTypePassword || user.LoginType == database.LoginTypeNone {
		avatarURL = params.AvatarURL
	}

	updatedUserProfile, err := api.Database.UpdateUserProfile(ctx, database.UpdateUserProfileParams{
		ID:        user.ID,
		Email:     user.Email,
		Name:      params.Name,
		AvatarURL: avatarURL,
		Username:  params.Username,
		UpdatedAt: dbtime.Now(),
	})
	aReq.New = updatedUserProfile

	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error updating user.",
			Detail:  err.Error(),
		})
		return
	}

	organizationIDs, err := userOrganizationIDs(ctx, api, user)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user's organizations.",
			Detail:  err.Error(),
		})
		return
	}

	sdkUser := db2sdk.User(updatedUserProfile, organizationIDs)
	api.enrichUserAISeat(ctx, &sdkUser)
	httpapi.Write(ctx, rw, http.StatusOK, sdkUser)
}

// @Summary Suspend user account
// @Description Suspends a user account by setting its status to `suspended`, which stops the user from signing in.
// @Description Requires permission to update users.
// @Description You can't suspend yourself or a user with the Owner role.
// @ID suspend-user-account
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.User
// @Router /api/v2/users/{user}/status/suspend [put]
func (api *API) putSuspendUserAccount() func(rw http.ResponseWriter, r *http.Request) {
	return api.putUserStatus(database.UserStatusSuspended)
}

// @Summary Activate user account
// @Description Sets a user's status to `active`, for example to reactivate a suspended account.
// @Description Requires permission to update users.
// @ID activate-user-account
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.User
// @Router /api/v2/users/{user}/status/activate [put]
func (api *API) putActivateUserAccount() func(rw http.ResponseWriter, r *http.Request) {
	return api.putUserStatus(database.UserStatusActive)
}

func (api *API) putUserStatus(status database.UserStatus) func(rw http.ResponseWriter, r *http.Request) {
	return func(rw http.ResponseWriter, r *http.Request) {
		var (
			ctx               = r.Context()
			user              = httpmw.UserParam(r)
			apiKey            = httpmw.APIKey(r)
			auditor           = *api.Auditor.Load()
			aReq, commitAudit = audit.InitRequest[database.User](rw, &audit.RequestParams{
				Audit:   auditor,
				Log:     api.Logger,
				Request: r,
				Action:  database.AuditActionWrite,
			})
		)
		defer commitAudit()
		aReq.Old = user

		if status == database.UserStatusSuspended {
			// There are some manual protections when suspending a user to
			// prevent certain situations.
			switch {
			case user.ID == apiKey.UserID:
				// Suspending yourself is not allowed, as you can lock yourself
				// out of the system.
				httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
					Message: "You cannot suspend yourself.",
				})
				return
			case slice.Contains(user.RBACRoles, rbac.RoleOwner().String()):
				// You may not suspend an owner
				httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
					Message: fmt.Sprintf("You cannot suspend a user with the %q role. You must remove the role first.", rbac.RoleOwner()),
				})
				return
			}
		}

		actingUser, err := api.Database.GetUserByID(ctx, apiKey.UserID)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Unable to determine the details of the actor creating the account.",
			})
			return
		}

		targetUser, err := api.Database.UpdateUserStatus(ctx, database.UpdateUserStatusParams{
			ID:         user.ID,
			Status:     status,
			UpdatedAt:  dbtime.Now(),
			UserIsSeen: false,
		})
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: fmt.Sprintf("Internal error updating user's status to %q.", status),
				Detail:  err.Error(),
			})
			return
		}
		aReq.New = targetUser

		err = api.notifyUserStatusChanged(ctx, actingUser.Name, user, status)
		if err != nil {
			api.Logger.Warn(ctx, "unable to notify about changed user's status", slog.F("affected_user", user.Username), slog.Error(err))
		}

		organizations, err := userOrganizationIDs(ctx, api, user)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error fetching user's organizations.",
				Detail:  err.Error(),
			})
			return
		}

		sdkUser := db2sdk.User(targetUser, organizations)
		api.enrichUserAISeat(ctx, &sdkUser)
		httpapi.Write(ctx, rw, http.StatusOK, sdkUser)
	}
}

func (api *API) notifyUserStatusChanged(ctx context.Context, actingUserName string, targetUser database.User, status database.UserStatus) error {
	var labels map[string]string
	var data map[string]any
	var adminTemplateID, personalTemplateID uuid.UUID
	switch status {
	case database.UserStatusSuspended:
		labels = map[string]string{
			"suspended_account_name":      targetUser.Username,
			"suspended_account_user_name": targetUser.Name,
			"initiator":                   actingUserName,
			"account_type":                accountTypeLabel(targetUser),
		}
		data = map[string]any{
			"user": map[string]any{"id": targetUser.ID, "name": targetUser.Name, "email": targetUser.Email},
		}
		adminTemplateID = notifications.TemplateUserAccountSuspended
		personalTemplateID = notifications.TemplateYourAccountSuspended
	case database.UserStatusActive:
		labels = map[string]string{
			"activated_account_name":      targetUser.Username,
			"activated_account_user_name": targetUser.Name,
			"initiator":                   actingUserName,
			"account_type":                accountTypeLabel(targetUser),
		}
		data = map[string]any{
			"user": map[string]any{"id": targetUser.ID, "name": targetUser.Name, "email": targetUser.Email},
		}
		adminTemplateID = notifications.TemplateUserAccountActivated
		personalTemplateID = notifications.TemplateYourAccountActivated
	default:
		api.Logger.Error(ctx, "user status is not supported", slog.F("username", targetUser.Username), slog.F("user_status", string(status)))
		return xerrors.Errorf("unable to notify admins as the user's status is unsupported")
	}

	userAdmins, err := findUserAdmins(ctx, api.Database)
	if err != nil {
		api.Logger.Error(ctx, "unable to find user admins", slog.Error(err))
	}

	// Send notifications to user admins and affected user
	for _, u := range userAdmins {
		// nolint:gocritic // Need notifier actor to enqueue notifications
		if _, err := api.NotificationsEnqueuer.EnqueueWithData(dbauthz.AsNotifier(ctx), u.ID, adminTemplateID,
			labels, data, "api-put-user-status",
			targetUser.ID,
		); err != nil {
			api.Logger.Warn(ctx, "unable to notify about changed user's status", slog.F("affected_user", targetUser.Username), slog.Error(err))
		}
	}
	// nolint:gocritic // Need notifier actor to enqueue notifications
	if _, err := api.NotificationsEnqueuer.EnqueueWithData(dbauthz.AsNotifier(ctx), targetUser.ID, personalTemplateID,
		labels, data, "api-put-user-status",
		targetUser.ID,
	); err != nil {
		api.Logger.Warn(ctx, "unable to notify user about status change of their account", slog.F("affected_user", targetUser.Username), slog.Error(err))
	}
	return nil
}

// @Summary Get user appearance settings
// @Description Returns the user's appearance settings: theme preference, theme mode, light and dark themes, and terminal font.
// @Description You can read your own settings, and reading another user's settings requires permission to read personal user data.
// @ID get-user-appearance-settings
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.UserAppearanceSettings
// @Router /api/v2/users/{user}/appearance [get]
func (api *API) userAppearanceSettings(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
	)

	settings, err := api.Database.GetUserAppearanceSettings(ctx, user.ID)
	if err != nil {
		writeUserSettingsReadError(ctx, rw, err)
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, userAppearanceSettingsFromRow(settings))
}

func userAppearanceSettingsFromRow(settings database.GetUserAppearanceSettingsRow) codersdk.UserAppearanceSettings {
	return codersdk.UserAppearanceSettings{
		ThemePreference:  settings.ThemePreference,
		ThemeMode:        codersdk.ThemeMode(settings.ThemeMode),
		ThemeLight:       settings.ThemeLight,
		ThemeDark:        settings.ThemeDark,
		TerminalFont:     codersdk.TerminalFontName(settings.TerminalFont),
		TerminalFontSize: settings.TerminalFontSize,
	}
}

func isLegacyAutoThemePreference(themePreference string) bool {
	switch themePreference {
	case "auto", "auto-protan-deuter", "auto-tritan":
		return true
	default:
		return false
	}
}

func writeUserSettingsReadError(ctx context.Context, rw http.ResponseWriter, err error) {
	httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
		Message: "Error reading user settings.",
		Detail:  err.Error(),
	})
}

// @Summary Update user appearance settings
// @Description Sets the user's theme and terminal font, using one theme for every mode or separate light and dark themes.
// @Description You can update your own settings, and updating another user's settings requires permission to update personal user data.
// @ID update-user-appearance-settings
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param request body codersdk.UpdateUserAppearanceSettingsRequest true "New appearance settings. `theme_preference` and `terminal_font` are required. Set `theme_mode` to `single` or `sync`, and set `theme_light` and `theme_dark` when `theme_mode` is `sync`. Omit `theme_mode` to keep the saved mode and themes."
// @Success 200 {object} codersdk.UserAppearanceSettings
// @Router /api/v2/users/{user}/appearance [put]
func (api *API) putUserAppearanceSettings(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
	)

	var params codersdk.UpdateUserAppearanceSettingsRequest
	if !httpapi.Read(ctx, rw, r, &params) {
		return
	}

	if !isValidFontName(params.TerminalFont) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Unsupported font family.",
		})
		return
	}

	// theme_mode is optional for backward compatibility. Older CLI
	// clients do not know about theme_mode or the sync slots, so an
	// omitted mode must leave those fields untouched instead of replacing
	// them with single-mode defaults. Legacy auto values are the exception:
	// the old UI used them to mean sync-with-system, so clearing theme_mode
	// lets modern clients migrate them on read.
	themeModeProvided := params.ThemeMode != codersdk.ThemeModeUnset
	updateThemeMode := themeModeProvided
	isSyncMode := params.ThemeMode == codersdk.ThemeModeSync
	isSingleMode := params.ThemeMode == codersdk.ThemeModeSingle
	updateThemeLight := isSyncMode || (isSingleMode && params.ThemeLight != "")
	updateThemeDark := isSyncMode || (isSingleMode && params.ThemeDark != "")
	themeMode := params.ThemeMode
	if !updateThemeMode && isLegacyAutoThemePreference(params.ThemePreference) {
		updateThemeMode = true
		themeMode = codersdk.ThemeModeUnset
	}

	var updatedSettings database.GetUserAppearanceSettingsRow

	err := api.Database.InTx(func(tx database.Store) error {
		_, err := tx.UpdateUserThemePreference(ctx, database.UpdateUserThemePreferenceParams{
			UserID:          user.ID,
			ThemePreference: params.ThemePreference,
		})
		if err != nil {
			return xerrors.Errorf("update user theme preference: %w", err)
		}

		if updateThemeMode {
			_, err = tx.UpdateUserThemeMode(ctx, database.UpdateUserThemeModeParams{
				UserID:    user.ID,
				ThemeMode: string(themeMode),
			})
			if err != nil {
				return xerrors.Errorf("update user theme mode: %w", err)
			}
		}

		if updateThemeLight {
			_, err = tx.UpdateUserThemeLight(ctx, database.UpdateUserThemeLightParams{
				UserID:     user.ID,
				ThemeLight: params.ThemeLight,
			})
			if err != nil {
				return xerrors.Errorf("update user theme light: %w", err)
			}
		}

		if updateThemeDark {
			_, err = tx.UpdateUserThemeDark(ctx, database.UpdateUserThemeDarkParams{
				UserID:    user.ID,
				ThemeDark: params.ThemeDark,
			})
			if err != nil {
				return xerrors.Errorf("update user theme dark: %w", err)
			}
		}

		_, err = tx.UpdateUserTerminalFont(ctx, database.UpdateUserTerminalFontParams{
			UserID:       user.ID,
			TerminalFont: string(params.TerminalFont),
		})
		if err != nil {
			return xerrors.Errorf("update user terminal font: %w", err)
		}

		if params.TerminalFontSize != 0 {
			_, err = tx.UpdateUserTerminalFontSize(ctx, database.UpdateUserTerminalFontSizeParams{
				UserID:           user.ID,
				TerminalFontSize: params.TerminalFontSize,
			})
			if err != nil {
				return xerrors.Errorf("update user terminal font size: %w", err)
			}
		}

		updatedSettings, err = tx.GetUserAppearanceSettings(ctx, user.ID)
		if err != nil {
			return xerrors.Errorf("get updated user appearance settings: %w", err)
		}

		return nil
	}, nil)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error updating user appearance settings.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, userAppearanceSettingsFromRow(updatedSettings))
}

// @Summary Get user preference settings
// @Description Returns the user's Coder Agents chat preferences: the display modes for thinking, shell tool output, and code diffs, whether to collapse assistant steps, the send shortcut, the order of the chat overview sections, and the favorite model IDs.
// @Description You can read your own settings, and reading another user's settings requires permission to read personal user data.
// @ID get-user-preference-settings
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.UserPreferenceSettings
// @Router /api/v2/users/{user}/preferences [get]
func (api *API) userPreferenceSettings(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
	)

	thinkingMode, err := api.Database.GetUserThinkingDisplayMode(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	shellToolMode, err := api.Database.GetUserShellToolDisplayMode(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	codeDiffMode, err := api.Database.GetUserCodeDiffDisplayMode(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	collapseAssistantSteps, err := api.Database.GetUserCollapseAssistantSteps(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	agentChatSendShortcut, err := api.Database.GetUserAgentChatSendShortcut(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	agentChatOverviewOpen, err := api.Database.GetUserAgentChatOverviewOpen(ctx, user.ID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	chatOverviewSectionOrder, err := api.Database.GetUserChatOverviewSectionOrder(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	favoriteModelIDs, err := api.Database.GetUserFavoriteModelIDs(ctx, user.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Error reading user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, codersdk.UserPreferenceSettings{
		ThinkingDisplayMode:      sanitizeThinkingDisplayMode(thinkingMode),
		ShellToolDisplayMode:     sanitizeShellToolDisplayMode(shellToolMode),
		CodeDiffDisplayMode:      sanitizeAgentDisplayMode(codeDiffMode),
		CollapseAssistantSteps:   collapseAssistantSteps,
		AgentChatSendShortcut:    sanitizeAgentChatSendShortcut(agentChatSendShortcut),
		AgentChatOverviewOpen:    agentChatOverviewOpen,
		ChatOverviewSectionOrder: sanitizeChatOverviewSectionOrder(chatOverviewSectionOrder),
		FavoriteModelIDs:         sanitizeFavoriteModelIDs(favoriteModelIDs),
	})
}

// @Summary Update user preference settings
// @Description Updates the user's Coder Agents chat preferences and returns all of them.
// @Description Fields you omit keep their current values.
// @Description You can update your own settings, and updating another user's settings requires permission to update personal user data.
// @ID update-user-preference-settings
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param request body codersdk.UpdateUserPreferenceSettingsRequest true "New preference settings. `thinking_display_mode` accepts `auto`, `preview`, `always_expanded`, or `always_collapsed`. `shell_tool_display_mode` and `code_diff_display_mode` accept `auto`, `always_expanded`, or `always_collapsed`. `agent_chat_send_shortcut` accepts `enter` or `modifier_enter`. `chat_overview_section_order` accepts up to 16 unique section IDs, each 1 to 32 lowercase letters, digits, or underscores, and an empty list restores the default order. `favorite_model_ids` accepts up to 100 unique, non-empty model IDs of at most 64 bytes each, and an empty list clears the favorites."
// @Success 200 {object} codersdk.UserPreferenceSettings
// @Router /api/v2/users/{user}/preferences [put]
func (api *API) putUserPreferenceSettings(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx  = r.Context()
		user = httpmw.UserParam(r)
	)

	var params codersdk.UpdateUserPreferenceSettingsRequest
	if !httpapi.Read(ctx, rw, r, &params) {
		return
	}

	if params.ThinkingDisplayMode != "" &&
		!slices.Contains(codersdk.ValidThinkingDisplayModes, params.ThinkingDisplayMode) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid thinking display mode.",
			Validations: []codersdk.ValidationError{
				{Field: "thinking_display_mode", Detail: thinkingDisplayModeValidationDetail},
			},
		})
		return
	}
	if params.ShellToolDisplayMode != "" &&
		!slices.Contains(codersdk.ValidAgentDisplayModes, params.ShellToolDisplayMode) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid shell tool display mode.",
			Validations: []codersdk.ValidationError{
				{Field: "shell_tool_display_mode", Detail: agentDisplayModeValidationDetail},
			},
		})
		return
	}
	if params.CodeDiffDisplayMode != "" &&
		!slices.Contains(codersdk.ValidAgentDisplayModes, params.CodeDiffDisplayMode) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid code diff display mode.",
			Validations: []codersdk.ValidationError{
				{Field: "code_diff_display_mode", Detail: agentDisplayModeValidationDetail},
			},
		})
		return
	}
	if params.AgentChatSendShortcut != "" &&
		!slices.Contains(codersdk.ValidAgentChatSendShortcuts, params.AgentChatSendShortcut) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid agent chat send shortcut.",
			Validations: []codersdk.ValidationError{
				{Field: "agent_chat_send_shortcut", Detail: agentChatSendShortcutValidationDetail},
			},
		})
		return
	}
	if !isValidChatOverviewSectionOrder(params.ChatOverviewSectionOrder) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid chat overview section order.",
			Validations: []codersdk.ValidationError{
				{Field: "chat_overview_section_order", Detail: chatOverviewSectionOrderValidationDetail},
			},
		})
		return
	}
	if !isValidFavoriteModelIDs(params.FavoriteModelIDs) {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid favorite model IDs.",
			Validations: []codersdk.ValidationError{
				{Field: "favorite_model_ids", Detail: favoriteModelIDsValidationDetail},
			},
		})
		return
	}
	var settings codersdk.UserPreferenceSettings
	err := api.Database.InTx(func(tx database.Store) error {
		if params.ThinkingDisplayMode != "" {
			updated, err := tx.UpdateUserThinkingDisplayMode(ctx, database.UpdateUserThinkingDisplayModeParams{
				UserID:              user.ID,
				ThinkingDisplayMode: string(params.ThinkingDisplayMode),
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating thinking display mode.", err)
			}
			settings.ThinkingDisplayMode = sanitizeThinkingDisplayMode(updated)
		} else {
			stored, err := tx.GetUserThinkingDisplayMode(ctx, user.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return newUserPreferenceSettingsAPIError("Error reading thinking display mode.", err)
			}
			settings.ThinkingDisplayMode = sanitizeThinkingDisplayMode(stored)
		}

		if params.ShellToolDisplayMode != "" {
			updated, err := tx.UpdateUserShellToolDisplayMode(ctx, database.UpdateUserShellToolDisplayModeParams{
				UserID:               user.ID,
				ShellToolDisplayMode: string(params.ShellToolDisplayMode),
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating shell tool display mode.", err)
			}
			settings.ShellToolDisplayMode = sanitizeShellToolDisplayMode(updated)
		} else {
			stored, err := tx.GetUserShellToolDisplayMode(ctx, user.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return newUserPreferenceSettingsAPIError("Error reading shell tool display mode.", err)
			}
			settings.ShellToolDisplayMode = sanitizeShellToolDisplayMode(stored)
		}

		if params.CodeDiffDisplayMode != "" {
			updated, err := tx.UpdateUserCodeDiffDisplayMode(ctx, database.UpdateUserCodeDiffDisplayModeParams{
				UserID:              user.ID,
				CodeDiffDisplayMode: string(params.CodeDiffDisplayMode),
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating code diff display mode.", err)
			}
			settings.CodeDiffDisplayMode = sanitizeAgentDisplayMode(updated)
		} else {
			stored, err := tx.GetUserCodeDiffDisplayMode(ctx, user.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return newUserPreferenceSettingsAPIError("Error reading code diff display mode.", err)
			}
			settings.CodeDiffDisplayMode = sanitizeAgentDisplayMode(stored)
		}

		if params.CollapseAssistantSteps != nil {
			updated, err := tx.UpdateUserCollapseAssistantSteps(ctx, database.UpdateUserCollapseAssistantStepsParams{
				UserID:                 user.ID,
				CollapseAssistantSteps: *params.CollapseAssistantSteps,
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating user collapse assistant steps.", err)
			}
			settings.CollapseAssistantSteps = updated
		} else {
			stored, err := tx.GetUserCollapseAssistantSteps(ctx, user.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return newUserPreferenceSettingsAPIError("Error reading collapse assistant steps.", err)
			}
			settings.CollapseAssistantSteps = stored
		}

		if params.AgentChatSendShortcut != "" {
			updated, err := tx.UpdateUserAgentChatSendShortcut(ctx, database.UpdateUserAgentChatSendShortcutParams{
				UserID:                user.ID,
				AgentChatSendShortcut: string(params.AgentChatSendShortcut),
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating agent chat send shortcut.", err)
			}
			settings.AgentChatSendShortcut = sanitizeAgentChatSendShortcut(updated)
		} else {
			stored, err := tx.GetUserAgentChatSendShortcut(ctx, user.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return newUserPreferenceSettingsAPIError("Error reading agent chat send shortcut.", err)
			}
			settings.AgentChatSendShortcut = sanitizeAgentChatSendShortcut(stored)
		}

		if params.AgentChatOverviewOpen != nil {
			updated, err := tx.UpdateUserAgentChatOverviewOpen(ctx, database.UpdateUserAgentChatOverviewOpenParams{
				UserID:                user.ID,
				AgentChatOverviewOpen: *params.AgentChatOverviewOpen,
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating agent chat overview open.", err)
			}
			settings.AgentChatOverviewOpen = updated
		} else {
			stored, err := tx.GetUserAgentChatOverviewOpen(ctx, user.ID)
			if err != nil {
				return newUserPreferenceSettingsAPIError("Error reading agent chat overview open.", err)
			}
			settings.AgentChatOverviewOpen = stored
		}

		if params.ChatOverviewSectionOrder != nil {
			encoded, err := json.Marshal(params.ChatOverviewSectionOrder)
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error encoding chat overview section order.", err)
			}
			updated, err := tx.UpdateUserChatOverviewSectionOrder(ctx, database.UpdateUserChatOverviewSectionOrderParams{
				UserID:                   user.ID,
				ChatOverviewSectionOrder: string(encoded),
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating chat overview section order.", err)
			}
			settings.ChatOverviewSectionOrder = sanitizeChatOverviewSectionOrder(updated)
		} else {
			stored, err := tx.GetUserChatOverviewSectionOrder(ctx, user.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return newUserPreferenceSettingsAPIError("Error reading chat overview section order.", err)
			}
			settings.ChatOverviewSectionOrder = sanitizeChatOverviewSectionOrder(stored)
		}

		if params.FavoriteModelIDs != nil {
			encoded, err := json.Marshal(params.FavoriteModelIDs)
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error encoding favorite model IDs.", err)
			}
			updated, err := tx.UpdateUserFavoriteModelIDs(ctx, database.UpdateUserFavoriteModelIDsParams{
				UserID:           user.ID,
				FavoriteModelIDs: string(encoded),
			})
			if err != nil {
				return newUserPreferenceSettingsAPIError("Internal error updating favorite model IDs.", err)
			}
			settings.FavoriteModelIDs = sanitizeFavoriteModelIDs(updated)
		} else {
			stored, err := tx.GetUserFavoriteModelIDs(ctx, user.ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return newUserPreferenceSettingsAPIError("Error reading favorite model IDs.", err)
			}
			settings.FavoriteModelIDs = sanitizeFavoriteModelIDs(stored)
		}
		return nil
	}, database.DefaultTXOptions().WithID("user_preference_settings"))
	if err != nil {
		var apiErr userPreferenceSettingsAPIError
		if errors.As(err, &apiErr) {
			httpapi.Write(ctx, rw, apiErr.statusCode, apiErr.response)
			return
		}
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error updating user preference settings.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, settings)
}

type userPreferenceSettingsAPIError struct {
	statusCode int
	response   codersdk.Response
	err        error
}

func newUserPreferenceSettingsAPIError(message string, err error) userPreferenceSettingsAPIError {
	return userPreferenceSettingsAPIError{
		statusCode: http.StatusInternalServerError,
		response: codersdk.Response{
			Message: message,
			Detail:  err.Error(),
		},
		err: err,
	}
}

func (e userPreferenceSettingsAPIError) Error() string {
	return fmt.Sprintf("%s: %s", e.response.Message, e.err)
}

func (e userPreferenceSettingsAPIError) Unwrap() error {
	return e.err
}

const (
	thinkingDisplayModeValidationDetail   = "must be one of: auto, preview, always_expanded, always_collapsed"
	agentDisplayModeValidationDetail      = "must be one of: auto, always_expanded, always_collapsed"
	agentChatSendShortcutValidationDetail = "must be one of: enter, modifier_enter"
)

var (
	chatOverviewSectionOrderValidationDetail = fmt.Sprintf(
		"must list at most %d unique section IDs, each 1 to %d characters of lowercase letters, digits, or underscores",
		codersdk.ChatOverviewSectionOrderMaxEntries, codersdk.ChatOverviewSectionIDMaxLength,
	)
	chatOverviewSectionIDRegex       = regexp.MustCompile(`^[a-z0-9_]+$`)
	favoriteModelIDsValidationDetail = fmt.Sprintf(
		"must list at most %d unique, non-empty model IDs, each at most %d bytes",
		codersdk.FavoriteModelIDsMaxEntries, codersdk.FavoriteModelIDMaxLength,
	)
)

func sanitizeThinkingDisplayMode(raw string) codersdk.ThinkingDisplayMode {
	mode := codersdk.ThinkingDisplayMode(raw)
	if slices.Contains(codersdk.ValidThinkingDisplayModes, mode) {
		return mode
	}
	return codersdk.ThinkingDisplayModeAuto
}

func sanitizeShellToolDisplayMode(raw string) codersdk.AgentDisplayMode {
	mode := sanitizeAgentDisplayMode(raw)
	if mode == "" {
		return codersdk.AgentDisplayModeAlwaysCollapsed
	}
	return mode
}

func sanitizeAgentDisplayMode(raw string) codersdk.AgentDisplayMode {
	mode := codersdk.AgentDisplayMode(raw)
	if slices.Contains(codersdk.ValidAgentDisplayModes, mode) {
		return mode
	}
	return ""
}

func sanitizeAgentChatSendShortcut(raw string) codersdk.AgentChatSendShortcut {
	shortcut := codersdk.AgentChatSendShortcut(raw)
	if slices.Contains(codersdk.ValidAgentChatSendShortcuts, shortcut) {
		return shortcut
	}
	return codersdk.AgentChatSendShortcutEnter
}

// isValidChatOverviewSectionOrder reports whether order is a bounded list of
// unique section IDs. The frontend owns the ID names, so only their shape is
// checked.
func isValidChatOverviewSectionOrder(order []string) bool {
	if len(order) > codersdk.ChatOverviewSectionOrderMaxEntries {
		return false
	}
	seen := make(map[string]struct{}, len(order))
	for _, id := range order {
		if len(id) > codersdk.ChatOverviewSectionIDMaxLength || !chatOverviewSectionIDRegex.MatchString(id) {
			return false
		}
		if _, ok := seen[id]; ok {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}

// sanitizeChatOverviewSectionOrder decodes a stored section order. A missing,
// malformed, or invalid value yields an empty, non-nil list.
func sanitizeChatOverviewSectionOrder(raw string) []string {
	var order []string
	if err := json.Unmarshal([]byte(raw), &order); err != nil || order == nil || !isValidChatOverviewSectionOrder(order) {
		return []string{}
	}
	return order
}

// isValidFavoriteModelIDs reports whether ids is a bounded list of unique,
// non-empty model IDs. The IDs are opaque to the server, so a favorite that
// refers to a deleted model is still accepted.
func isValidFavoriteModelIDs(ids []string) bool {
	if len(ids) > codersdk.FavoriteModelIDsMaxEntries {
		return false
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" || len(id) > codersdk.FavoriteModelIDMaxLength {
			return false
		}
		if _, ok := seen[id]; ok {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}

// sanitizeFavoriteModelIDs decodes stored favorite model IDs. A missing,
// malformed, or invalid value yields an empty, non-nil list.
func sanitizeFavoriteModelIDs(raw string) []string {
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil || ids == nil || !isValidFavoriteModelIDs(ids) {
		return []string{}
	}
	return ids
}

func isValidFontName(font codersdk.TerminalFontName) bool {
	return slices.Contains(codersdk.TerminalFontNames, font)
}

// @Summary Update user password
// @Description Changes a user's password and revokes all of the user's API keys.
// @Description Works only for users with the `password` login type, and changing your own password requires `old_password`.
// @Description Changing another user's password requires permission to update personal user data, and only an Owner can change an Owner's password.
// @ID update-user-password
// @Security CoderSessionToken
// @Accept json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param request body codersdk.UpdateUserPasswordRequest true "Current password in `old_password`, which is required when you change your own password, and the new password in `password`."
// @Success 204
// @Router /api/v2/users/{user}/password [put]
func (api *API) putUserPassword(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx               = r.Context()
		user              = httpmw.UserParam(r)
		params            codersdk.UpdateUserPasswordRequest
		apiKey            = httpmw.APIKey(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.User](rw, &audit.RequestParams{
			Audit:   auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionWrite,
		})
	)
	defer commitAudit()
	aReq.Old = user

	if !api.Authorize(r, policy.ActionUpdatePersonal, user) {
		httpapi.ResourceNotFound(rw)
		return
	}

	// Only owners can change the password of another owner.
	if apiKey.UserID != user.ID && slices.Contains(user.RBACRoles, rbac.RoleOwner().String()) {
		actingUser, err := api.Database.GetUserByID(ctx, apiKey.UserID)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error fetching acting user.",
				Detail:  err.Error(),
			})
			return
		}
		if !slices.Contains(actingUser.RBACRoles, rbac.RoleOwner().String()) {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Only owners can change the password of an owner.",
			})
			return
		}
	}

	if !httpapi.Read(ctx, rw, r, &params) {
		return
	}

	if user.LoginType != database.LoginTypePassword {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Users without password login type cannot change their password.",
		})
		return
	}

	// A user need to put its own password to update it
	if apiKey.UserID == user.ID && params.OldPassword == "" {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Old password is required.",
		})
		return
	}

	err := userpassword.Validate(params.Password)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid password.",
			Validations: []codersdk.ValidationError{
				{
					Field:  "password",
					Detail: err.Error(),
				},
			},
		})
		return
	}

	if params.OldPassword != "" {
		// if they send something let's validate it
		ok, err := userpassword.Compare(string(user.HashedPassword), params.OldPassword)
		if err != nil {
			httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
				Message: "Internal error with passwords.",
				Detail:  err.Error(),
			})
			return
		}
		if !ok {
			httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
				Message: "Old password is incorrect.",
				Validations: []codersdk.ValidationError{
					{
						Field:  "old_password",
						Detail: "Old password is incorrect.",
					},
				},
			})
			return
		}
	}

	// Prevent users reusing their old password.
	if match, _ := userpassword.Compare(string(user.HashedPassword), params.Password); match {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "New password cannot match old password.",
		})
		return
	}

	hashedPassword, err := userpassword.Hash(params.Password)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error hashing new password.",
			Detail:  err.Error(),
		})
		return
	}

	err = api.Database.InTx(func(tx database.Store) error {
		err = tx.UpdateUserHashedPassword(ctx, database.UpdateUserHashedPasswordParams{
			ID:             user.ID,
			HashedPassword: []byte(hashedPassword),
		})
		if err != nil {
			return xerrors.Errorf("update user hashed password: %w", err)
		}

		//nolint:gocritic // Password resets must revoke all keys owned by the
		// target user, not just keys addressable by the caller's actor.
		err = tx.DeleteAPIKeysByUserID(dbauthz.AsAPIKeyRevoker(ctx, user.ID), user.ID)
		if err != nil {
			return xerrors.Errorf("delete api keys by user ID: %w", err)
		}

		return nil
	}, nil)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error updating user's password.",
			Detail:  err.Error(),
		})
		return
	}

	newUser := user
	newUser.HashedPassword = []byte(hashedPassword)
	aReq.New = newUser

	rw.WriteHeader(http.StatusNoContent)
}

// @Summary Get user roles
// @Description Returns the user's site-wide roles and their roles in each organization.
// @Description You can read your own roles, and reading another user's roles requires permission to read personal user data.
// @ID get-user-roles
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {object} codersdk.User
// @Router /api/v2/users/{user}/roles [get]
func (api *API) userRoles(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)

	if !api.Authorize(r, policy.ActionReadPersonal, user) {
		httpapi.ResourceNotFound(rw)
		return
	}

	// TODO: Replace this with "GetAuthorizationUserRoles"
	resp := codersdk.UserRoles{
		Roles:             user.RBACRoles,
		OrganizationRoles: make(map[uuid.UUID][]string),
	}

	memberships, err := api.Database.OrganizationMembers(ctx, database.OrganizationMembersParams{
		UserID:         user.ID,
		OrganizationID: uuid.Nil,
		IncludeSystem:  false,
		GithubUserID:   0,
	})
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user's organization memberships.",
			Detail:  err.Error(),
		})
		return
	}

	for _, mem := range memberships {
		resp.OrganizationRoles[mem.OrganizationMember.OrganizationID] = mem.OrganizationMember.Roles
	}

	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// @Summary Assign role to user
// @Description Replaces the user's site-wide roles with the given `roles`.
// @Description Requires permission to assign roles, but you can assign only the roles that your own roles allow.
// @Description You can't change your own roles, or the roles of an OIDC user while OIDC role sync is enabled.
// @ID assign-role-to-user
// @Security CoderSessionToken
// @Accept json
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param request body codersdk.UpdateRoles true "Site-wide role names to assign, such as `template-admin`. The list replaces the user's current site-wide roles."
// @Success 200 {object} codersdk.User
// @Router /api/v2/users/{user}/roles [put]
func (api *API) putUserRoles(rw http.ResponseWriter, r *http.Request) {
	var (
		ctx = r.Context()
		// User is the user to modify.
		user              = httpmw.UserParam(r)
		apiKey            = httpmw.APIKey(r)
		auditor           = *api.Auditor.Load()
		aReq, commitAudit = audit.InitRequest[database.User](rw, &audit.RequestParams{
			Audit:   auditor,
			Log:     api.Logger,
			Request: r,
			Action:  database.AuditActionWrite,
		})
	)
	defer commitAudit()
	aReq.Old = user

	if user.LoginType == database.LoginTypeOIDC && api.IDPSync.SiteRoleSyncEnabled() {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Cannot modify roles for OIDC users when role sync is enabled.",
			Detail:  "'User Role Field' is set in the OIDC configuration. All role changes must come from the oidc identity provider.",
		})
		return
	}

	if apiKey.UserID == user.ID {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "You cannot change your own roles.",
		})
		return
	}

	var params codersdk.UpdateRoles
	if !httpapi.Read(ctx, rw, r, &params) {
		return
	}

	updatedUser, err := api.Database.UpdateUserRoles(ctx, database.UpdateUserRolesParams{
		GrantedRoles: params.Roles,
		ID:           user.ID,
	})
	if dbauthz.IsNotAuthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: err.Error(),
		})
		return
	}
	aReq.New = updatedUser

	organizationIDs, err := userOrganizationIDs(ctx, api, user)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user's organizations.",
			Detail:  err.Error(),
		})
		return
	}

	sdkUser := db2sdk.User(updatedUser, organizationIDs)
	api.enrichUserAISeat(ctx, &sdkUser)
	httpapi.Write(ctx, rw, http.StatusOK, sdkUser)
}

// Returns organizations the parameterized user has access to.
//
// @Summary Get organizations by user
// @Description Returns the organizations the user belongs to.
// @Description Returns only the organizations you can read.
// @ID get-organizations-by-user
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Success 200 {array} codersdk.Organization
// @Router /api/v2/users/{user}/organizations [get]
func (api *API) organizationsByUser(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := httpmw.UserParam(r)

	organizations, err := api.Database.GetOrganizationsByUserID(ctx, database.GetOrganizationsByUserIDParams{
		UserID:  user.ID,
		Deleted: sql.NullBool{Bool: false, Valid: true},
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
		organizations = []database.Organization{}
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching user's organizations.",
			Detail:  err.Error(),
		})
		return
	}

	// Only return orgs the user can read.
	organizations, err = AuthorizeFilter(api.HTTPAuth, r, policy.ActionRead, organizations)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching organizations.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, slice.List(organizations, db2sdk.Organization))
}

// @Summary Get organization by user and organization name
// @Description Returns the organization with the given name if you can read it.
// @Description The lookup uses only the organization name, so it doesn't check that the user is a member.
// @ID get-organization-by-user-and-organization-name
// @Security CoderSessionToken
// @Produce json
// @Tags Users
// @Param user path string true "User ID, username, or `me` for the authenticated user."
// @Param organizationname path string true "Name of the organization, not its ID."
// @Success 200 {object} codersdk.Organization
// @Router /api/v2/users/{user}/organizations/{organizationname} [get]
func (api *API) organizationByUserAndName(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	organizationName := chi.URLParam(r, "organizationname")
	organization, err := api.Database.GetOrganizationByName(ctx, database.GetOrganizationByNameParams{
		Name:    organizationName,
		Deleted: false,
	})
	if httpapi.Is404Error(err) {
		httpapi.ResourceNotFound(rw)
		return
	}
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching organization.",
			Detail:  err.Error(),
		})
		return
	}

	httpapi.Write(ctx, rw, http.StatusOK, db2sdk.Organization(organization))
}

type CreateUserRequest struct {
	codersdk.CreateUserRequestWithOrgs
	LoginType          database.LoginType
	SkipNotifications  bool
	accountCreatorName string
	RBACRoles          []string
}

func (api *API) CreateUser(ctx context.Context, store database.Store, req CreateUserRequest) (database.User, error) {
	// Ensure the username is valid. It's the caller's responsibility to ensure
	// the username is valid and unique.
	if usernameValid := codersdk.NameValid(req.Username); usernameValid != nil {
		return database.User{}, xerrors.Errorf("invalid username %q: %w", req.Username, usernameValid)
	}

	// If the caller didn't specify rbac roles, default to
	// a member of the site.
	rbacRoles := []string{}
	if req.RBACRoles != nil {
		rbacRoles = req.RBACRoles
	}

	var user database.User
	err := store.InTx(func(tx database.Store) error {
		orgRoles := make([]string, 0)

		status := ""
		if req.UserStatus != nil {
			status = string(*req.UserStatus)
		}
		params := database.InsertUserParams{
			ID:               uuid.New(),
			Email:            req.Email,
			Username:         req.Username,
			Name:             codersdk.NormalizeRealUsername(req.Name),
			CreatedAt:        dbtime.Now(),
			UpdatedAt:        dbtime.Now(),
			HashedPassword:   []byte{},
			RBACRoles:        rbacRoles,
			LoginType:        req.LoginType,
			Status:           status,
			IsServiceAccount: req.ServiceAccount,
		}
		// If a user signs up with OAuth, they can have no password!
		if req.Password != "" {
			hashedPassword, err := userpassword.Hash(req.Password)
			if err != nil {
				return xerrors.Errorf("hash password: %w", err)
			}
			params.HashedPassword = []byte(hashedPassword)
		}

		var err error
		user, err = tx.InsertUser(ctx, params)
		if err != nil {
			return xerrors.Errorf("create user: %w", err)
		}

		privateKey, publicKey, err := gitsshkey.Generate(api.SSHKeygenAlgorithm)
		if err != nil {
			return xerrors.Errorf("generate user gitsshkey: %w", err)
		}
		_, err = tx.InsertGitSSHKey(ctx, database.InsertGitSSHKeyParams{
			UserID:          user.ID,
			CreatedAt:       dbtime.Now(),
			UpdatedAt:       dbtime.Now(),
			PrivateKey:      privateKey,
			PrivateKeyKeyID: sql.NullString{}, // dbcrypt will set as required
			PublicKey:       publicKey,
		})
		if err != nil {
			return xerrors.Errorf("insert user gitsshkey: %w", err)
		}

		for _, orgID := range req.OrganizationIDs {
			_, err = tx.InsertOrganizationMember(ctx, database.InsertOrganizationMemberParams{
				OrganizationID: orgID,
				UserID:         user.ID,
				CreatedAt:      dbtime.Now(),
				UpdatedAt:      dbtime.Now(),
				// By default give them membership to the organization.
				Roles: orgRoles,
			})
			if err != nil {
				return xerrors.Errorf("create organization member for %q: %w", orgID.String(), err)
			}
		}

		return nil
	}, nil)
	if err != nil || req.SkipNotifications {
		return user, err
	}

	userAdmins, err := findUserAdmins(ctx, store)
	if err != nil {
		return user, xerrors.Errorf("find user admins: %w", err)
	}

	accountType := accountTypeLabel(user)

	for _, u := range userAdmins {
		if u.ID == user.ID {
			// If the new user is an admin, don't notify them about themselves.
			continue
		}
		if _, err := api.NotificationsEnqueuer.EnqueueWithData(
			// nolint:gocritic // Need notifier actor to enqueue notifications
			dbauthz.AsNotifier(ctx),
			u.ID,
			notifications.TemplateUserAccountCreated,
			map[string]string{
				"created_account_name":      user.Username,
				"created_account_user_name": user.Name,
				"initiator":                 req.accountCreatorName,
				"account_type":              accountType,
			},
			map[string]any{
				"user": map[string]any{"id": user.ID, "name": user.Name, "email": user.Email},
			},
			"api-users-create",
			user.ID,
		); err != nil {
			api.Logger.Warn(ctx, "unable to notify about created user", slog.F("created_user", user.Username), slog.Error(err))
		}
	}

	return user, err
}

// accountTypeLabel returns the notification label value that account lifecycle
// templates branch on to describe the account as a user or a service account.
func accountTypeLabel(u database.User) string {
	if u.IsServiceAccount {
		return "service"
	}
	return "user"
}

// findUserAdmins fetches all users with user admin permission including owners.
func findUserAdmins(ctx context.Context, store database.Store) ([]database.GetUsersRow, error) {
	userAdmins, err := store.GetUsers(ctx, database.GetUsersParams{
		RbacRole: []string{codersdk.RoleOwner, codersdk.RoleUserAdmin},
	})
	if err != nil {
		return nil, xerrors.Errorf("get owners: %w", err)
	}
	return userAdmins, nil
}

// enrichUserAISeat sets HasAISeat on the user when the feature is entitled.
func (api *API) enrichUserAISeat(ctx context.Context, user *codersdk.User) {
	if !api.Entitlements.Enabled(codersdk.FeatureAIGovernanceUserLimit) {
		return
	}

	//nolint:gocritic // AI seat state is a system-level read gated by entitlement.
	aiSeatUserIDs, err := api.Database.GetUserAISeatStates(
		dbauthz.AsSystemRestricted(ctx),
		[]uuid.UUID{user.ID},
	)
	if err != nil {
		if !xerrors.Is(err, sql.ErrNoRows) {
			api.Logger.Warn(
				ctx,
				"failed to fetch AI seat state for user",
				slog.F("user_id", user.ID),
				slog.Error(err),
			)
		}
		return
	}

	user.HasAISeat = len(aiSeatUserIDs) > 0
}

func convertUsers(users []database.User, organizationIDsByUserID map[uuid.UUID][]uuid.UUID, aiSeatSet map[uuid.UUID]struct{}) []codersdk.User {
	converted := make([]codersdk.User, 0, len(users))
	for _, u := range users {
		userOrganizationIDs := organizationIDsByUserID[u.ID]
		_, hasAISeat := aiSeatSet[u.ID]
		convertedUser := db2sdk.User(u, userOrganizationIDs)
		convertedUser.HasAISeat = hasAISeat
		converted = append(converted, convertedUser)
	}
	return converted
}

func userOrganizationIDs(ctx context.Context, api *API, user database.User) ([]uuid.UUID, error) {
	organizationIDsByMemberIDsRows, err := api.Database.GetOrganizationIDsByMemberIDs(ctx, []uuid.UUID{user.ID})
	if err != nil {
		return []uuid.UUID{}, err
	}

	// If you are in no orgs, then return an empty list.
	if len(organizationIDsByMemberIDsRows) == 0 {
		return []uuid.UUID{}, nil
	}

	member := organizationIDsByMemberIDsRows[0]
	return member.OrganizationIDs, nil
}

func convertAPIKey(k database.APIKey) codersdk.APIKey {
	// Derive a single legacy scope name for response compatibility.
	// Historically, the API exposed only two scope strings: "all" and
	// "application_connect". Continue to return those for clients even
	// though the database stores canonical values (e.g. "coder:all")
	// and may include low-level scopes.
	var legacyScope codersdk.APIKeyScope
	if k.Scopes.Has(database.ApiKeyScopeCoderApplicationConnect) {
		legacyScope = codersdk.APIKeyScopeApplicationConnect
	} else if k.Scopes.Has(database.ApiKeyScopeCoderAll) {
		legacyScope = codersdk.APIKeyScopeAll
	}

	scopes := make([]codersdk.APIKeyScope, 0, len(k.Scopes))
	for _, s := range k.Scopes {
		scopes = append(scopes, codersdk.APIKeyScope(s))
	}

	return codersdk.APIKey{
		ID:              k.ID,
		UserID:          k.UserID,
		LastUsed:        k.LastUsed,
		ExpiresAt:       k.ExpiresAt,
		CreatedAt:       k.CreatedAt,
		UpdatedAt:       k.UpdatedAt,
		LoginType:       codersdk.LoginType(k.LoginType),
		Scope:           legacyScope,
		Scopes:          scopes,
		LifetimeSeconds: k.LifetimeSeconds,
		TokenName:       k.TokenName,
		AllowList:       slice.List(k.AllowList, db2sdk.APIAllowListTarget),
	}
}
