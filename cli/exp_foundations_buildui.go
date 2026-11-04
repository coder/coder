package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

// foundationVersionByRef returns the version of the foundation with the
// given name or ID.
func foundationVersionByRef(ctx context.Context, client *codersdk.ExperimentalClient, foundation codersdk.Foundation, ref string) (codersdk.FoundationVersion, error) {
	versions, err := client.FoundationVersions(ctx, foundation.ID)
	if err != nil {
		return codersdk.FoundationVersion{}, xerrors.Errorf("list versions of foundation %q: %w", foundation.Name, err)
	}
	for _, version := range versions {
		if version.Name == ref || version.ID.String() == ref {
			return version, nil
		}
	}
	return codersdk.FoundationVersion{}, xerrors.Errorf("version %q of foundation %q not found", ref, foundation.Name)
}

// foundationBuildByRef returns the build of the foundation with the given
// build number or ID.
func foundationBuildByRef(ctx context.Context, client *codersdk.ExperimentalClient, foundation codersdk.Foundation, ref string) (codersdk.FoundationBuild, error) {
	if id, err := uuid.Parse(ref); err == nil {
		build, err := client.FoundationBuild(ctx, foundation.ID, id)
		if err != nil {
			return codersdk.FoundationBuild{}, xerrors.Errorf("get build %s of foundation %q: %w", id, foundation.Name, err)
		}
		return build, nil
	}
	number, err := strconv.ParseInt(strings.TrimPrefix(ref, "#"), 10, 32)
	if err != nil || number < 1 {
		return codersdk.FoundationBuild{}, xerrors.Errorf("invalid build %q: specify a build number or ID", ref)
	}
	builds, err := client.FoundationBuilds(ctx, foundation.ID, codersdk.Pagination{})
	if err != nil {
		return codersdk.FoundationBuild{}, xerrors.Errorf("list builds of foundation %q: %w", foundation.Name, err)
	}
	for _, build := range builds {
		if int64(build.BuildNumber) == number {
			return build, nil
		}
	}
	return codersdk.FoundationBuild{}, xerrors.Errorf("build #%d of foundation %q not found", number, foundation.Name)
}

// foundationVersionName returns the name of the version a build runs, or its
// ID if the version cannot be read. It is only for display.
func foundationVersionName(ctx context.Context, client *codersdk.ExperimentalClient, build codersdk.FoundationBuild) string {
	version, err := client.FoundationVersion(ctx, build.FoundationID, build.FoundationVersionID)
	if err != nil {
		return build.FoundationVersionID.String()
	}
	return version.Name
}

// foundationBuildDisplay returns the build number of a build, or its ID if
// the build cannot be read. It is only for display.
func foundationBuildDisplay(ctx context.Context, client *codersdk.ExperimentalClient, foundationID, buildID uuid.UUID) string {
	build, err := client.FoundationBuild(ctx, foundationID, buildID)
	if err != nil {
		return buildID.String()
	}
	return fmt.Sprintf("#%d", build.BuildNumber)
}

// watchFoundationBuild streams the logs of a foundation build until its job
// finishes, and cancels the build when the user interrupts. It returns the
// latest build, and an error unless the job succeeded.
func watchFoundationBuild(inv *serpent.Invocation, client *codersdk.ExperimentalClient, build codersdk.FoundationBuild) (codersdk.FoundationBuild, error) {
	ctx := inv.Context()
	// A Destroy queued by deleting the foundation deletes the foundation and
	// its builds in the transaction that completes the job, so a build that
	// can no longer be read has succeeded.
	deletedWithFoundation := func(err error) bool {
		var sdkErr *codersdk.Error
		return build.DeleteOnSuccess && errors.As(err, &sdkErr) && sdkErr.StatusCode() == http.StatusNotFound
	}
	var (
		mu      sync.Mutex
		lastJob = build.Job
		deleted bool
	)
	jobErr := cliui.ProvisionerJob(ctx, inv.Stdout, cliui.ProvisionerJobOptions{
		Fetch: func() (codersdk.ProvisionerJob, error) {
			latest, err := client.FoundationBuild(ctx, build.FoundationID, build.ID)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				lastJob = latest.Job
			case deletedWithFoundation(err):
				deleted = true
				lastJob = succeededFoundationJob(lastJob)
			default:
				return codersdk.ProvisionerJob{}, err
			}
			return lastJob, nil
		},
		Cancel: func() error {
			return client.CancelFoundationBuild(ctx, build.FoundationID, build.ID)
		},
		Logs: func() (<-chan codersdk.ProvisionerJobLog, io.Closer, error) {
			logs, closer, err := client.FoundationBuildLogsAfter(ctx, build.FoundationID, build.ID, 0)
			if deletedWithFoundation(err) {
				// The Destroy finished before streaming began.
				closed := make(chan codersdk.ProvisionerJobLog)
				close(closed)
				return closed, io.NopCloser(strings.NewReader("")), nil
			}
			return logs, closer, err
		},
	})
	mu.Lock()
	gone := deleted
	mu.Unlock()
	if gone {
		return build, jobErr
	}

	latest, err := client.FoundationBuild(ctx, build.FoundationID, build.ID)
	switch {
	case jobErr != nil:
		if err != nil {
			return build, jobErr
		}
		return latest, jobErr
	case deletedWithFoundation(err):
		return build, nil
	case err != nil:
		return build, xerrors.Errorf("get build #%d: %w", build.BuildNumber, err)
	default:
		return latest, nil
	}
}

