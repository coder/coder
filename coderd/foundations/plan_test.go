package foundations_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

func TestSummary_ReviewPlan(t *testing.T) {
	t.Parallel()

	var (
		foundationID = uuid.UUID{1}
		stateBuildID = nullUUID(uuid.UUID{2})
		planID       = uuid.UUID{3}
		jobID        = uuid.UUID{4}
		// The Plan is build 5. Its job started at minute 10.
		planStartedAt = minute(10)
	)

	// With nothing changed, the foundation's state is on build 4, an Apply
	// that finished before the Plan started.
	type inputs struct {
		foundation database.Foundation
		summary    foundations.Summary
		plan       database.FoundationBuild
		job        database.ProvisionerJob
		payload    foundations.JobPayload
		dependents []database.GetFoundationDependentWorkspaceCountsByTemplateRow
	}
	base := func() inputs {
		return inputs{
			foundation: database.Foundation{ID: foundationID, PreventDestroyWithWorkspaces: true},
			summary: foundations.Summary{
				FoundationID:     foundationID,
				StateBuildID:     stateBuildID,
				StateBuildNumber: 4,
				Finished: &foundations.FinishedBuild{
					ID:          stateBuildID.UUID,
					Number:      4,
					Action:      actionApply,
					JobStatus:   database.ProvisionerJobStatusSucceeded,
					CompletedAt: minute(5).Time,
					HasState:    true,
				},
			},
			plan: database.FoundationBuild{
				ID:                planID,
				FoundationID:      foundationID,
				BuildNumber:       5,
				Action:            actionPlan,
				PlanMode:          planModeNormal,
				JobID:             jobID,
				InputStateBuildID: stateBuildID,
				HasPlanFile:       true,
			},
			job: database.ProvisionerJob{
				ID:          jobID,
				StartedAt:   planStartedAt,
				CompletedAt: minute(11),
				JobStatus:   database.ProvisionerJobStatusSucceeded,
			},
			payload: foundations.JobPayload{VersionFilesBytes: 1024, StateBytes: 1024, PlanFileBytes: 1024},
		}
	}
	tooLarge := foundations.JobPayload{VersionFilesBytes: 1024, StateBytes: foundations.MaxJobPayloadBytes, PlanFileBytes: 1024}
	inProgress := foundations.InProgressBuild{ID: uuid.UUID{6}, Number: 6, Action: actionApply}
	// One template is attached and has no workspace. The other has one.
	attachedOnly := database.GetFoundationDependentWorkspaceCountsByTemplateRow{TemplateID: uuid.UUID{7}, Attached: true}
	withWorkspace := database.GetFoundationDependentWorkspaceCountsByTemplateRow{TemplateID: uuid.UUID{8}, DependentWorkspaces: 1, StoppedWorkspaces: 1}
	dependents := []database.GetFoundationDependentWorkspaceCountsByTemplateRow{attachedOnly, withWorkspace}
	// The summary of a Plan that removes each resource it lists, and of one
	// that leaves one as it is.
	removesEveryResource := planSummary(t, []string{"delete"}, []string{"delete"})
	keepsAResource := planSummary(t, []string{"delete"}, []string{"no-op"})

	for _, tc := range []struct {
		name   string
		change func(in *inputs)
		// want is the refusal. nil means the Plan can be run.
		want error
		// wantError is set when the answer is an error that is no refusal.
		wantError bool
	}{
		{
			name:   "CanBeRun",
			change: func(*inputs) {},
		},
		{
			name: "CanBeRunWithNoState",
			change: func(in *inputs) {
				in.summary.StateBuildID, in.summary.StateBuildNumber, in.summary.Finished = uuid.NullUUID{}, 0, nil
				in.plan.InputStateBuildID = uuid.NullUUID{}
			},
		},
		{
			name:   "PlanOfAnotherFoundation",
			change: func(in *inputs) { in.plan.FoundationID = uuid.UUID{9} },
			want:   foundations.ErrNotSucceededPlan,
		},
		{
			name:   "NotAPlan",
			change: func(in *inputs) { in.plan.Action = actionApply },
			want:   foundations.ErrNotSucceededPlan,
		},
		{
			name:   "PlanFailed",
			change: func(in *inputs) { in.job.JobStatus = database.ProvisionerJobStatusFailed },
			want:   foundations.ErrNotSucceededPlan,
		},
		{
			name:   "PlanRunning",
			change: func(in *inputs) { in.job.JobStatus = database.ProvisionerJobStatusRunning },
			want:   foundations.ErrNotSucceededPlan,
		},
		{
			name:   "PlanWithNoMode",
			change: func(in *inputs) { in.plan.PlanMode = database.NullFoundationPlanMode{} },
			want:   foundations.ErrPlanModeMismatch,
		},
		{
			name:      "JobOfAnotherBuild",
			change:    func(in *inputs) { in.job.ID = uuid.UUID{9} },
			wantError: true,
		},
		{
			name:   "PlanFileMissing",
			change: func(in *inputs) { in.plan.HasPlanFile = false },
			want:   foundations.ErrPlanFileMissing,
		},
		{
			// A missing plan file is reported before a build in progress.
			name: "PlanFileMissingAndBuildInProgress",
			change: func(in *inputs) {
				in.plan.HasPlanFile = false
				in.summary.InProgress = &inProgress
			},
			want: foundations.ErrPlanFileMissing,
		},
		{
			name:   "BuildInProgress",
			change: func(in *inputs) { in.summary.InProgress = &inProgress },
			want:   foundations.BuildInProgressError{Build: inProgress},
		},
		{
			// A build in progress is reported before a stale Plan.
			name: "BuildInProgressAndStale",
			change: func(in *inputs) {
				in.summary.InProgress = &inProgress
				in.summary.StateBuildID = nullUUID(uuid.UUID{7})
			},
			want: foundations.BuildInProgressError{Build: inProgress},
		},
		{
			name:   "StateOnAnotherBuild",
			change: func(in *inputs) { in.summary.StateBuildID, in.summary.StateBuildNumber = nullUUID(uuid.UUID{7}), 7 },
			want:   foundations.ErrPlanStale,
		},
		{
			name:   "StateAppeared",
			change: func(in *inputs) { in.plan.InputStateBuildID = uuid.NullUUID{} },
			want:   foundations.ErrPlanStale,
		},
		{
			name:   "StateGone",
			change: func(in *inputs) { in.summary.StateBuildID, in.summary.StateBuildNumber = uuid.NullUUID{}, 0 },
			want:   foundations.ErrPlanStale,
		},
		{
			// A later Apply that failed and saved no state leaves the
			// state build as it was.
			name: "LaterApplyFinished",
			change: func(in *inputs) {
				in.summary.Finished = &foundations.FinishedBuild{
					Number:      6,
					Action:      actionApply,
					JobStatus:   database.ProvisionerJobStatusFailed,
					CompletedAt: minute(20).Time,
				}
			},
			want: foundations.ErrPlanStale,
		},
		{
			// The Plan waited for a provisioner while a later Apply ran,
			// and then read that Apply's state.
			name: "LaterApplyFinishedBeforePlanStarted",
			change: func(in *inputs) {
				in.summary.Finished = &foundations.FinishedBuild{
					ID:          uuid.UUID{6},
					Number:      6,
					Action:      actionApply,
					JobStatus:   database.ProvisionerJobStatusSucceeded,
					CompletedAt: planStartedAt.Time.Add(-time.Minute),
					HasState:    true,
				}
				in.summary.StateBuildID, in.summary.StateBuildNumber = nullUUID(uuid.UUID{6}), 6
				in.plan.InputStateBuildID = nullUUID(uuid.UUID{6})
			},
			want: foundations.ErrPlanStale,
		},
		{
			name:   "EarlierApplyFinishedAfterPlanStarted",
			change: func(in *inputs) { in.summary.Finished.CompletedAt = planStartedAt.Time.Add(time.Second) },
			want:   foundations.ErrPlanStale,
		},
		{
			name:   "EarlierApplyFinishedWhenPlanStarted",
			change: func(in *inputs) { in.summary.Finished.CompletedAt = planStartedAt.Time },
			want:   foundations.ErrPlanStale,
		},
		{
			name:   "EarlierApplyFinishedBeforePlanStarted",
			change: func(in *inputs) { in.summary.Finished.CompletedAt = planStartedAt.Time.Add(-time.Second) },
		},
		{
			// The Plan stores no summary.
			name:   "NormalPlanWithDependents",
			change: func(in *inputs) { in.dependents = dependents },
		},
		{
			name: "NormalPlanThatRemovesEveryResourceWithDependents",
			change: func(in *inputs) {
				in.plan.PlanSummary = removesEveryResource
				in.dependents = dependents
			},
			want: foundations.ErrDestroyProtected,
		},
		{
			name:   "NormalPlanThatRemovesEveryResource",
			change: func(in *inputs) { in.plan.PlanSummary = removesEveryResource },
		},
		{
			name: "NormalPlanThatRemovesEveryResourceWithAnAttachedTemplateThatHasNoWorkspace",
			change: func(in *inputs) {
				in.plan.PlanSummary = removesEveryResource
				in.dependents = []database.GetFoundationDependentWorkspaceCountsByTemplateRow{attachedOnly}
			},
		},
		{
			name: "NormalPlanThatRemovesEveryResourceWithDependentsAndNoProtection",
			change: func(in *inputs) {
				in.plan.PlanSummary = removesEveryResource
				in.dependents = dependents
				in.foundation.PreventDestroyWithWorkspaces = false
			},
		},
		{
			name: "NormalPlanThatKeepsAResourceWithDependents",
			change: func(in *inputs) {
				in.plan.PlanSummary = keepsAResource
				in.dependents = dependents
			},
		},
		{
			// A stale Plan is reported before destroy protection.
			name: "NormalPlanThatRemovesEveryResourceStaleWithDependents",
			change: func(in *inputs) {
				in.plan.PlanSummary = removesEveryResource
				in.dependents = dependents
				in.plan.InputStateBuildID = uuid.NullUUID{}
			},
			want: foundations.ErrPlanStale,
		},
		{
			name: "NormalPlanWithASummaryThatCannotBeRead",
			change: func(in *inputs) {
				in.plan.PlanSummary = pqtype.NullRawMessage{RawMessage: []byte(`[]`), Valid: true}
				in.dependents = dependents
			},
			wantError: true,
		},
		{
			name:   "DestroyPlan",
			change: func(in *inputs) { in.plan.PlanMode = planModeDestroy },
		},
		{
			name: "DestroyPlanWithDependents",
			change: func(in *inputs) {
				in.plan.PlanMode = planModeDestroy
				in.dependents = dependents
			},
			want: foundations.ErrDestroyProtected,
		},
		{
			name: "DestroyPlanWithAnAttachedTemplateThatHasNoWorkspace",
			change: func(in *inputs) {
				in.plan.PlanMode = planModeDestroy
				in.dependents = []database.GetFoundationDependentWorkspaceCountsByTemplateRow{attachedOnly}
			},
		},
		{
			name: "DestroyPlanWithDependentsAndNoProtection",
			change: func(in *inputs) {
				in.plan.PlanMode = planModeDestroy
				in.dependents = dependents
				in.foundation.PreventDestroyWithWorkspaces = false
			},
		},
		{
			// A stale Plan is reported before destroy protection.
			name: "DestroyPlanStaleWithDependents",
			change: func(in *inputs) {
				in.plan.PlanMode = planModeDestroy
				in.dependents = dependents
				in.plan.InputStateBuildID = uuid.NullUUID{}
			},
			want: foundations.ErrPlanStale,
		},
		{
			name:   "TooLarge",
			change: func(in *inputs) { in.payload = tooLarge },
			want:   foundations.JobTooLargeError{Payload: tooLarge},
		},
		{
			// A stale Plan needs a new Plan, whatever its size.
			name: "StaleAndTooLarge",
			change: func(in *inputs) {
				in.payload = tooLarge
				in.plan.InputStateBuildID = uuid.NullUUID{}
			},
			want: foundations.ErrPlanStale,
		},
		{
			name: "DestroyPlanTooLargeWithDependents",
			change: func(in *inputs) {
				in.payload = tooLarge
				in.plan.PlanMode = planModeDestroy
				in.dependents = dependents
			},
			want: foundations.JobTooLargeError{Payload: tooLarge},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			in := base()
			tc.change(&in)
			err := in.summary.ReviewPlan(in.foundation, in.plan, in.job, in.payload, in.dependents)
			switch {
			case tc.wantError:
				require.Error(t, err)
				require.NotErrorIs(t, err, foundations.ErrNotSucceededPlan)
				require.NotErrorIs(t, err, foundations.ErrPlanStale)
			case tc.want == nil:
				require.NoError(t, err)
			default:
				require.Equal(t, tc.want, err)
			}
		})
	}
}

