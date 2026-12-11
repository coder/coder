package foundationshttp_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/foundations/foundationshttp"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestWriteError(t *testing.T) {
	t.Parallel()

	var (
		buildID     = uuid.MustParse("11111111-1111-1111-1111-111111111111")
		otherID     = uuid.MustParse("22222222-2222-2222-2222-222222222222")
		heartbeatAt = time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)
	)
	for _, tc := range []struct {
		name       string
		err        error
		wantStatus int
		// wantMessage is the whole message. wantDetail lists what the
		// detail must hold, and wantField is the field of the one
		// validation, if any.
		wantMessage string
		wantDetail  []string
		wantField   string
	}{
		{
			name:        "NotSucceededPlan",
			err:         foundations.ErrNotSucceededPlan,
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The build is not a Plan of this foundation that succeeded.",
			wantField:   "plan_build_id",
		},
		{
			name:        "PlanBuildNotFound",
			err:         foundations.ErrPlanBuildNotFound,
			wantStatus:  http.StatusNotFound,
			wantMessage: "The Plan does not exist.",
			wantField:   "plan_build_id",
		},
		{
			name:        "PlanModeMismatch",
			err:         foundations.ErrPlanModeMismatch,
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The Plan has the wrong plan mode.",
			wantField:   "plan_build_id",
		},
		{
			name:        "StateNotStored",
			err:         foundations.ErrStateNotStored,
			wantStatus:  http.StatusConflict,
			wantMessage: "The foundation's state is not stored.",
			wantDetail:  []string{"Push a state"},
		},
		{
			name:        "NoState",
			err:         foundations.ErrDestroyPlanNeedsState,
			wantStatus:  http.StatusConflict,
			wantMessage: "The foundation has no state.",
		},
		{
			name:        "NoVersion",
			err:         foundations.ErrNoVersion,
			wantStatus:  http.StatusConflict,
			wantMessage: "The foundation has no version.",
		},
		{
			name:        "VersionNotOfFoundation",
			err:         foundations.ErrVersionNotOfFoundation,
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The version is not a version of this foundation.",
			wantField:   "version_id",
		},
		{
			name:        "VersionNotFound",
			err:         foundations.ErrVersionNotFound,
			wantStatus:  http.StatusNotFound,
			wantMessage: "The version does not exist.",
			wantField:   "version_id",
		},
		{
			name:        "StatePushNeedsVersion",
			err:         foundations.ErrStatePushNeedsVersion,
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The foundation has no state, so the push has to name a version.",
			wantField:   "version_id",
		},
		{
			name:        "PlanFileMissing",
			err:         foundations.ErrPlanFileMissing,
			wantStatus:  http.StatusConflict,
			wantMessage: "The Plan's plan file is no longer stored.",
		},
		{
			name:        "BuildEnded",
			err:         foundations.ErrBuildEnded,
			wantStatus:  http.StatusConflict,
			wantMessage: "The build has ended.",
		},
		{
			name:        "CancelRequested",
			err:         foundations.ErrCancelRequested,
			wantStatus:  http.StatusConflict,
			wantMessage: "A cancel of the build is already requested.",
			wantDetail:  []string{"A forced cancel ends it at once."},
		},
		{
			name:        "PlanStale",
			err:         foundations.ErrPlanStale,
			wantStatus:  http.StatusConflict,
			wantMessage: "The Plan is stale.",
		},
		{
			name:        "JobTooLarge",
			err:         foundations.JobTooLargeError{Payload: foundations.JobPayload{VersionFilesBytes: 11, StateBytes: 22, PlanFileBytes: 33}},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The build is too large for a provisioner.",
			wantDetail:  []string{"files (11 bytes)", "state (22 bytes)", "plan file (33 bytes)", "66 bytes together", "at most 33488896"},
		},
		{
			name: "BuildRunning",
			err: foundations.BuildInProgressError{Build: foundations.InProgressBuild{
				ID: buildID, Number: 7, Action: database.FoundationBuildActionDestroy, PickedUp: true, LastHeartbeatAt: heartbeatAt,
			}},
			wantStatus:  http.StatusConflict,
			wantMessage: "An Apply or a Destroy of this foundation has not finished.",
			wantDetail:  []string{"Build 7", "destroy", buildID.String(), "2026-12-09T10:30:00Z"},
		},
		{
			name: "BuildQueued",
			err: foundations.BuildInProgressError{Build: foundations.InProgressBuild{
				ID: buildID, Number: 8, Action: database.FoundationBuildActionApply,
			}},
			wantStatus:  http.StatusConflict,
			wantMessage: "An Apply or a Destroy of this foundation has not finished.",
			wantDetail:  []string{"Build 8", "apply", buildID.String(), "waiting for a provisioner"},
		},
		{
			name:        "DestroyProtected",
			err:         foundations.ErrDestroyProtected,
			wantStatus:  http.StatusConflict,
			wantMessage: "Workspaces depend on this foundation.",
			wantDetail:  []string{"prevent_destroy_with_workspaces", "an Apply whose Plan removes every resource", "the number of dependent workspaces of each template", "plan_review"},
		},
		{
			name:        "StateInvalid",
			err:         foundations.StateInvalidError{Reason: "it has no lineage"},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The state is not a Terraform state file.",
			wantField:   "state",
		},
		{
			name:        "StateTooLarge",
			err:         foundations.StateTooLargeError{Size: foundations.MaxStateBytes + 1},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The state is too large.",
			wantField:   "state",
		},
		{
			name:        "StateLineage",
			err:         foundations.StateLineageError{Previous: "lineage-a", Next: "lineage-b"},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The state has another lineage than the current state.",
			wantDetail:  []string{"lineage-a", "lineage-b", "force"},
		},
		{
			name:        "StateSerial",
			err:         foundations.StateSerialError{Previous: 12, Next: 9},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The state has a lower serial than the current state.",
			wantDetail:  []string{"12", "9", "force"},
		},
		{
			name: "StateBuildChanged",
			err: foundations.StateBuildChangedError{
				Expected: uuid.NullUUID{},
				Current:  uuid.NullUUID{UUID: buildID, Valid: true},
			},
			wantStatus:  http.StatusConflict,
			wantMessage: "The current state is not on the expected build.",
			wantDetail:  []string{"names no build", "on build " + buildID.String()},
		},
		{
			name:        "DroppedOutputs",
			err:         foundations.DroppedOutputsError{Outputs: []string{"token", "vpc_id"}},
			wantStatus:  http.StatusConflict,
			wantMessage: "The template would lose outputs that its foundation publishes.",
			wantDetail:  []string{"token, vpc_id", "Set force to true"},
		},
		{
			name:        "TemplatesAttached",
			err:         foundations.TemplatesAttachedError{TemplateIDs: []uuid.UUID{buildID, otherID}},
			wantStatus:  http.StatusConflict,
			wantMessage: "Templates are attached to this foundation.",
			wantDetail:  []string{buildID.String() + ", " + otherID.String(), "Set force to true"},
		},
		{
			name:        "StateHoldsResources",
			err:         foundations.ErrStateHoldsResources,
			wantStatus:  http.StatusConflict,
			wantMessage: "The foundation's state holds resources.",
			wantDetail:  []string{"set orphan to true"},
		},
		{
			name:        "StateMayBeIncomplete",
			err:         foundations.ErrStateMayBeIncomplete,
			wantStatus:  http.StatusConflict,
			wantMessage: "The foundation's state may be incomplete.",
			wantDetail:  []string{"Set orphan to true"},
		},
		{
			name:        "BuildStateNotFound",
			err:         foundations.ErrBuildStateNotFound,
			wantStatus:  http.StatusNotFound,
			wantMessage: "The build holds no state.",
		},
		{
			name:        "FoundationStateNotFound",
			err:         foundations.ErrFoundationStateNotFound,
			wantStatus:  http.StatusNotFound,
			wantMessage: "The foundation has no state.",
		},
		{
			name:        "FoundationNotFound",
			err:         foundations.ErrFoundationNotFound,
			wantStatus:  http.StatusNotFound,
			wantMessage: "The foundation was not found.",
			wantDetail:  []string{"the template's organization"},
		},
		{
			name:        "TemplateFoundationChanged",
			err:         foundations.ErrTemplateFoundationChanged,
			wantStatus:  http.StatusConflict,
			wantMessage: "The template's foundation changed while the request ran.",
			wantDetail:  []string{"send the request again"},
		},
		{
			name:        "DeleteNeedsApply",
			err:         foundations.ErrDeleteNeedsApply,
			wantStatus:  http.StatusForbidden,
			wantMessage: "Deleting this foundation needs the apply permission.",
			wantDetail:  []string{"has state", "orphan"},
		},
		{
			name:        "DeleteNeedsAttach",
			err:         foundations.ErrDeleteNeedsAttach,
			wantStatus:  http.StatusForbidden,
			wantMessage: "Deleting this foundation with force needs the attach permission.",
			wantDetail:  []string{"force is set"},
		},
		{
			name:        "ProtectionChangeNeedsApply",
			err:         foundations.ErrProtectionChangeNeedsApply,
			wantStatus:  http.StatusForbidden,
			wantMessage: "Changing prevent_destroy_with_workspaces needs the apply permission.",
			wantDetail:  []string{"the value the setting has"},
		},
		{
			name:        "NameIsID",
			err:         foundations.NameIsIDError{Name: "0123456789abcdef0123456789abcdef"},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The name parses as an ID.",
			wantDetail:  []string{"UUID"},
			wantField:   "name",
		},
		{
			name:        "NameTaken",
			err:         foundations.NameTakenError{Name: "network"},
			wantStatus:  http.StatusConflict,
			wantMessage: `A foundation named "network" already exists in the organization.`,
			wantField:   "name",
		},
		{
			name:        "ReservedTags",
			err:         foundations.ReservedTagsError{Keys: []string{"scope", "owner"}},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The provisioner tags hold a key that a foundation cannot set.",
			wantDetail:  []string{`"scope" and "owner"`},
			wantField:   "provisioner_tags",
		},
		{
			name:        "NULCharacter",
			err:         foundations.NULCharacterError{Field: "description"},
			wantStatus:  http.StatusBadRequest,
			wantMessage: `The field "description" holds a NUL character.`,
			wantField:   "description",
		},
		{
			name:        "EmptyTagKey",
			err:         foundations.EmptyTagError{},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "A provisioner tag has an empty key.",
			wantField:   "provisioner_tags",
		},
		{
			name:        "EmptyTagValue",
			err:         foundations.EmptyTagError{Key: "cluster"},
			wantStatus:  http.StatusBadRequest,
			wantMessage: `The provisioner tag "cluster" has an empty value.`,
			wantField:   "provisioner_tags",
		},
		{
			name:        "VersionNameTaken",
			err:         foundations.VersionNameTakenError{Name: "v2"},
			wantStatus:  http.StatusConflict,
			wantMessage: `A version named "v2" already exists for this foundation.`,
			wantField:   "name",
		},
		{
			name:        "VersionFileNotFound",
			err:         foundations.ErrVersionFileNotFound,
			wantStatus:  http.StatusNotFound,
			wantMessage: "The file does not exist.",
			wantField:   "file_id",
		},
		{
			name:        "VersionFilesInvalid",
			err:         foundations.VersionFilesInvalidError{Reason: "untar: unexpected EOF"},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The files cannot be read as a Terraform module.",
			wantDetail:  []string{"untar: unexpected EOF"},
			wantField:   "file_id",
		},
		{
			name:        "VersionVariables",
			err:         foundations.VersionVariablesError{Names: []string{"region", "zone"}},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "The version declares variables.",
			wantDetail:  []string{"region, zone"},
			wantField:   "file_id",
		},
		{
			name:        "NotAuthorized",
			err:         xerrors.Errorf("insert build: %w", dbauthz.NotAuthorizedError{Err: xerrors.New("denied")}),
			wantStatus:  http.StatusForbidden,
			wantMessage: httpapi.ResourceForbiddenResponse.Message,
		},
		{
			name:        "NotFound",
			err:         xerrors.Errorf("lock foundation: %w", sql.ErrNoRows),
			wantStatus:  http.StatusNotFound,
			wantMessage: httpapi.ResourceNotFoundResponse.Message,
		},
		{
			name:        "AnythingElse",
			err:         xerrors.New("connection reset"),
			wantStatus:  http.StatusInternalServerError,
			wantMessage: "Internal error.",
			wantDetail:  []string{"connection reset"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A check of a locked foundation returns its refusal through the
			// transaction, which wraps it.
			for form, err := range map[string]error{
				"Bare":    tc.err,
				"Wrapped": xerrors.Errorf("execute transaction: %w", tc.err),
			} {
				t.Run(form, func(t *testing.T) {
					t.Parallel()
					ctx := testutil.Context(t, testutil.WaitShort)

					rw := httptest.NewRecorder()
					foundationshttp.WriteError(ctx, rw, err)

					res := rw.Result()
					defer res.Body.Close()
					require.Equal(t, tc.wantStatus, res.StatusCode)
					var response codersdk.Response
					require.NoError(t, json.NewDecoder(res.Body).Decode(&response))
					require.Equal(t, tc.wantMessage, response.Message)
					for _, want := range tc.wantDetail {
						require.Contains(t, response.Detail, want)
					}
					if tc.wantField == "" {
						require.Empty(t, response.Validations)
						return
					}
					require.Len(t, response.Validations, 1)
					require.Equal(t, tc.wantField, response.Validations[0].Field)
				})
			}
		})
	}
}
