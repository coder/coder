package sharescenario

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/agent/agenttest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
)

// ErrNotAllowed is returned by CanSSH when the permission check says no.
var ErrNotAllowed = xerrors.New("not allowed")

func outcome(err error) string {
	if err == nil {
		return "ok"
	}
	var apiErr *codersdk.Error
	if errors.As(err, &apiErr) {
		return fmt.Sprintf("refused, %d %q", apiErr.StatusCode(), apiErr.Message)
	}
	return "refused, " + err.Error()
}

// Share gives the target user a role on the workspace, acting as u.
func (s *Scenario) Share(u *User, ws *Workspace, target *User, role codersdk.WorkspaceRole) error {
	ctx := testutil.Context(s.t, testutil.WaitLong)
	err := u.Client.UpdateWorkspaceACL(ctx, ws.ID, codersdk.UpdateWorkspaceACL{
		UserRoles: map[string]codersdk.WorkspaceRole{target.ID.String(): role},
	})
	s.Recorder.Record(recordTest, "%s shares %s with %s as %q: %s", u.Username, ws.Name, target.Username, role, outcome(err))
	return err
}

// Unshare removes the target user from the workspace's share list, acting
// as u.
func (s *Scenario) Unshare(u *User, ws *Workspace, target *User) error {
	ctx := testutil.Context(s.t, testutil.WaitLong)
	err := u.Client.UpdateWorkspaceACL(ctx, ws.ID, codersdk.UpdateWorkspaceACL{
		UserRoles: map[string]codersdk.WorkspaceRole{target.ID.String(): codersdk.WorkspaceRoleDeleted},
	})
	s.Recorder.Record(recordTest, "%s removes %s from %s: %s", u.Username, target.Username, ws.Name, outcome(err))
	return err
}

// CanSSH asks coderd whether u may SSH to the workspace. It opens no
// connection, so it is the fast way to check access.
func (s *Scenario) CanSSH(u *User, ws *Workspace) error {
	ctx := testutil.Context(s.t, testutil.WaitLong)
	const check = "ssh"
	res, err := u.Client.AuthCheck(ctx, codersdk.AuthorizationRequest{
		Checks: map[string]codersdk.AuthorizationCheck{
			check: {
				Action: codersdk.ActionSSH,
				Object: codersdk.AuthorizationObject{
					ResourceType:   codersdk.ResourceWorkspace,
					ResourceID:     ws.ID.String(),
					OwnerID:        ws.OwnerID.String(),
					OrganizationID: ws.OrganizationID.String(),
				},
			},
		},
	})
	if err == nil && !res[check] {
		err = ErrNotAllowed
	}
	s.Recorder.Record(recordTest, "%s can ssh %s: %s", u.Username, ws.Name, outcome(err))
	return err
}

// Connect opens the WebSocket a client uses to reach the workspace's agent
// and closes it again. It is the request `coder ssh` is refused on, and it
// does not need the agent to run.
func (s *Scenario) Connect(u *User, ws *Workspace) error {
	ctx := testutil.Context(s.t, testutil.WaitLong)
	err := connect(ctx, u.Client, ws)
	s.Recorder.Record(recordTest, "%s connects to %s: %s", u.Username, ws.Name, outcome(err))
	return err
}

func connect(ctx context.Context, client *codersdk.Client, ws *Workspace) error {
	u, err := client.URL.Parse(fmt.Sprintf("/api/v2/workspaceagents/%s/coordinate?version=2.0", ws.AgentID))
	if err != nil {
		return err
	}
	//nolint:bodyclose // The websocket library closes the response body.
	conn, res, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{
		HTTPClient: client.HTTPClient,
		HTTPHeader: http.Header{codersdk.SessionTokenHeader: {client.SessionToken()}},
	})
	if err != nil {
		if res != nil {
			return codersdk.ReadBodyAsError(res)
		}
		return err
	}
	return conn.Close(websocket.StatusNormalClosure, "")
}

// Dial starts the workspace's agent if it is not running yet, then makes a
// real connection to it as u and waits until the agent answers. Use it
// where access is expected. A refused dial keeps retrying, so use Connect
// or CanSSH where a refusal is expected.
func (s *Scenario) Dial(u *User, ws *Workspace) error {
	s.t.Helper()
	if !ws.agentStarted {
		_ = agenttest.New(s.t, s.first.URL, ws.agentToken)
		coderdtest.NewWorkspaceAgentWaiter(s.t, s.first, ws.ID).Wait()
		ws.agentStarted = true
	}
	ctx := testutil.Context(s.t, testutil.WaitLong)
	err := dial(ctx, u.Client, ws)
	s.Recorder.Record(recordTest, "%s dials %s: %s", u.Username, ws.Name, outcome(err))
	return err
}