func TestParsePlanSummary(t *testing.T) {
	t.Parallel()

	// A field that is false or empty may be left out.
	summary, err := foundations.ParsePlanSummary([]byte(`{
		"resource_changes": [{"address": "null_resource.a", "actions": ["delete", "create"]}],
		"output_changes": [{"name": "token", "actions": ["update"], "sensitive": true}, {"name": "vpc_id", "after_unknown": true}]
	}`))
	require.NoError(t, err)
	require.Equal(t, foundations.PlanSummary{
		ResourceChanges: []foundations.PlanResourceChange{{Address: "null_resource.a", Actions: []string{"delete", "create"}}},
		OutputChanges: []foundations.PlanOutputChange{
			{Name: "token", Actions: []string{"update"}, Sensitive: true},
			{Name: "vpc_id", AfterUnknown: true},
		},
	}, summary)

	summary, err = foundations.ParsePlanSummary([]byte(`{}`))
	require.NoError(t, err)
	require.Equal(t, foundations.PlanSummary{}, summary)

	_, err = foundations.ParsePlanSummary([]byte(`["null_resource.a"]`))
	require.Error(t, err)
}

func TestPlanSummary_RemovesEveryResource(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// actions are the actions of each resource that the Plan lists.
		actions [][]string
		want    bool
	}{
		{name: "NoResource", actions: nil, want: false},
		{name: "OneDeleted", actions: [][]string{{"delete"}}, want: true},
		{name: "AllDeleted", actions: [][]string{{"delete"}, {"delete"}, {"delete"}}, want: true},
		{name: "OneLeftAsItIs", actions: [][]string{{"delete"}, {"no-op"}}, want: false},
		{name: "OneCreated", actions: [][]string{{"delete"}, {"create"}}, want: false},
		{name: "OneUpdated", actions: [][]string{{"update"}, {"delete"}}, want: false},
		{name: "OneReplaced", actions: [][]string{{"delete"}, {"delete", "create"}}, want: false},
		{name: "OneReplacedCreateFirst", actions: [][]string{{"delete"}, {"create", "delete"}}, want: false},
		{name: "OneForgotten", actions: [][]string{{"delete"}, {"forget"}}, want: false},
		{name: "OneWithNoAction", actions: [][]string{{"delete"}, {}}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			summary, err := foundations.ParsePlanSummary(planSummary(t, tc.actions...).RawMessage)
			require.NoError(t, err)
			require.Equal(t, tc.want, summary.RemovesEveryResource())
		})
	}
}

