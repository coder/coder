package foundations

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
)

// The errors in this file are refusals: a request cannot go ahead because of
// the condition the foundation is in, or because of what the request names.
// The rules of this package return them, and so can a caller that decides a
// refusal from a Summary.

var (
	// ErrPlanBuildNotFound refuses a plan build that does not exist, that
	// the caller cannot read, or that is a build of a deleted foundation.
	ErrPlanBuildNotFound = xerrors.New("plan build not found")
	// ErrNotSucceededPlan refuses a build that is not a Plan of the
	// foundation that succeeded.
	ErrNotSucceededPlan = xerrors.New("build is not a plan of the foundation that succeeded")
	// ErrPlanModeMismatch refuses an Apply of a destroy Plan and a Destroy
	// of a normal Plan.
	ErrPlanModeMismatch = xerrors.New("plan mode does not match the action")
	// ErrPlanFileMissing refuses a Plan whose plan file is no longer stored.
	ErrPlanFileMissing = xerrors.New("plan has no plan file")
	// ErrStateNotStored refuses a Plan, an Apply and a Destroy while the
	// newest Apply or Destroy that finished succeeded and holds no state,
	// and no later build holds state.
	ErrStateNotStored = xerrors.New("state of the newest apply or destroy is not stored")
	// ErrPickUpStateChanged refuses to hand an Apply or a Destroy to a
	// provisioner when the build that holds the current state is not the
	// one its Plan read.
	ErrPickUpStateChanged = xerrors.New("state changed after the plan read it")
	// ErrFoundationDeleted refuses to hand a build of a deleted foundation
	// to a provisioner.
	ErrFoundationDeleted = xerrors.New("foundation is deleted")
	// ErrBuildEnded refuses a cancel of a build whose job is completed.
	ErrBuildEnded = xerrors.New("build has ended")
	// ErrCancelRequested refuses a cancel of a build whose cancel is
	// requested. A forced cancel is not refused with it.
	ErrCancelRequested = xerrors.New("cancel of the build is requested")
	// ErrPlanStale refuses a Plan after the state changed, or an Apply or a
	// Destroy ran, since the Plan started.
	ErrPlanStale = xerrors.New("plan is stale")
	// ErrDestroyPlanNeedsState refuses a destroy Plan of a foundation that has no state.
	ErrDestroyPlanNeedsState = xerrors.New("foundation has no state")
	// ErrNoVersion refuses a Plan that names no version when the foundation
	// has none.
	ErrNoVersion = xerrors.New("foundation has no version")
	// ErrVersionNotOfFoundation refuses a version that is not a version of
	// the foundation.
	ErrVersionNotOfFoundation = xerrors.New("version is not a version of the foundation")
	// ErrVersionNotFound refuses a version that does not exist, that the
	// caller cannot read, or that is a version of a deleted foundation.
	ErrVersionNotFound = xerrors.New("version not found")
	// ErrStatePushNeedsVersion refuses a state push that names no version
	// when the foundation has no state, and so no version to default to.
	ErrStatePushNeedsVersion = xerrors.New("state push names no version and the foundation has no state")
	// ErrDestroyProtected refuses a Destroy, an Apply whose Plan removes
	// every resource, and a delete, while workspaces depend on the
	// foundation and prevent_destroy_with_workspaces is on.
	ErrDestroyProtected = xerrors.New("workspaces depend on the foundation")
	// ErrBuildStateNotFound refuses a read of the state of a build that
	// holds none.
	ErrBuildStateNotFound = xerrors.New("build holds no state")
	// ErrFoundationStateNotFound refuses a read of the current state of a
	// foundation that has none.
	ErrFoundationStateNotFound = xerrors.New("foundation has no state to read")
	// ErrFoundationNotFound refuses a foundation that a request names in
	// its body and that does not exist, is in another organization, or
	// cannot be read by the caller.
	ErrFoundationNotFound = xerrors.New("foundation not found")
	// ErrTemplateFoundationChanged refuses to change the foundation of a
	// template whose foundation changed while the request ran.
	ErrTemplateFoundationChanged = xerrors.New("foundation of the template changed")
	// ErrDeleteNeedsApply refuses an orphan delete, and a delete of a
	// foundation that has state, from a caller who may not apply the
	// foundation.
	ErrDeleteNeedsApply = xerrors.New("delete needs apply")
	// ErrDeleteNeedsAttach refuses a forced delete from a caller who may
	// not attach templates to the foundation.
	ErrDeleteNeedsAttach = xerrors.New("delete needs attach")
	// ErrProtectionChangeNeedsApply refuses a change of
	// prevent_destroy_with_workspaces from a caller who may not apply the
	// foundation.
	ErrProtectionChangeNeedsApply = xerrors.New("change of prevent_destroy_with_workspaces needs apply")
	// ErrStateHoldsResources refuses a delete while the current state holds
	// resources.
	ErrStateHoldsResources = xerrors.New("state holds resources")
	// ErrStateMayBeIncomplete refuses a delete while the current state may
	// lack resources that Terraform created.
	ErrStateMayBeIncomplete = xerrors.New("state may be incomplete")
	// ErrVersionFileNotFound refuses a version that names a file that does
	// not exist or that the caller cannot read.
	ErrVersionFileNotFound = xerrors.New("file of the version does not exist")
)