func dial(ctx context.Context, client *codersdk.Client, ws *Workspace) error {
	conn, err := workspacesdk.New(client).DialAgent(ctx, ws.AgentID, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	if !conn.AwaitReachable(ctx) {
		return xerrors.New("agent not reachable")
	}
	return nil
}

// Allowed holds when the action returned no error.
func (*Scenario) Allowed(err error) Condition {
	return func(context.Context) error {
		if err != nil {
			return xerrors.Errorf("want allowed, got: %w", err)
		}
		return nil
	}
}

// Refused holds when the action was refused. A status other than zero must
// match the HTTP status of the refusal, and each message must be part of
// its text.
func (*Scenario) Refused(err error, status int, messages ...string) Condition {
	return func(context.Context) error {
		if err == nil {
			return xerrors.New("want refused, got allowed")
		}
		if status == 0 {
			return nil
		}
		var apiErr *codersdk.Error
		if !errors.As(err, &apiErr) {
			return xerrors.Errorf("want status %d, got an error with no status: %w", status, err)
		}
		if apiErr.StatusCode() != status {
			return xerrors.Errorf("want status %d, got %d: %s", status, apiErr.StatusCode(), apiErr.Message)
		}
		for _, message := range messages {
			if !strings.Contains(apiErr.Message, message) {
				return xerrors.Errorf("want message with %q, got %q", message, apiErr.Message)
			}
		}
		return nil
	}
}

// entry returns the user's entry in the workspace's share list as the
// workspace owner's side of the API reports it.
func (s *Scenario) entry(ctx context.Context, ws *Workspace, u *User) (codersdk.WorkspaceUser, bool, error) {
	acl, err := s.first.WorkspaceACL(ctx, ws.ID)
	if err != nil {
		return codersdk.WorkspaceUser{}, false, err
	}
	for _, entry := range acl.Users {
		if entry.ID == u.ID {
			return entry, true, nil
		}
	}
	return codersdk.WorkspaceUser{}, false, nil
}

// HasEntry holds when the share list gives the user the role.
func (s *Scenario) HasEntry(ws *Workspace, u *User, role codersdk.WorkspaceRole) Condition {
	return func(ctx context.Context) error {
		entry, ok, err := s.entry(ctx, ws, u)
		if err != nil {
			return err
		}
		if !ok {
			return xerrors.Errorf("%s has no entry for %s", ws.Name, u.Username)
		}
		if entry.Role != role {
			return xerrors.Errorf("%s gives %s the role %q, want %q", ws.Name, u.Username, entry.Role, role)
		}
		return nil
	}
}

// NoEntry holds when the share list does not name the user.
func (s *Scenario) NoEntry(ws *Workspace, u *User) Condition {
	return func(ctx context.Context) error {
		entry, ok, err := s.entry(ctx, ws, u)
		if err != nil {
			return err
		}
		if ok {
			return xerrors.Errorf("%s gives %s the role %q, want no entry", ws.Name, u.Username, entry.Role)
		}
		return nil
	}
}

func (*Scenario) listed(ctx context.Context, u *User, ws *Workspace) (bool, error) {
	list, err := u.Client.Workspaces(ctx, codersdk.WorkspaceFilter{})
	if err != nil {
		return false, err
	}
	for _, listed := range list.Workspaces {
		if listed.ID == ws.ID {
			return true, nil
		}
	}
	return false, nil
}

// InList holds when the user's workspace list has the workspace.
func (s *Scenario) InList(u *User, ws *Workspace) Condition {
	return func(ctx context.Context) error {
		ok, err := s.listed(ctx, u, ws)
		if err == nil && !ok {
			err = xerrors.Errorf("%s is not in the workspace list of %s", ws.Name, u.Username)
		}
		return err
	}
}

// NotInList holds when the user's workspace list does not have the
// workspace.
func (s *Scenario) NotInList(u *User, ws *Workspace) Condition {
	return func(ctx context.Context) error {
		ok, err := s.listed(ctx, u, ws)
		if err == nil && ok {
			err = xerrors.Errorf("%s is in the workspace list of %s", ws.Name, u.Username)
		}
		return err
	}
}