// succeededFoundationJob marks the last known job of a build as succeeded,
// for a Destroy whose success deleted the build along with its foundation.
func succeededFoundationJob(job codersdk.ProvisionerJob) codersdk.ProvisionerJob {
	now := time.Now()
	if job.StartedAt == nil {
		job.StartedAt = &now
	}
	if job.CompletedAt == nil {
		job.CompletedAt = &now
	}
	job.Status = codersdk.ProvisionerJobSucceeded
	job.QueuePosition = 0
	return job
}

// writeFoundationBuildFailure explains what a failed Apply or Destroy left
// behind: what happened to the Terraform state, and the foundation's status.
func writeFoundationBuildFailure(inv *serpent.Invocation, client *codersdk.ExperimentalClient, orgContext *OrganizationContext, organization codersdk.Organization, foundation codersdk.Foundation, build codersdk.FoundationBuild) {
	w := inv.Stdout
	_, _ = fmt.Fprintln(w)
	if build.StateDisposition != nil {
		_, _ = fmt.Fprintf(w, "State disposition: %s. %s\n", *build.StateDisposition, foundationDispositionDescription(*build.StateDisposition))
	}
	current, err := client.Foundation(inv.Context(), foundation.ID)
	if err != nil {
		// The returned error reports the build's outcome, so the status is
		// left out rather than masking it.
		return
	}
	_, _ = fmt.Fprintf(w, "Foundation status: %s\n", current.Status)
	switch {
	case current.Status == codersdk.FoundationStatusNeedsReconciliation:
		_, _ = fmt.Fprintf(w, "Apply and Destroy are blocked until the foundation is reconciled. Inspect the infrastructure, then run %s.\n",
			foundationCommand(orgContext, organization, "reconcile", current.Name))
	case build.Action == codersdk.FoundationBuildActionApply:
		_, _ = fmt.Fprintln(w, "The foundation keeps its previous outputs, so workspaces keep starting with them.")
	}
}

func foundationDispositionDescription(disposition codersdk.FoundationStateDisposition) string {
	switch disposition {
	case codersdk.FoundationStateDispositionUnchanged:
		return "Terraform did not start changing infrastructure, so the foundation's state is unchanged."
	case codersdk.FoundationStateDispositionCheckpoint:
		return "Terraform exited normally, and the state it left became the foundation's state."
	case codersdk.FoundationStateDispositionUnknown:
		return "Terraform did not exit normally, or its state could not be verified, so Coder cannot tell what Terraform changed. The last authoritative state was kept."
	default:
		return ""
	}
}

// Resource change actions, derived from the Terraform plan actions of a
// change.
const (
	foundationChangeCreate  = "create"
	foundationChangeUpdate  = "update"
	foundationChangeReplace = "replace"
	foundationChangeDelete  = "delete"
	foundationChangeImport  = "import"
)