// BuildInProgressError refuses a request while an Apply or a Destroy of the
// foundation has not finished.
type BuildInProgressError struct {
	Build InProgressBuild
}

func (e BuildInProgressError) Error() string {
	return fmt.Sprintf("%s build %d has not finished", e.Build.Action, e.Build.Number)
}

// StateInvalidError refuses bytes that are not a Terraform state file.
type StateInvalidError struct {
	Reason string
}

func (e StateInvalidError) Error() string {
	return "state is not a terraform state file: " + e.Reason
}

// StateTooLargeError refuses a Terraform state file that is larger than
// MaxStateBytes.
type StateTooLargeError struct {
	// Size is the size of the state file in bytes.
	Size int
}

func (e StateTooLargeError) Error() string {
	return fmt.Sprintf("state is %d bytes, and at most %d are stored", e.Size, MaxStateBytes)
}

// JobTooLargeError refuses a build whose job would not fit in a message to a
// provisioner daemon: the version's files, the state and the plan file hold
// more than MaxJobPayloadBytes together.
type JobTooLargeError struct {
	Payload JobPayload
}

func (e JobTooLargeError) Error() string {
	return fmt.Sprintf("job payload is %d bytes, and at most %d fit", e.Payload.Bytes(), MaxJobPayloadBytes)
}

// StateLineageError refuses a state whose lineage is not that of the state
// before it.
type StateLineageError struct {
	Previous string
	Next     string
}

func (e StateLineageError) Error() string {
	return fmt.Sprintf("state has the lineage %q, the state before it has %q", e.Next, e.Previous)
}

// StateSerialError refuses a state whose serial is lower than that of the
// state before it.
type StateSerialError struct {
	Previous int64
	Next     int64
}

func (e StateSerialError) Error() string {
	return fmt.Sprintf("state has the serial %d, the state before it has %d", e.Next, e.Previous)
}

// OutputInvalidError refuses the outputs of an Apply for one of them that a
// build cannot store.
type OutputInvalidError struct {
	Reason string
}

func (e OutputInvalidError) Error() string {
	return "outputs cannot be stored: " + e.Reason
}

// OutputsTooLargeError refuses the outputs of an Apply that are larger than
// MaxOutputsBytes as a build stores them.
type OutputsTooLargeError struct {
	// Size is the size of the stored outputs in bytes.
	Size int
}

func (e OutputsTooLargeError) Error() string {
	return fmt.Sprintf("outputs are %d bytes, and at most %d are stored", e.Size, MaxOutputsBytes)
}

