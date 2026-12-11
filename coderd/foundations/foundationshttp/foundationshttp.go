// Package foundationshttp turns the errors of coderd/foundations into HTTP
// responses.
package foundationshttp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
)

// WriteError writes the response for an error of a Foundations request. A
// refusal of coderd/foundations gets its own status and message. Of the
// other errors, one that says the caller is not authorized gets 403,
// sql.ErrNoRows gets 404, and the rest get 500.
func WriteError(ctx context.Context, rw http.ResponseWriter, err error) {
	if status, response, ok := refusal(err); ok {
		httpapi.Write(ctx, rw, status, response)
		return
	}
	if httpapi.IsUnauthorizedError(err) {
		httpapi.Forbidden(rw)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		httpapi.ResourceNotFound(rw)
		return
	}
	httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
		Message: "Internal error.",
		Detail:  err.Error(),
	})
}

// refusal returns the status and the response of a refusal.
func refusal(err error) (int, codersdk.Response, bool) {
	var (
		inProgress        foundations.BuildInProgressError
		stateInvalid      foundations.StateInvalidError
		stateTooLarge     foundations.StateTooLargeError
		jobTooLarge       foundations.JobTooLargeError
		stateLineage      foundations.StateLineageError
		stateSerial       foundations.StateSerialError
		stateBuild        foundations.StateBuildChangedError
		droppedOutputs    foundations.DroppedOutputsError
		templatesAttached foundations.TemplatesAttachedError
		nameIsID          foundations.NameIsIDError
		nameTaken         foundations.NameTakenError
		reservedTags      foundations.ReservedTagsError
		nulCharacter      foundations.NULCharacterError
		emptyTag          foundations.EmptyTagError
		versionNameTaken  foundations.VersionNameTakenError
		filesInvalid      foundations.VersionFilesInvalidError
		versionVariables  foundations.VersionVariablesError
	)
	switch {
	case errors.Is(err, foundations.ErrNotSucceededPlan):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The build is not a Plan of this foundation that succeeded.",
			Validations: []codersdk.ValidationError{{
				Field:  "plan_build_id",
				Detail: "Must be the ID of a Plan of this foundation that succeeded.",
			}},
		}, true
	case errors.Is(err, foundations.ErrPlanBuildNotFound):
		return http.StatusNotFound, codersdk.Response{
			Message: "The Plan does not exist.",
			Validations: []codersdk.ValidationError{{
				Field:  "plan_build_id",
				Detail: "Must be the ID of a Plan of this foundation.",
			}},
		}, true
	case errors.Is(err, foundations.ErrPlanModeMismatch):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The Plan has the wrong plan mode.",
			Detail:  "An Apply runs a normal Plan, and a Destroy runs a destroy Plan.",
			Validations: []codersdk.ValidationError{{
				Field:  "plan_build_id",
				Detail: "Must be a normal Plan for an Apply, and a destroy Plan for a Destroy.",
			}},
		}, true
	case errors.Is(err, foundations.ErrStateNotStored):
		return http.StatusConflict, codersdk.Response{
			Message: "The foundation's state is not stored.",
			Detail:  "The newest Apply or Destroy succeeded and holds no state. Push a state first.",
		}, true
	case errors.Is(err, foundations.ErrDestroyPlanNeedsState):
		return http.StatusConflict, codersdk.Response{
			Message: "The foundation has no state.",
			Detail:  "A destroy Plan plans the removal of what the state holds.",
		}, true
	case errors.Is(err, foundations.ErrNoVersion):
		return http.StatusConflict, codersdk.Response{
			Message: "The foundation has no version.",
			Detail:  "Push a version first.",
		}, true
	case errors.Is(err, foundations.ErrVersionNotOfFoundation):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The version is not a version of this foundation.",
			Validations: []codersdk.ValidationError{{
				Field:  "version_id",
				Detail: "Must be the ID of a version of this foundation.",
			}},
		}, true
	case errors.Is(err, foundations.ErrVersionNotFound):
		return http.StatusNotFound, codersdk.Response{
			Message: "The version does not exist.",
			Validations: []codersdk.ValidationError{{
				Field:  "version_id",
				Detail: "Must be the ID of a version of this foundation.",
			}},
		}, true
	case errors.Is(err, foundations.ErrStatePushNeedsVersion):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The foundation has no state, so the push has to name a version.",
			Validations: []codersdk.ValidationError{{
				Field:  "version_id",
				Detail: "Is required when the foundation has no state.",
			}},
		}, true
	case errors.Is(err, foundations.ErrPlanFileMissing):
		return http.StatusConflict, codersdk.Response{
			Message: "The Plan's plan file is no longer stored.",
			Detail:  "Run a new Plan.",
		}, true
	case errors.Is(err, foundations.ErrPlanStale):
		return http.StatusConflict, codersdk.Response{
			Message: "The Plan is stale.",
			Detail:  "The foundation's state changed, or an Apply or a Destroy ran, after the Plan started. Run a new Plan.",
		}, true
	case errors.Is(err, foundations.ErrBuildEnded):
		return http.StatusConflict, codersdk.Response{
			Message: "The build has ended.",
		}, true
	case errors.Is(err, foundations.ErrCancelRequested):
		return http.StatusConflict, codersdk.Response{
			Message: "A cancel of the build is already requested.",
			Detail:  "The build ends when its provisioner returns. A forced cancel ends it at once.",
		}, true
	case errors.As(err, &inProgress):
		return http.StatusConflict, codersdk.Response{
			Message: "An Apply or a Destroy of this foundation has not finished.",
			Detail:  describeInProgress(inProgress.Build),
		}, true
	case errors.Is(err, foundations.ErrDestroyProtected):
		return http.StatusConflict, codersdk.Response{
			Message: "Workspaces depend on this foundation.",
			Detail:  "prevent_destroy_with_workspaces is on. It refuses a Destroy, an Apply whose Plan removes every resource, and a delete. The foundation's templates give the number of dependent workspaces of each template, and so does the plan_review of a Plan.",
		}, true
	case errors.As(err, &stateInvalid):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The state is not a Terraform state file.",
			Validations: []codersdk.ValidationError{{
				Field:  "state",
				Detail: "Is not a Terraform state file: " + stateInvalid.Reason + ".",
			}},
		}, true
	case errors.As(err, &stateTooLarge):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The state is too large.",
			Validations: []codersdk.ValidationError{{
				Field:  "state",
				Detail: fmt.Sprintf("Is %d bytes, and a state file may hold at most %d.", stateTooLarge.Size, foundations.MaxStateBytes),
			}},
		}, true
	case errors.As(err, &jobTooLarge):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The build is too large for a provisioner.",
			Detail: fmt.Sprintf("The version's files (%d bytes), the state (%d bytes) and the plan file (%d bytes) hold %d bytes together, and a build carries at most %d.",
				jobTooLarge.Payload.VersionFilesBytes, jobTooLarge.Payload.StateBytes, jobTooLarge.Payload.PlanFileBytes, jobTooLarge.Payload.Bytes(), foundations.MaxJobPayloadBytes),
		}, true
	case errors.As(err, &stateLineage):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The state has another lineage than the current state.",
			Detail:  fmt.Sprintf("The current state has the lineage %q, and the pushed state %q. Set force to push it anyway.", stateLineage.Previous, stateLineage.Next),
		}, true
	case errors.As(err, &stateSerial):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The state has a lower serial than the current state.",
			Detail:  fmt.Sprintf("The current state has the serial %d, and the pushed state %d. Set force to push it anyway.", stateSerial.Previous, stateSerial.Next),
		}, true
	case errors.As(err, &stateBuild):
		return http.StatusConflict, codersdk.Response{
			Message: "The current state is not on the expected build.",
			Detail:  fmt.Sprintf("expected_state_build_id names %s, and the current state is on %s.", describeBuild(stateBuild.Expected), describeBuild(stateBuild.Current)),
		}, true
	case errors.As(err, &droppedOutputs):
		return http.StatusConflict, codersdk.Response{
			Message: "The template would lose outputs that its foundation publishes.",
			Detail:  fmt.Sprintf("Outputs: %s. Set force to true to go ahead anyway.", strings.Join(droppedOutputs.Outputs, ", ")),
		}, true
	case errors.As(err, &templatesAttached):
		return http.StatusConflict, codersdk.Response{
			Message: "Templates are attached to this foundation.",
			Detail:  fmt.Sprintf("Templates: %s. Set force to true to delete the foundation and detach them.", joinIDs(templatesAttached.TemplateIDs)),
		}, true
	case errors.Is(err, foundations.ErrBuildStateNotFound):
		return http.StatusNotFound, codersdk.Response{
			Message: "The build holds no state.",
		}, true
	case errors.Is(err, foundations.ErrFoundationStateNotFound):
		return http.StatusNotFound, codersdk.Response{
			Message: "The foundation has no state.",
		}, true
	case errors.Is(err, foundations.ErrFoundationNotFound):
		return http.StatusNotFound, codersdk.Response{
			Message: "The foundation was not found.",
			Detail:  "It is not a foundation of the template's organization that you can read.",
		}, true
	case errors.Is(err, foundations.ErrTemplateFoundationChanged):
		return http.StatusConflict, codersdk.Response{
			Message: "The template's foundation changed while the request ran.",
			Detail:  "Read the template and send the request again.",
		}, true
	case errors.Is(err, foundations.ErrDeleteNeedsApply):
		return http.StatusForbidden, codersdk.Response{
			Message: "Deleting this foundation needs the apply permission.",
			Detail:  "A delete needs apply when the foundation has state, and when orphan is set.",
		}, true
	case errors.Is(err, foundations.ErrDeleteNeedsAttach):
		return http.StatusForbidden, codersdk.Response{
			Message: "Deleting this foundation with force needs the attach permission.",
			Detail:  "A delete needs attach when force is set.",
		}, true
	case errors.Is(err, foundations.ErrProtectionChangeNeedsApply):
		return http.StatusForbidden, codersdk.Response{
			Message: "Changing prevent_destroy_with_workspaces needs the apply permission.",
			Detail:  "Naming the value the setting has does not.",
		}, true
	case errors.Is(err, foundations.ErrStateHoldsResources):
		return http.StatusConflict, codersdk.Response{
			Message: "The foundation's state holds resources.",
			Detail:  "Destroy the foundation first, or set orphan to true to delete it and leave its resources in place.",
		}, true
	case errors.Is(err, foundations.ErrStateMayBeIncomplete):
		return http.StatusConflict, codersdk.Response{
			Message: "The foundation's state may be incomplete.",
			Detail:  "Set orphan to true to delete the foundation and leave its resources in place.",
		}, true
	case errors.As(err, &nameIsID):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The name parses as an ID.",
			Detail:  "A foundation and a version are named by their name or their ID, so a name cannot parse as a UUID.",
			Validations: []codersdk.ValidationError{{
				Field:  "name",
				Detail: "Must not parse as a UUID.",
			}},
		}, true
	case errors.As(err, &nameTaken):
		return http.StatusConflict, codersdk.Response{
			Message: fmt.Sprintf("A foundation named %q already exists in the organization.", nameTaken.Name),
			Validations: []codersdk.ValidationError{{
				Field:  "name",
				Detail: "This value is already in use and should be unique.",
			}},
		}, true
	case errors.As(err, &reservedTags):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The provisioner tags hold a key that a foundation cannot set.",
			Detail:  fmt.Sprintf("The tags hold %s.", joinQuoted(reservedTags.Keys)),
			Validations: []codersdk.ValidationError{{
				Field:  "provisioner_tags",
				Detail: "Must not hold the scope key or the owner key.",
			}},
		}, true
	case errors.As(err, &nulCharacter):
		return http.StatusBadRequest, codersdk.Response{
			Message: fmt.Sprintf("The field %q holds a NUL character.", nulCharacter.Field),
			Validations: []codersdk.ValidationError{{
				Field:  nulCharacter.Field,
				Detail: "Must not hold a NUL character.",
			}},
		}, true
	case errors.As(err, &emptyTag):
		return http.StatusBadRequest, codersdk.Response{
			Message: describeEmptyTag(emptyTag),
			Validations: []codersdk.ValidationError{{
				Field:  "provisioner_tags",
				Detail: "Must not hold an empty key or an empty value.",
			}},
		}, true
	case errors.As(err, &versionNameTaken):
		return http.StatusConflict, codersdk.Response{
			Message: fmt.Sprintf("A version named %q already exists for this foundation.", versionNameTaken.Name),
			Validations: []codersdk.ValidationError{{
				Field:  "name",
				Detail: "This value is already in use and should be unique.",
			}},
		}, true
	case errors.Is(err, foundations.ErrVersionFileNotFound):
		return http.StatusNotFound, codersdk.Response{
			Message: "The file does not exist.",
			Validations: []codersdk.ValidationError{{
				Field:  "file_id",
				Detail: "Must be the ID of an uploaded file.",
			}},
		}, true
	case errors.As(err, &filesInvalid):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The files cannot be read as a Terraform module.",
			Detail:  filesInvalid.Reason,
			Validations: []codersdk.ValidationError{{
				Field:  "file_id",
				Detail: "Must be an archive of a Terraform module.",
			}},
		}, true
	case errors.As(err, &versionVariables):
		return http.StatusBadRequest, codersdk.Response{
			Message: "The version declares variables.",
			Detail:  fmt.Sprintf("A version of a foundation cannot declare variables. It declares: %s.", strings.Join(versionVariables.Names, ", ")),
			Validations: []codersdk.ValidationError{{
				Field:  "file_id",
				Detail: "Must not declare variables.",
			}},
		}, true
	default:
		return 0, codersdk.Response{}, false
	}
}