// foundationResourceAction names what a planned resource change does.
func foundationResourceAction(actions []string) string {
	creates, deletes := slices.Contains(actions, "create"), slices.Contains(actions, "delete")
	switch {
	case creates && deletes:
		return foundationChangeReplace
	case deletes:
		return foundationChangeDelete
	case creates:
		return foundationChangeCreate
	case slices.Contains(actions, "update"):
		return foundationChangeUpdate
	case slices.Equal(actions, []string{"no-op"}):
		// Plan summaries keep no-op changes only when they import a
		// resource.
		return foundationChangeImport
	default:
		return strings.Join(actions, ", ")
	}
}

// foundationChangeSymbol returns the marker Terraform prints for a change.
func foundationChangeSymbol(actions []string) string {
	switch {
	case slices.Equal(actions, []string{"delete", "create"}):
		return "-/+"
	case slices.Equal(actions, []string{"create", "delete"}):
		return "+/-"
	case slices.Contains(actions, "delete"):
		return "-"
	case slices.Contains(actions, "create"):
		return "+"
	case slices.Contains(actions, "update"):
		return "~"
	default:
		return "*"
	}
}

// foundationChangeGroup is the resource changes of a Plan that share an
// action.
type foundationChangeGroup struct {
	action  string
	changes []codersdk.FoundationResourceChange
}

// groupFoundationResourceChanges groups resource changes by action, in the
// order create, update, replace, delete, then any other action.
func groupFoundationResourceChanges(changes []codersdk.FoundationResourceChange) []foundationChangeGroup {
	order := []string{foundationChangeCreate, foundationChangeUpdate, foundationChangeReplace, foundationChangeDelete}
	byAction := map[string][]codersdk.FoundationResourceChange{}
	for _, change := range changes {
		action := foundationResourceAction(change.Actions)
		if !slices.Contains(order, action) {
			order = append(order, action)
		}
		byAction[action] = append(byAction[action], change)
	}
	groups := make([]foundationChangeGroup, 0, len(byAction))
	for _, action := range order {
		if len(byAction[action]) > 0 {
			groups = append(groups, foundationChangeGroup{action: action, changes: byAction[action]})
		}
	}
	return groups
}

// foundationChangeCounts summarizes resource change groups, for example "1
// to create, 2 to delete".
func foundationChangeCounts(groups []foundationChangeGroup) string {
	if len(groups) == 0 {
		return "no changes"
	}
	counts := make([]string, 0, len(groups))
	for _, group := range groups {
		counts = append(counts, fmt.Sprintf("%d to %s", len(group.changes), group.action))
	}
	return strings.Join(counts, ", ")
}

// writeFoundationPlanSummary prints a Plan's resource changes grouped by
// action, its output changes, and the outputs that stay unknown until the
// Apply.
func writeFoundationPlanSummary(w io.Writer, summary codersdk.FoundationPlanSummary) {
	groups := groupFoundationResourceChanges(summary.ResourceChanges)
	_, _ = fmt.Fprintf(w, "Resources: %s.\n", foundationChangeCounts(groups))
	for _, group := range groups {
		_, _ = fmt.Fprintf(w, "  %s:\n", group.action)
		for _, change := range group.changes {
			_, _ = fmt.Fprintf(w, "    %-3s %s\n", foundationChangeSymbol(change.Actions), change.Address)
		}
	}
	_, _ = fmt.Fprintln(w)
	writeFoundationOutputChanges(w, summary.OutputChanges)

	var unknown []string
	for _, change := range summary.OutputChanges {
		if change.AfterUnknown {
			unknown = append(unknown, change.Name)
		}
	}
	if len(unknown) > 0 {
		_, _ = fmt.Fprintln(w, "\nOutputs known only after the Apply:")
		for _, name := range unknown {
			_, _ = fmt.Fprintf(w, "  %s\n", name)
		}
	}
}

// writeFoundationOutputChanges lists the root outputs a Plan changes, and
// counts the unchanged ones.
func writeFoundationOutputChanges(w io.Writer, changes []codersdk.FoundationOutputChange) {
	var changed []codersdk.FoundationOutputChange
	for _, change := range changes {
		if len(change.Actions) > 0 && !slices.Equal(change.Actions, []string{"no-op"}) {
			changed = append(changed, change)
		}
	}
	unchanged := len(changes) - len(changed)
	if len(changed) == 0 {
		_, _ = fmt.Fprintf(w, "Outputs: no changes, %d unchanged.\n", unchanged)
		return
	}
	_, _ = fmt.Fprintf(w, "Outputs: %d changed, %d unchanged.\n", len(changed), unchanged)
	for _, change := range changed {
		var notes []string
		notes = append(notes, foundationResourceAction(change.Actions))
		if change.Sensitive {
			notes = append(notes, "sensitive")
		}
		if change.AfterUnknown {
			notes = append(notes, "known after apply")
		}
		_, _ = fmt.Fprintf(w, "  %-3s %s (%s)\n", foundationChangeSymbol(change.Actions), change.Name, strings.Join(notes, ", "))
	}
}