// StateBuildChangedError refuses a state push that names another build than
// the one that holds the current state.
type StateBuildChangedError struct {
	// Expected is the build the push named. It is not valid when the push
	// named none.
	Expected uuid.NullUUID
	// Current is the build that holds the current state. It is not valid
	// when the foundation has no state.
	Current uuid.NullUUID
}

func (e StateBuildChangedError) Error() string {
	return fmt.Sprintf("current state is on %s, expected %s", describeBuild(e.Current), describeBuild(e.Expected))
}

func describeBuild(id uuid.NullUUID) string {
	if !id.Valid {
		return "no build"
	}
	return "build " + id.UUID.String()
}

// DroppedOutputsError refuses a switch or a detach of a template that takes
// away outputs its foundation publishes.
type DroppedOutputsError struct {
	// Outputs are the names of the outputs, in order.
	Outputs []string
}

func (e DroppedOutputsError) Error() string {
	return "outputs would be dropped: " + strings.Join(e.Outputs, ", ")
}

// TemplatesAttachedError refuses a delete while templates are attached to the
// foundation.
type TemplatesAttachedError struct {
	TemplateIDs []uuid.UUID
}

func (e TemplatesAttachedError) Error() string {
	return fmt.Sprintf("%d templates are attached to the foundation", len(e.TemplateIDs))
}

// NameIsIDError refuses a name of a foundation or of a version that parses
// as an ID. A request names a foundation or a version by its name or its ID,
// so nothing could reach it by that name.
type NameIsIDError struct {
	Name string
}

func (e NameIsIDError) Error() string {
	return fmt.Sprintf("name %q parses as an ID", e.Name)
}

// NameTakenError refuses a name that another foundation of the organization
// has.
type NameTakenError struct {
	Name string
}

func (e NameTakenError) Error() string {
	return fmt.Sprintf("a foundation named %q exists", e.Name)
}

// ReservedTagsError refuses provisioner tags of a foundation that hold the
// scope key or the owner key.
type ReservedTagsError struct {
	// Keys are the keys of that kind that the tags hold, scope first.
	Keys []string
}

func (e ReservedTagsError) Error() string {
	return "provisioner tags hold the keys: " + strings.Join(e.Keys, ", ")
}

// NULCharacterError refuses a display name, a description, an icon or
// provisioner tags of a foundation, or a message of a version, that hold a
// NUL character.
type NULCharacterError struct {
	// Field is the field of the request that holds it.
	Field string
}

func (e NULCharacterError) Error() string {
	return e.Field + " holds a NUL character"
}

// EmptyTagError refuses provisioner tags of a foundation that hold an empty
// key or an empty value.
type EmptyTagError struct {
	// Key is the key of the tag whose value is empty. It is empty when the
	// key is the empty one.
	Key string
}

func (e EmptyTagError) Error() string {
	if e.Key == "" {
		return "provisioner tags hold an empty key"
	}
	return fmt.Sprintf("provisioner tag %q has an empty value", e.Key)
}

// VersionNameTakenError refuses a name that another version of the
// foundation has.
type VersionNameTakenError struct {
	Name string
}

func (e VersionNameTakenError) Error() string {
	return fmt.Sprintf("a version named %q exists", e.Name)
}

// VersionFilesInvalidError refuses a version whose files cannot be read as a
// Terraform module.
type VersionFilesInvalidError struct {
	Reason string
}

func (e VersionFilesInvalidError) Error() string {
	return "files are not a terraform module: " + e.Reason
}

// VersionVariablesError refuses a version whose Terraform module declares
// variables.
type VersionVariablesError struct {
	// Names are the names of the variables, in the order of their
	// declarations.
	Names []string
}

func (e VersionVariablesError) Error() string {
	return "version declares variables: " + strings.Join(e.Names, ", ")
}
