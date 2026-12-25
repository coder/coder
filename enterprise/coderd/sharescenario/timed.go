package sharescenario

import (
	"context"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const recordClock = "clock"

// asHarness lets the harness edit stored times directly, which no user and
// no built-in system actor may do.
func asHarness(ctx context.Context) context.Context {
	return dbauthz.As(ctx, rbac.Subject{
		ID:           uuid.Nil.String(),
		FriendlyName: "sharescenario",
		Scope:        rbac.ScopeAll,
		Roles: rbac.Roles{{
			Identifier: rbac.RoleIdentifier{Name: "sharescenario"},
			Site: rbac.Permissions(map[string][]policy.Action{
				rbac.ResourceWildcard.Type: {policy.WildcardSymbol},
			}),
		}},
	})
}

// endTimeSlack is how far a stored end time may be from the expected one.
// It covers the time the test itself takes.
const endTimeSlack = time.Minute

// ShareFor gives the target user a role on the workspace that ends by
// itself after d, acting as u.
func (s *Scenario) ShareFor(u *User, ws *Workspace, target *User, role codersdk.WorkspaceRole, d time.Duration) error {
	ctx := testutil.Context(s.t, testutil.WaitLong)
	err := u.Client.UpdateWorkspaceACL(ctx, ws.ID, codersdk.UpdateWorkspaceACL{
		UserRoles:            map[string]codersdk.WorkspaceRole{target.ID.String(): role},
		UserDurationsSeconds: map[string]int64{target.ID.String(): int64(d.Seconds())},
	})
	s.Recorder.Record(recordTest, "%s shares %s with %s as %q for %s: %s", u.Username, ws.Name, target.Username, role, d, outcome(err))
	return err
}

// Advance makes d pass for everything sharing stores.
//
// The permission check reads the real time and takes no clock. So the
// harness does not move a clock forward. It moves every stored end time
// back by d, which gives every comparison the result it would have d
// later.
func (s *Scenario) Advance(d time.Duration) {
	s.t.Helper()
	ctx := asHarness(testutil.Context(s.t, testutil.WaitLong))
	for _, ws := range s.workspaces {
		row, err := s.DB.GetWorkspaceByID(ctx, ws.ID)
		if err != nil {
			s.t.Fatalf("advance: read workspace %s: %v", ws.Name, err)
		}
		changed := false
		for id, entry := range row.UserACL {
			if entry.ExpiresAt.IsZero() {
				continue
			}
			entry.ExpiresAt = entry.ExpiresAt.Add(-d)
			row.UserACL[id] = entry
			changed = true
		}
		if !changed {
			continue
		}
		err = s.DB.UpdateWorkspaceACLByID(ctx, database.UpdateWorkspaceACLByIDParams{
			ID:       ws.ID,
			UserACL:  row.UserACL,
			GroupACL: row.GroupACL,
		})
		if err != nil {
			s.t.Fatalf("advance: write workspace %s: %v", ws.Name, err)
		}
	}
	_, err := s.sqlDB.ExecContext(ctx, `
		UPDATE workspace_access_requests
		SET
			created_at = created_at - $1 * interval '1 microsecond',
			answered_at = answered_at - $1 * interval '1 microsecond',
			share_expires_at = share_expires_at - $1 * interval '1 microsecond'
	`, d.Microseconds())
	if err != nil {
		s.t.Fatalf("advance: move access request times: %v", err)
	}
	s.Recorder.Record(recordClock, "%s passed", d)
}

// EntryEndsIn holds when the user's entry ends about d from now.
func (s *Scenario) EntryEndsIn(ws *Workspace, u *User, d time.Duration) Condition {
	return func(ctx context.Context) error {
		entry, ok, err := s.entry(ctx, ws, u)
		if err != nil {
			return err
		}
		if !ok {
			return xerrors.Errorf("%s has no entry for %s", ws.Name, u.Username)
		}
		if entry.ExpiresAt == nil {
			return xerrors.Errorf("%s gives %s access with no end, want an end in %s", ws.Name, u.Username, d)
		}
		left := time.Until(*entry.ExpiresAt)
		if left > d || left < d-endTimeSlack {
			return xerrors.Errorf("%s gives %s access for another %s, want about %s", ws.Name, u.Username, left.Round(time.Second), d)
		}
		return nil
	}
}

// EntryHasNoEnd holds when the user's entry has no end time.
func (s *Scenario) EntryHasNoEnd(ws *Workspace, u *User) Condition {
	return func(ctx context.Context) error {
		entry, ok, err := s.entry(ctx, ws, u)
		if err != nil {
			return err
		}
		if !ok {
			return xerrors.Errorf("%s has no entry for %s", ws.Name, u.Username)
		}
		if entry.ExpiresAt != nil {
			return xerrors.Errorf("%s gives %s access until %s, want no end", ws.Name, u.Username, entry.ExpiresAt)
		}
		return nil
	}
}