// foundationApplyImpact is what an operator reviews before confirming an
// Apply.
type foundationApplyImpact struct {
	impact codersdk.FoundationImpact
	// plan is the reviewed Plan the Apply is held to. Nil when there is none,
	// in which case the changes are unknown.
	plan             *codersdk.FoundationBuild
	allowDestructive bool
	// planCommand is the command that plans the version being applied.
	planCommand string
}

// writeFoundationApplyImpact prints the workspaces that depend on the
// foundation, the templates the Apply stops covering, the destructive and
// output changes of the reviewed Plan, and the template versions that may
// read changed outputs.
func writeFoundationApplyImpact(inv *serpent.Invocation, client *codersdk.Client, a foundationApplyImpact) {
	w := inv.Stdout
	_, _ = fmt.Fprintln(w, "Workspaces that depend on the foundation:")
	writeFoundationDependents(w, a.impact.Templates)

	var losing []string
	for _, template := range a.impact.Templates {
		if template.InLastApply && !template.Associated {
			losing = append(losing, fmt.Sprintf("%s (%s)", template.TemplateName, foundationWorkspaceCounts(template)))
		}
	}
	if len(losing) > 0 {
		_, _ = fmt.Fprintln(w)
		cliui.Warn(w, "These templates lose coverage: they were detached since the last Apply, "+
			"and the foundation's resources stop covering their workspaces.", losing...)
	}

	_, _ = fmt.Fprintln(w)
	if a.plan == nil || a.plan.PlanSummary == nil {
		_, _ = fmt.Fprintf(w, "Changes are unknown: no Plan of this version ran against the current state and attached templates. Review them first with %s.\n", a.planCommand)
		if foundationDependentCount(a.impact.Templates) > 0 && !a.allowDestructive {
			_, _ = fmt.Fprintln(w, "Without a Plan, the Apply stops before changing anything if it would delete or replace resources "+
				"while workspaces depend on the foundation. Pass --allow-destructive to allow that.")
		}
	} else {
		summary := *a.plan.PlanSummary
		groups := groupFoundationResourceChanges(summary.ResourceChanges)
		_, _ = fmt.Fprintf(w, "Changes from Plan build #%d, which the Apply must match:\n", a.plan.BuildNumber)
		_, _ = fmt.Fprintf(w, "Resources: %s.\n", foundationChangeCounts(groups))
		var destructive []string
		for _, group := range groups {
			if group.action != foundationChangeReplace && group.action != foundationChangeDelete {
				continue
			}
			for _, change := range group.changes {
				destructive = append(destructive, fmt.Sprintf("%s %s (%s)", foundationChangeSymbol(change.Actions), change.Address, group.action))
			}
		}
		if len(destructive) > 0 {
			cliui.Warn(w, "The Apply deletes or replaces these resources:", destructive...)
		}
		writeFoundationOutputChanges(w, summary.OutputChanges)
	}

	writeFoundationReferences(inv.Context(), w, client, a.impact)
	_, _ = fmt.Fprintln(w)
}