func TestPlanSummaryFromProto(t *testing.T) {
	t.Parallel()

	summary := foundations.PlanSummaryFromProto(&sdkproto.FoundationPlanSummary{
		ResourceChanges: []*sdkproto.FoundationPlanSummary_ResourceChange{
			{Address: "null_resource.a", Actions: []string{"delete", "create"}},
			{Address: "null_resource.b"},
		},
		OutputChanges: []*sdkproto.FoundationPlanSummary_OutputChange{
			{Name: "token", Actions: []string{"update"}, Sensitive: true},
			{Name: "vpc_id", Actions: []string{"create"}, AfterUnknown: true},
		},
	})
	want := foundations.PlanSummary{
		ResourceChanges: []foundations.PlanResourceChange{
			{Address: "null_resource.a", Actions: []string{"delete", "create"}},
			{Address: "null_resource.b", Actions: []string{}},
		},
		OutputChanges: []foundations.PlanOutputChange{
			{Name: "token", Actions: []string{"update"}, Sensitive: true},
			{Name: "vpc_id", Actions: []string{"create"}, AfterUnknown: true},
		},
	}
	require.Equal(t, want, summary)

	// What a Plan stores is read back as it was written.
	raw, err := foundations.EncodePlanSummary(summary)
	require.NoError(t, err)
	parsed, err := foundations.ParsePlanSummary(raw)
	require.NoError(t, err)
	require.Equal(t, want, parsed)

	// A Plan that changes nothing stores empty lists.
	raw, err = foundations.EncodePlanSummary(foundations.PlanSummaryFromProto(&sdkproto.FoundationPlanSummary{}))
	require.NoError(t, err)
	require.JSONEq(t, `{"resource_changes": [], "output_changes": []}`, string(raw))
}

