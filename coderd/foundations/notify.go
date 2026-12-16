package foundations

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/codersdk"
)

// notificationCreatedBy is what the notifications of foundation builds
// name as the one that enqueued them.
const notificationCreatedBy = "foundations"

// notifyTimeout bounds the reads and the enqueues of the notifications of
// one build. They run on a context that the caller's cancel does not end,
// so that the end of a build that is committed is told of when the request
// or the stream that ended it goes away.
const notifyTimeout = 30 * time.Second

// BuildFailure is how the job of an Apply or a Destroy that failed ended,
// as its notification names it.
type BuildFailure string

const (
	// BuildFailed is a job that ended failed, with no cancel requested.
	BuildFailed BuildFailure = "failed"
	// BuildCanceled is a job whose cancel was requested.
	BuildCanceled BuildFailure = "canceled"
)

// JobBuildFailure returns how the job, which ended failed or canceled,
// ended: BuildCanceled when a cancel of it was requested, and BuildFailed
// otherwise.
func JobBuildFailure(job database.ProvisionerJob) BuildFailure {
	if job.CanceledAt.Valid {
		return BuildCanceled
	}
	return BuildFailed
}

// NotifyBuildFailed enqueues the notification
// notifications.TemplateFoundationBuildFailed about an Apply or a Destroy
// whose job ended as failure says, for each of the build's recipients.
// Nothing is enqueued for a Plan.
//
// It is called once for each end that completes the job of a build that a
// provisioner picked up as failed or canceled, after the end committed. An
// end that finds the job completed calls nothing. These are all the ends
// that call it:
//
//   - provisionerdserver, foundationRunEnded: the daemon failed the job, or
//     completed it with a result that is refused or after a cancel request.
//   - provisionerdserver, notifyFoundationHandOverFailed: the pick-up was
//     refused or failed, or the stream failed after the job was claimed.
//   - provisionerdserver, endFoundationRunNotSent: the job could not be
//     sent to the daemon.
//   - coderd, patchFoundationBuildCancel: a forced cancel of a build that a
//     provisioner held.
//
// See notifyBuild for the recipients and for what is done on an error.
func NotifyBuildFailed(ctx context.Context, logger slog.Logger, db database.Store, enqueuer notifications.Enqueuer, foundation database.Foundation, build database.FoundationBuild, failure BuildFailure) {
	notifyBuild(ctx, logger, db, enqueuer, notifications.TemplateFoundationBuildFailed, foundation, build, map[string]string{
		"status": string(failure),
	})
}

// notifyBuild enqueues one message of the template about an Apply or a
// Destroy of the foundation for each of the build's recipients, with the
// labels of every such notification and the given ones. Its targets are the
// foundation and the build. Nothing is enqueued for a Plan.
//
// The recipients are the members of the foundation's organization who are
// its template admins, by the site role template-admin or by the
// organization role organization-template-admin, and the build's initiator
// while a member of the organization. Deleted users are none.
//
// The organization and its members are read, and the messages enqueued, as
// dbauthz.AsFoundationNotifier. A read or an enqueue that fails is logged
// at warn, and nothing is returned.
func notifyBuild(ctx context.Context, logger slog.Logger, db database.Store, enqueuer notifications.Enqueuer, templateID uuid.UUID, foundation database.Foundation, build database.FoundationBuild, labels map[string]string) {
	action, ok := runActionLabel(build.Action)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()
	//nolint:gocritic // The foundation notifier reads the recipients and enqueues their messages.
	ctx = dbauthz.AsFoundationNotifier(ctx, foundation.OrganizationID)
	logger = logger.With(
		slog.F("foundation_id", foundation.ID),
		slog.F("foundation_build_id", build.ID),
		slog.F("notification_template_id", templateID),
	)

	organization, err := db.GetOrganizationByID(ctx, foundation.OrganizationID)
	if err != nil {
		logger.Warn(ctx, "get organization of a foundation build notification", slog.Error(err))
		return
	}
	members, err := db.OrganizationMembers(ctx, database.OrganizationMembersParams{
		OrganizationID: foundation.OrganizationID,
		UserID:         uuid.Nil,
		IncludeSystem:  false,
		GithubUserID:   0,
	})
	if err != nil {
		logger.Warn(ctx, "get recipients of a foundation build notification", slog.Error(err))
		return
	}

	all := map[string]string{
		"foundation":   foundation.Name,
		"organization": organization.Name,
		"action":       action,
		"build_number": strconv.Itoa(int(build.BuildNumber)),
		"initiator":    build.InitiatorByUsername,
	}
	maps.Copy(all, labels)
	for _, member := range members {
		if !isBuildRecipient(member, build) {
			continue
		}
		userID := member.OrganizationMember.UserID
		_, err := enqueuer.Enqueue(ctx, userID, templateID, all, notificationCreatedBy, foundation.ID, build.ID)
		if err != nil {
			logger.Warn(ctx, "enqueue foundation build notification", slog.F("user_id", userID), slog.Error(err))
		}
	}
}

// isBuildRecipient reports whether the member of the build's organization
// is a recipient of the build's notifications: its initiator or a template
// admin of the organization.
func isBuildRecipient(member database.OrganizationMembersRow, build database.FoundationBuild) bool {
	return member.OrganizationMember.UserID == build.InitiatorID ||
		slices.Contains(member.GlobalRoles, codersdk.RoleTemplateAdmin) ||
		slices.Contains(member.OrganizationMember.Roles, codersdk.RoleOrganizationTemplateAdmin)
}

// runActionLabel returns how a notification names the action of an Apply
// or a Destroy. It reports false for any other action.
func runActionLabel(action database.FoundationBuildAction) (string, bool) {
	switch action {
	case database.FoundationBuildActionApply:
		return "Apply", true
	case database.FoundationBuildActionDestroy:
		return "Destroy", true
	default:
		return "", false
	}
}
