package foundation_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundation"
)

func TestBuildResult(t *testing.T) {
	t.Parallel()

	disposition := func(d database.FoundationStateDisposition) database.NullFoundationStateDisposition {
		return database.NullFoundationStateDisposition{FoundationStateDisposition: d, Valid: true}
	}
	for _, tc := range []struct {
		name        string
		canceled    bool
		failed      bool
		disposition database.NullFoundationStateDisposition
		want        string
	}{
		{name: "Success", want: foundation.BuildResultSuccess},
		{name: "SuccessCheckpoint", disposition: disposition(database.FoundationStateDispositionCheckpoint), want: foundation.BuildResultSuccess},
		{name: "Failed", failed: true, want: foundation.BuildResultFailed},
		{name: "FailedUnchanged", failed: true, disposition: disposition(database.FoundationStateDispositionUnchanged), want: foundation.BuildResultFailed},
		{name: "Canceled", canceled: true, failed: true, want: foundation.BuildResultCanceled},
		{name: "CanceledUnchanged", canceled: true, disposition: disposition(database.FoundationStateDispositionUnchanged), want: foundation.BuildResultCanceled},
		{name: "Unknown", failed: true, disposition: disposition(database.FoundationStateDispositionUnknown), want: foundation.BuildResultUnknown},
		{name: "CanceledUnknown", canceled: true, failed: true, disposition: disposition(database.FoundationStateDispositionUnknown), want: foundation.BuildResultUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, foundation.BuildResult(tc.canceled, tc.failed, tc.disposition))
		})
	}
}

type fakeBuildRecorder struct {
	recorded []foundation.FinishedBuild
}

func (r *fakeBuildRecorder) RecordFoundationBuild(action database.FoundationBuildAction, result string) {
	r.recorded = append(r.recorded, foundation.FinishedBuild{Action: action, Result: result})
}

func TestFinishedBuildRecord(t *testing.T) {
	t.Parallel()

	finished := &foundation.FinishedBuild{Action: database.FoundationBuildActionDestroy, Result: foundation.BuildResultCanceled}

	recorder := &fakeBuildRecorder{}
	finished.Record(recorder)
	require.Equal(t, []foundation.FinishedBuild{*finished}, recorder.recorded)

	// A nil build or recorder is a no-op.
	var none *foundation.FinishedBuild
	none.Record(recorder)
	require.Len(t, recorder.recorded, 1)
	require.NotPanics(t, func() { finished.Record(nil) })
}
