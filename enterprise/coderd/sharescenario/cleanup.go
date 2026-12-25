package sharescenario

import (
	"context"
	"encoding/json"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/shareexpiry"
	"github.com/coder/coder/v2/testutil"
)

const recordCleanup = "cleanup"

// Cleanup runs one pass of the job that removes ended shares.
func (s *Scenario) Cleanup() shareexpiry.Result {
	s.t.Helper()
	result, err := s.Cleaner.RunOnce(testutil.Context(s.t, testutil.WaitLong))
	require.NoError(s.t, err)
	s.Recorder.Record(recordCleanup, "%d shares ended, %d timed shares left, %d requests timed out", result.SharesEnded, result.TimedSharing, result.RequestsTimedOut)
	return result
}

// accessEvents returns the workspace access events in the workspace's audit
// entries, oldest first.
func (s *Scenario) accessEvents(ws *Workspace) []shareexpiry.AuditFields {
	var events []shareexpiry.AuditFields
	for _, entry := range s.Auditor.AuditLogs() {
		if entry.ResourceType != database.ResourceTypeWorkspace || entry.ResourceID != ws.ID {
			continue
		}
		var fields struct {
			WorkspaceAccess *shareexpiry.AuditFields `json:"workspace_access"`
		}
		if err := json.Unmarshal(entry.AdditionalFields, &fields); err != nil || fields.WorkspaceAccess == nil {
			continue
		}
		events = append(events, *fields.WorkspaceAccess)
	}
	return events
}

// Audited holds when the workspace has exactly n audit entries for the
// event about the user. An empty cause matches any cause.
func (s *Scenario) Audited(ws *Workspace, event string, about *User, cause string, n int) Condition {
	return func(context.Context) error {
		found := 0
		for _, e := range s.accessEvents(ws) {
			if e.Event == event && e.UserID == about.ID && (cause == "" || e.Cause == cause) {
				found++
			}
		}
		if found != n {
			return xerrors.Errorf("%s has %d audit entries %q (cause %q) about %s, want %d", ws.Name, found, event, cause, about.Username, n)
		}
		return nil
	}
}