func TestCleanText(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		text string
		want string
	}{
		{name: "Clean", text: "null_resource.a \u20ac\n", want: "null_resource.a \u20ac\n"},
		{name: "Empty", text: "", want: ""},
		{name: "NULCharacters", text: "\x00a\x00b\x00", want: "ab"},
		{name: "ByteThatIsNotUTF8", text: "a\xffb", want: "ab"},
		{name: "CharacterCutShort", text: "a\xe2\x82", want: "a"},
		{name: "Both", text: "\xffa\x00\xe2\x82b\x00", want: "ab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := foundations.CleanText(tc.text)
			require.Equal(t, tc.want, got)
			require.True(t, utf8.ValidString(got))
		})
	}
}

func TestCleanPlanDiff(t *testing.T) {
	t.Parallel()

	const cut = "\n(The plan is longer than 1 MiB and is cut here.)\n"
	limit := foundations.MaxPlanDiffBytes

	for _, tc := range []struct {
		name string
		diff string
		want string
	}{
		{name: "Short", diff: "  + a = 1\n", want: "  + a = 1\n"},
		{name: "Empty", diff: "", want: ""},
		{name: "NULCharacters", diff: "\x00a\x00b\x00", want: "ab"},
		{name: "AtTheLimit", diff: strings.Repeat("a", limit), want: strings.Repeat("a", limit)},
		{name: "OverTheLimit", diff: strings.Repeat("a", limit+1), want: strings.Repeat("a", limit-len(cut)) + cut},
		// NUL characters are removed before the length is measured.
		{name: "AtTheLimitWithoutNULCharacters", diff: strings.Repeat("a\x00", limit), want: strings.Repeat("a", limit)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, foundations.CleanPlanDiff(tc.diff))
		})
	}

	// A character of three bytes lies across the place of the cut.
	t.Run("CutAtACharacterBoundary", func(t *testing.T) {
		t.Parallel()

		for offset := range 3 {
			diff := strings.Repeat("a", offset) + strings.Repeat("\u20ac", limit/3+1)
			got := foundations.CleanPlanDiff(diff)
			require.True(t, utf8.ValidString(got), "offset %d", offset)
			require.True(t, strings.HasSuffix(got, cut), "offset %d", offset)
			require.LessOrEqual(t, len(got), limit, "offset %d", offset)
			require.Greater(t, len(got), limit-3, "offset %d", offset)
		}
	})
}
