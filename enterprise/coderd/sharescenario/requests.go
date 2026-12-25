package sharescenario

import (
	"context"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// Request asks for access to the workspace for d, acting as u.
func (s *Scenario) Request(u *User, ws *Workspace, reason string, d time.Duration) (codersdk.WorkspaceAccessRequest, error) {
	ctx := testutil.Context(s.t, testutil.WaitLong)
	request, err := codersdk.NewExperimentalClient(u.Client).CreateWorkspaceAccessRequest(ctx, ws.ID, codersdk.CreateWorkspaceAccessRequest{
		Reason:          reason,
		DurationSeconds: int64(d.Seconds()),
	})
	s.Recorder.Record(recordTest, "%s asks for %s on %s: %s", u.Username, d, ws.Name, outcome(err))
	return request, err
}

// Requested is Request for a test that only needs to know whether asking
// worked.
func (s *Scenario) Requested(u *User, ws *Workspace, reason string, d time.Duration) error {
	_, err := s.Request(u, ws, reason, d)
	return err
}

func findRequest(requests []codersdk.WorkspaceAccessRequest, ws *Workspace, requester *User) (codersdk.WorkspaceAccessRequest, bool) {
	// Lists are newest first, so this is the requester's latest request.
	for _, request := range requests {
		if request.WorkspaceID == ws.ID && request.RequesterID == requester.ID {
			return request, true
		}
	}
	return codersdk.WorkspaceAccessRequest{}, false
}

// RequestIs passes when the viewer's own list shows the requester's latest
// request for the workspace with the given status.
func (*Scenario) RequestIs(viewer *User, ws *Workspace, requester *User, status codersdk.WorkspaceAccessRequestStatus) Condition {
	return func(ctx context.Context) error {
		requests, err := codersdk.NewExperimentalClient(viewer.Client).WorkspaceAccessRequests(ctx)
		if err != nil {
			return xerrors.Errorf("%s lists requests: %w", viewer.Username, err)
		}
		request, ok := findRequest(requests, ws, requester)
		if !ok {
			return xerrors.Errorf("%s sees no request by %s for %s", viewer.Username, requester.Username, ws.Name)
		}
		if request.Status != status {
			return xerrors.Errorf("%s sees the request by %s for %s as %q, want %q", viewer.Username, requester.Username, ws.Name, request.Status, status)
		}
		return nil
	}
}

// SeesNoRequest passes when the viewer's own list has no request by the
// requester for the workspace.
func (*Scenario) SeesNoRequest(viewer *User, ws *Workspace, requester *User) Condition {
	return func(ctx context.Context) error {
		requests, err := codersdk.NewExperimentalClient(viewer.Client).WorkspaceAccessRequests(ctx)
		if err != nil {
			return xerrors.Errorf("%s lists requests: %w", viewer.Username, err)
		}
		if request, ok := findRequest(requests, ws, requester); ok {
			return xerrors.Errorf("%s sees a %q request by %s for %s", viewer.Username, request.Status, requester.Username, ws.Name)
		}
		return nil
	}
}

func (s *Scenario) answer(u *User, request codersdk.WorkspaceAccessRequest, verb string, call func(context.Context, uuid.UUID) (codersdk.WorkspaceAccessRequest, error)) error {
	ctx := testutil.Context(s.t, testutil.WaitLong)
	_, err := call(ctx, request.ID)
	s.Recorder.Record(recordTest, "%s %s the request by %s for %s: %s", u.Username, verb, request.RequesterName, request.WorkspaceName, outcome(err))
	return err
}

// Accept accepts the request, acting as u.
func (s *Scenario) Accept(u *User, request codersdk.WorkspaceAccessRequest) error {
	return s.answer(u, request, "accepts", codersdk.NewExperimentalClient(u.Client).AcceptWorkspaceAccessRequest)
}

// Decline declines the request, acting as u.
func (s *Scenario) Decline(u *User, request codersdk.WorkspaceAccessRequest) error {
	return s.answer(u, request, "declines", codersdk.NewExperimentalClient(u.Client).DeclineWorkspaceAccessRequest)
}

// Withdraw withdraws the request, acting as u.
func (s *Scenario) Withdraw(u *User, request codersdk.WorkspaceAccessRequest) error {
	return s.answer(u, request, "withdraws", codersdk.NewExperimentalClient(u.Client).WithdrawWorkspaceAccessRequest)
}

// RequestedShareEnded passes when the requester's latest request for the
// workspace was accepted and its access has since ended for the given
// cause.
func (*Scenario) RequestedShareEnded(viewer *User, ws *Workspace, requester *User, cause codersdk.WorkspaceShareEndCause) Condition {
	return func(ctx context.Context) error {
		requests, err := codersdk.NewExperimentalClient(viewer.Client).WorkspaceAccessRequests(ctx)
		if err != nil {
			return xerrors.Errorf("%s lists requests: %w", viewer.Username, err)
		}
		request, ok := findRequest(requests, ws, requester)
		if !ok {
			return xerrors.Errorf("%s sees no request by %s for %s", viewer.Username, requester.Username, ws.Name)
		}
		if request.ShareEndedAt == nil {
			return xerrors.Errorf("the access from the request by %s for %s has not ended, want it ended as %q", requester.Username, ws.Name, cause)
		}
		if request.ShareEndCause != cause {
			return xerrors.Errorf("the access from the request by %s for %s ended as %q, want %q", requester.Username, ws.Name, request.ShareEndCause, cause)
		}
		return nil
	}
}

// DeleteWorkspace marks the workspace as deleted, as a finished delete
// build does.
func (s *Scenario) DeleteWorkspace(ws *Workspace) {
	s.t.Helper()
	ctx := asHarness(testutil.Context(s.t, testutil.WaitLong))
	err := s.DB.UpdateWorkspaceDeletedByID(ctx, database.UpdateWorkspaceDeletedByIDParams{ID: ws.ID, Deleted: true})
	if err != nil {
		s.t.Fatalf("delete workspace %s: %v", ws.Name, err)
	}
	s.Recorder.Record(recordTest, "workspace %s deleted", ws.Name)
}

// DisableSharing turns workspace sharing off for the organization.
func (s *Scenario) DisableSharing() {
	s.t.Helper()
	ctx := testutil.Context(s.t, testutil.WaitLong)
	_, err := s.first.PatchWorkspaceSharingSettings(ctx, s.OrgID.String(), codersdk.UpdateWorkspaceSharingSettingsRequest{
		ShareableWorkspaceOwners: codersdk.ShareableWorkspaceOwnersNone,
	})
	if err != nil {
		s.t.Fatalf("disable sharing: %v", err)
	}
	s.Recorder.Record(recordTest, "workspace sharing disabled for the organization")
}