// writeFoundationReferences lists the template versions in use that read
// outputs the Apply changes, and warns about the versions whose reads could
// not be resolved.
func writeFoundationReferences(ctx context.Context, w io.Writer, client *codersdk.Client, impact codersdk.FoundationImpact) {
	if len(impact.References) == 0 {
		return
	}
	templateNames := make(map[uuid.UUID]string, len(impact.Templates))
	for _, template := range impact.Templates {
		templateNames[template.TemplateID] = template.TemplateName
	}
	label := func(ref codersdk.FoundationOutputReference) string {
		templateName, ok := templateNames[ref.TemplateID]
		if !ok {
			templateName = ref.TemplateID.String()
			if template, err := client.Template(ctx, ref.TemplateID); err == nil {
				templateName = template.Name
				templateNames[ref.TemplateID] = templateName
			}
		}
		versionName := ref.TemplateVersionID.String()
		if version, err := client.TemplateVersion(ctx, ref.TemplateVersionID); err == nil {
			versionName = version.Name
		}
		return fmt.Sprintf("template %s, version %s", templateName, versionName)
	}

	var resolved, unresolved []string
	for _, ref := range impact.References {
		if ref.Resolved {
			resolved = append(resolved, fmt.Sprintf("%s: %s", label(ref), strings.Join(ref.OutputNames, ", ")))
		} else {
			unresolved = append(unresolved, label(ref))
		}
	}
	if len(resolved) > 0 {
		_, _ = fmt.Fprintln(w, "\nTemplate versions in use that read changed outputs:")
		for _, line := range resolved {
			_, _ = fmt.Fprintf(w, "  %s\n", line)
		}
	}
	if len(unresolved) > 0 {
		_, _ = fmt.Fprintln(w)
		cliui.Warn(w, "Coder could not tell which outputs these template versions in use read, for example "+
			"because they read them through modules. They may read changed outputs:", unresolved...)
	}
}

type foundationDependentRow struct {
	Template string `table:"template,nosort"`
	Attached bool   `table:"attached"`
	Running  int64  `table:"running"`
	Stopped  int64  `table:"stopped"`
	Other    int64  `table:"other"`
}

// writeFoundationDependents prints the foundation's dependent workspaces per
// template.
func writeFoundationDependents(w io.Writer, templates []codersdk.FoundationImpactTemplate) {
	rows := make([]foundationDependentRow, 0, len(templates))
	for _, template := range templates {
		if template.Running+template.Stopped+template.Other == 0 {
			continue
		}
		rows = append(rows, foundationDependentRow{
			Template: template.TemplateName,
			Attached: template.Associated,
			Running:  template.Running,
			Stopped:  template.Stopped,
			Other:    template.Other,
		})
	}
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(w, "  None.")
		return
	}
	out, err := cliui.DisplayTable(rows, "", nil)
	if err != nil {
		// The rows are a fixed struct, so this only fails on a programming
		// error. Fall back to plain lines rather than hiding dependents.
		for _, template := range templates {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", template.TemplateName, foundationWorkspaceCounts(template))
		}
		return
	}
	_, _ = fmt.Fprintln(w, out)
}

func foundationWorkspaceCounts(template codersdk.FoundationImpactTemplate) string {
	return fmt.Sprintf("%d running, %d stopped, %d other workspaces", template.Running, template.Stopped, template.Other)
}

// foundationDependentCount counts the workspaces that depend on a
// foundation.
func foundationDependentCount(templates []codersdk.FoundationImpactTemplate) int64 {
	var count int64
	for _, template := range templates {
		count += template.Running + template.Stopped + template.Other
	}
	return count
}

type foundationBuildRow struct {
	Build       int32                         `table:"build,nosort"`
	Action      string                        `table:"action"`
	Status      codersdk.ProvisionerJobStatus `table:"status"`
	Disposition string                        `table:"disposition"`
	Version     string                        `table:"version"`
	Initiator   string                        `table:"initiator"`
	CreatedAt   time.Time                     `table:"created at"`
	ID          uuid.UUID                     `table:"id"`
}

func foundationBuildRows(builds []codersdk.FoundationBuild, versionNames map[uuid.UUID]string) []foundationBuildRow {
	rows := make([]foundationBuildRow, 0, len(builds))
	for _, build := range builds {
		action := string(build.Action)
		if build.DeleteOnSuccess {
			action += " (delete)"
		}
		disposition := ""
		if build.StateDisposition != nil {
			disposition = string(*build.StateDisposition)
		}
		version, ok := versionNames[build.FoundationVersionID]
		if !ok {
			version = build.FoundationVersionID.String()
		}
		rows = append(rows, foundationBuildRow{
			Build:       build.BuildNumber,
			Action:      action,
			Status:      build.Job.Status,
			Disposition: disposition,
			Version:     version,
			Initiator:   build.Initiator.Username,
			CreatedAt:   build.CreatedAt,
			ID:          build.ID,
		})
	}
	return rows
}