// PlanBlockedReason returns why a Plan cannot be run, from the refusal that
// Summary.ReviewPlan gave it. It reports false for any other error.
func PlanBlockedReason(err error) (codersdk.FoundationPlanBlockedReason, bool) {
	var (
		inProgress  foundations.BuildInProgressError
		jobTooLarge foundations.JobTooLargeError
	)
	switch {
	case errors.Is(err, foundations.ErrPlanStale), errors.Is(err, foundations.ErrPlanFileMissing), errors.Is(err, foundations.ErrStateNotStored):
		return codersdk.FoundationPlanBlockedReasonStale, true
	case errors.As(err, &inProgress):
		return codersdk.FoundationPlanBlockedReasonBuildInProgress, true
	case errors.As(err, &jobTooLarge):
		return codersdk.FoundationPlanBlockedReasonTooLarge, true
	case errors.Is(err, foundations.ErrDestroyProtected):
		return codersdk.FoundationPlanBlockedReasonDestroyProtection, true
	default:
		return "", false
	}
}

func describeInProgress(build foundations.InProgressBuild) string {
	if !build.PickedUp {
		return fmt.Sprintf("Build %d (%s, %s) is waiting for a provisioner.", build.Number, build.Action, build.ID)
	}
	return fmt.Sprintf("Build %d (%s, %s) is running. Its provisioner was last heard from at %s.",
		build.Number, build.Action, build.ID, build.LastHeartbeatAt.Format(time.RFC3339))
}

func describeBuild(id uuid.NullUUID) string {
	if !id.Valid {
		return "no build"
	}
	return "build " + id.UUID.String()
}

func joinIDs(ids []uuid.UUID) string {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, id.String())
	}
	return strings.Join(names, ", ")
}

func describeEmptyTag(tag foundations.EmptyTagError) string {
	if tag.Key == "" {
		return "A provisioner tag has an empty key."
	}
	return fmt.Sprintf("The provisioner tag %q has an empty value.", tag.Key)
}

// joinQuoted quotes each key and joins them with "and".
func joinQuoted(keys []string) string {
	quoted := make([]string, 0, len(keys))
	for _, key := range keys {
		quoted = append(quoted, fmt.Sprintf("%q", key))
	}
	return strings.Join(quoted, " and ")
}
