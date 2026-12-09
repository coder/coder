package coderd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/foundations/foundationstest"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// onFoundations returns permissions on the organization's foundations, for
// foundationsTest.caller.
func onFoundations(actions ...policy.Action) database.CustomRolePermissions {
	return permissionsOn(rbac.ResourceFoundation.Type, actions)
}

// onTemplates returns permissions on the organization's templates, for
// foundationsTest.caller.
func onTemplates(actions ...policy.Action) database.CustomRolePermissions {
	return permissionsOn(rbac.ResourceTemplate.Type, actions)
}

func permissionsOn(resourceType string, actions []policy.Action) database.CustomRolePermissions {
	permissions := make(database.CustomRolePermissions, 0, len(actions))
	for _, action := range actions {
		permissions = append(permissions, database.CustomRolePermission{ResourceType: resourceType, Action: action})
	}
	return permissions
}

// template inserts a template that is shared with nobody and attached to no
// foundation.
func (ft *foundationsTest) template(t *testing.T) database.Template {
	t.Helper()
	return dbgen.Template(t, ft.db, database.Template{
		OrganizationID: ft.orgID,
		CreatedBy:      ft.userID,
		GroupACL:       database.TemplateACL{},
	})
}

// attachedTemplate inserts a template and attaches it to the foundation.
func (ft *foundationsTest) attachedTemplate(ctx context.Context, t *testing.T, foundation database.Foundation) database.Template {
	t.Helper()
	template := ft.template(t)
	attached, err := ft.db.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
		FoundationID:        uuid.NullUUID{UUID: foundation.ID, Valid: true},
		UpdatedAt:           dbtime.Now(),
		ID:                  template.ID,
		CurrentFoundationID: uuid.NullUUID{},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, attached)
	return template
}

// templateFoundation returns the foundation that the template is stored as
// attached to.
func (ft *foundationsTest) templateFoundation(ctx context.Context, t *testing.T, template database.Template) uuid.NullUUID {
	t.Helper()
	stored, err := ft.db.GetTemplateByID(ctx, template.ID)
	require.NoError(t, err)
	return stored.FoundationID
}

// auditedFoundations returns the foundation that the template was attached
// to before and after, as the newest audit entry of the template holds them.
func (ft *foundationsTest) auditedFoundations(t *testing.T, templateID uuid.UUID) (before, after uuid.NullUUID) {
	t.Helper()
	logs := ft.auditor.AuditLogs()
	for i := len(logs) - 1; i >= 0; i-- {
		if logs[i].ResourceType != database.ResourceTypeTemplate || logs[i].ResourceID != templateID {
			continue
		}
		var diff map[string]struct {
			Old, New struct {
				FoundationID uuid.NullUUID `json:"foundation_id"`
			}
		}
		require.NoError(t, json.Unmarshal(logs[i].Diff, &diff))
		return diff["template"].Old.FoundationID, diff["template"].New.FoundationID
	}
	require.FailNow(t, "no audit entry", "of template %s", templateID)
	return uuid.NullUUID{}, uuid.NullUUID{}
}

// publish gives the foundation an Apply that succeeded and published a
// string output under each of the names.
func (ft *foundationsTest) publish(t *testing.T, foundation database.Foundation, names ...string) {
	t.Helper()
	outputs := map[string]map[string]any{}
	for _, name := range names {
		outputs[name] = map[string]any{"type": "string", "sensitive": false, "value": name}
	}
	raw, err := json.Marshal(outputs)
	require.NoError(t, err)
	ft.build(t, ft.version(t, foundation), database.FoundationBuildTable{
		Action:  database.FoundationBuildActionApply,
		Outputs: raw,
	}, succeededFoundationJob(0))
}

// changedMeanwhile sends the request while a transaction that moved the
// template from one foundation to another, or detached it, is open, and
// returns the request's error. The request reads the template as it was
// before the move and waits for the template's row at its write.
// whileItWaits runs then, when it is not nil. After it the move is
// committed.
//
// The fixture needs a database of its own: the wait is looked for in all of
// it.
func (ft *foundationsTest) changedMeanwhile(ctx context.Context, t *testing.T, template database.Template, from, to uuid.NullUUID, request func() error, whileItWaits func()) error {
	t.Helper()

	moved, commit := make(chan struct{}), make(chan struct{})
	mover := make(chan error, 1)
	go func() {
		mover <- ft.db.InTx(func(tx database.Store) error {
			changed, err := tx.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
				FoundationID:        to,
				UpdatedAt:           dbtime.Now(),
				ID:                  template.ID,
				CurrentFoundationID: from,
			})
			if err != nil {
				return err
			}
			if changed != 1 {
				return xerrors.Errorf("the move changed %d rows", changed)
			}
			close(moved)
			select {
			case <-commit:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}, nil)
	}()
	testutil.TryReceive(ctx, t, moved)

	answer := make(chan error, 1)
	go func() {
		answer <- request()
	}()
	foundationstest.RequireWaitsForRowLock(ctx, t, ft.sqlDB, "templates")
	select {
	case err := <-answer:
		require.FailNow(t, "the request finished while the template's row was held", "error: %v", err)
	default:
	}
	if whileItWaits != nil {
		whileItWaits()
	}

	close(commit)
	require.NoError(t, testutil.TryReceive(ctx, t, mover))
	return testutil.TryReceive(ctx, t, answer)
}

func TestPutTemplateFoundation(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	// A caller who can read the organization's foundations and attach
	// templates to them, and read and update its templates, and nothing
	// else.
	mover, moverID := ft.caller(t, append(onFoundations(policy.ActionRead, policy.ActionAttach), onTemplates(policy.ActionRead, policy.ActionUpdate)...))
	attach := func(ctx context.Context, client *codersdk.ExperimentalClient, template database.Template, foundationID uuid.UUID) (codersdk.Template, error) {
		return client.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: foundationID})
	}

	t.Run("Attach", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		template := ft.template(t)
		foundation := ft.foundation(t)

		got, err := attach(ctx, mover, template, foundation.ID)
		require.NoError(t, err)
		require.Equal(t, template.ID, got.ID)
		require.Equal(t, &foundation.ID, got.FoundationID)
		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, ft.templateFoundation(ctx, t, template))
		require.True(t, ft.auditor.Contains(t, database.AuditLog{
			Action:         database.AuditActionWrite,
			ResourceType:   database.ResourceTypeTemplate,
			ResourceID:     template.ID,
			UserID:         moverID,
			OrganizationID: ft.orgID,
			StatusCode:     http.StatusOK,
		}), "audit entry of the attach")
		before, after := ft.auditedFoundations(t, template.ID)
		require.False(t, before.Valid)
		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, after)

		// Attaching it to the same foundation again changes nothing.
		again, err := attach(ctx, mover, template, foundation.ID)
		require.NoError(t, err)
		require.Equal(t, &foundation.ID, again.FoundationID)
		require.WithinDuration(t, got.UpdatedAt, again.UpdatedAt, 0)
	})

	t.Run("Switch", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		current := ft.foundation(t)
		ft.publish(t, current, "vpc_id")
		template := ft.attachedTemplate(ctx, t, current)

		// A foundation that publishes what the current one publishes.
		keeps := ft.foundation(t)
		ft.publish(t, keeps, "subnet_id", "vpc_id")
		got, err := attach(ctx, mover, template, keeps.ID)
		require.NoError(t, err)
		require.Equal(t, &keeps.ID, got.FoundationID)
		before, after := ft.auditedFoundations(t, template.ID)
		require.Equal(t, uuid.NullUUID{UUID: current.ID, Valid: true}, before)
		require.Equal(t, uuid.NullUUID{UUID: keeps.ID, Valid: true}, after)

		// A foundation that publishes nothing drops both outputs.
		drops := ft.foundation(t)
		_, err = attach(ctx, mover, template, drops.ID)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "The template would lose outputs that its foundation publishes.", sdkErr.Message)
		require.Contains(t, sdkErr.Detail, "subnet_id")
		require.Contains(t, sdkErr.Detail, "vpc_id")
		require.Equal(t, uuid.NullUUID{UUID: keeps.ID, Valid: true}, ft.templateFoundation(ctx, t, template))

		got, err = mover.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: drops.ID, Force: true})
		require.NoError(t, err)
		require.Equal(t, &drops.ID, got.FoundationID)
		require.Equal(t, uuid.NullUUID{UUID: drops.ID, Valid: true}, ft.templateFoundation(ctx, t, template))
	})

	t.Run("FoundationNotFound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		template := ft.template(t)
		otherOrg := dbgen.Foundation(t, ft.db, database.Foundation{
			OrganizationID: ft.otherOrgID,
			CreatedBy:      ft.userID,
			Provisioner:    database.ProvisionerTypeTerraform,
		})
		deleted := ft.foundation(t)
		require.NoError(t, ft.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        deleted.ID,
		}))
		for name, foundationID := range map[string]uuid.UUID{
			"unknown":                 uuid.New(),
			"of another organization": otherOrg.ID,
			"deleted":                 deleted.ID,
		} {
			_, err := attach(ctx, mover, template, foundationID)
			sdkErr := requireStatus(t, err, http.StatusNotFound)
			require.Equal(t, "The foundation was not found.", sdkErr.Message, name)
		}
		// A caller who can also read the other organization's foundations and
		// attach templates to them gets the same answer for one of them.
		both, bothID := ft.caller(t, append(onFoundations(policy.ActionRead, policy.ActionAttach), onTemplates(policy.ActionRead, policy.ActionUpdate)...))
		dbgen.OrganizationMember(t, ft.db, database.OrganizationMember{
			UserID:         bothID,
			OrganizationID: ft.otherOrgID,
			Roles:          []string{codersdk.RoleOrganizationTemplateAdmin},
		})
		_, err := attach(ctx, both, template, otherOrg.ID)
		sdkErr := requireStatus(t, err, http.StatusNotFound)
		require.Equal(t, "The foundation was not found.", sdkErr.Message)
		// A caller who can update the template and cannot read foundations
		// gets the same answer for one that exists.
		editor, _ := ft.caller(t, onTemplates(policy.ActionRead, policy.ActionUpdate))
		_, err = attach(ctx, editor, template, ft.foundation(t).ID)
		sdkErr = requireStatus(t, err, http.StatusNotFound)
		require.Equal(t, "The foundation was not found.", sdkErr.Message)

		require.False(t, ft.templateFoundation(ctx, t, template).Valid)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		template := ft.template(t)
		foundation := ft.foundation(t)

		// A caller who can update the template and cannot attach templates
		// to the foundation, and one who can attach and cannot update the
		// template.
		noAttach, _ := ft.caller(t, append(onFoundations(policy.ActionRead), onTemplates(policy.ActionRead, policy.ActionUpdate)...))
		noUpdate, _ := ft.caller(t, append(onFoundations(policy.ActionRead, policy.ActionAttach), onTemplates(policy.ActionRead)...))
		for _, client := range []*codersdk.ExperimentalClient{noAttach, noUpdate} {
			_, err := attach(ctx, client, template, foundation.ID)
			requireStatus(t, err, http.StatusForbidden)
		}
		// The permission on the template is asked before the body is read.
		_, err := attach(ctx, mover, template, uuid.Nil)
		requireStatus(t, err, http.StatusBadRequest)
		_, err = attach(ctx, noUpdate, template, uuid.Nil)
		requireStatus(t, err, http.StatusForbidden)
		// The others cannot see the template.
		for _, client := range []*codersdk.ExperimentalClient{ft.attacher, ft.member, ft.otherOrgAdmin} {
			_, err := attach(ctx, client, template, foundation.ID)
			requireStatus(t, err, http.StatusNotFound)
		}

		require.False(t, ft.templateFoundation(ctx, t, template).Valid)
	})
}

func TestDeleteTemplateFoundation(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	// A caller who can read the organization's foundations and attach
	// templates to them, and read and update its templates, and nothing
	// else.
	mover, moverID := ft.caller(t, append(onFoundations(policy.ActionRead, policy.ActionAttach), onTemplates(policy.ActionRead, policy.ActionUpdate)...))
	detach := func(ctx context.Context, client *codersdk.ExperimentalClient, template database.Template) (codersdk.Template, error) {
		return client.DeleteTemplateFoundation(ctx, template.ID, codersdk.DeleteTemplateFoundationOptions{})
	}

	t.Run("Detach", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		template := ft.attachedTemplate(ctx, t, foundation)

		got, err := detach(ctx, mover, template)
		require.NoError(t, err)
		require.Equal(t, template.ID, got.ID)
		require.Nil(t, got.FoundationID)
		require.False(t, ft.templateFoundation(ctx, t, template).Valid)
		require.True(t, ft.auditor.Contains(t, database.AuditLog{
			Action:         database.AuditActionWrite,
			ResourceType:   database.ResourceTypeTemplate,
			ResourceID:     template.ID,
			UserID:         moverID,
			OrganizationID: ft.orgID,
			StatusCode:     http.StatusOK,
		}), "audit entry of the detach")
		before, after := ft.auditedFoundations(t, template.ID)
		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, before)
		require.False(t, after.Valid)

		// Detaching a template that is attached to no foundation changes
		// nothing.
		again, err := detach(ctx, mover, template)
		require.NoError(t, err)
		require.Nil(t, again.FoundationID)
		require.WithinDuration(t, got.UpdatedAt, again.UpdatedAt, 0)
	})

	t.Run("DropsOutputs", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		foundation := ft.foundation(t)
		ft.publish(t, foundation, "vpc_id")
		template := ft.attachedTemplate(ctx, t, foundation)

		_, err := detach(ctx, mover, template)
		sdkErr := requireStatus(t, err, http.StatusConflict)
		require.Equal(t, "The template would lose outputs that its foundation publishes.", sdkErr.Message)
		require.Contains(t, sdkErr.Detail, "vpc_id")
		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, ft.templateFoundation(ctx, t, template))

		// A force with no value is read as not set.
		res, err := mover.Request(ctx, http.MethodDelete, fmt.Sprintf("/api/experimental/templates/%s/foundation?force", template.ID), nil)
		require.NoError(t, err)
		defer res.Body.Close()
		sdkErr = requireStatus(t, codersdk.ReadBodyAsError(res), http.StatusConflict)
		require.Contains(t, sdkErr.Detail, "Set force to true")
		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, ft.templateFoundation(ctx, t, template))

		got, err := mover.DeleteTemplateFoundation(ctx, template.ID, codersdk.DeleteTemplateFoundationOptions{Force: true})
		require.NoError(t, err)
		require.Nil(t, got.FoundationID)
		require.False(t, ft.templateFoundation(ctx, t, template).Valid)
	})

	t.Run("RefusedCallers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The foundation publishes an output, and no caller forces.
		foundation := ft.foundation(t)
		ft.publish(t, foundation, "vpc_id")
		template := ft.attachedTemplate(ctx, t, foundation)

		// A caller who can update the template and cannot attach templates
		// to its foundation, and one who can attach and cannot update the
		// template.
		noAttach, _ := ft.caller(t, append(onFoundations(policy.ActionRead), onTemplates(policy.ActionRead, policy.ActionUpdate)...))
		noUpdate, _ := ft.caller(t, append(onFoundations(policy.ActionRead, policy.ActionAttach), onTemplates(policy.ActionRead)...))
		for _, client := range []*codersdk.ExperimentalClient{noAttach, noUpdate} {
			_, err := detach(ctx, client, template)
			requireStatus(t, err, http.StatusForbidden)
		}
		// The permission on the template is asked before the query is read.
		invalid := fmt.Sprintf("/api/experimental/templates/%s/foundation?force=maybe", template.ID)
		for client, status := range map[*codersdk.ExperimentalClient]int{mover: http.StatusBadRequest, noUpdate: http.StatusForbidden} {
			res, err := client.Request(ctx, http.MethodDelete, invalid, nil)
			require.NoError(t, err)
			_ = res.Body.Close()
			require.Equal(t, status, res.StatusCode)
		}
		// The others cannot see the template.
		for _, client := range []*codersdk.ExperimentalClient{ft.attacher, ft.member, ft.otherOrgAdmin} {
			_, err := detach(ctx, client, template)
			requireStatus(t, err, http.StatusNotFound)
		}

		require.Equal(t, uuid.NullUUID{UUID: foundation.ID, Valid: true}, ft.templateFoundation(ctx, t, template))
	})
}

func TestTemplateFoundationExperiment(t *testing.T) {
	t.Parallel()

	// No experiment is on.
	ownerClient := coderdtest.New(t, nil)
	owner := coderdtest.CreateFirstUser(t, ownerClient)
	client, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))

	ctx := testutil.Context(t, testutil.WaitLong)
	_, err := codersdk.NewExperimentalClient(client).UpdateTemplateFoundation(ctx, uuid.New(), codersdk.UpdateTemplateFoundationRequest{FoundationID: uuid.New()})
	sdkErr := requireStatus(t, err, http.StatusForbidden)
	require.Contains(t, sdkErr.Message, string(codersdk.ExperimentFoundations))
}

func TestPutTemplateFoundationWaitsForTheRowLock(t *testing.T) {
	t.Parallel()

	// A database of its own: the wait is looked for in all of it.
	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	template := ft.template(t)
	foundation := ft.foundation(t)

	// The holder locks the foundation's row and deletes the foundation.
	release, holder := ft.holdFoundationRow(ctx, t, foundation.ID, func(tx database.Store, _ database.Foundation) error {
		return tx.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        foundation.ID,
		})
	})

	request := make(chan error, 1)
	go func() {
		_, err := ft.admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: foundation.ID})
		request <- err
	}()
	foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)
	select {
	case err := <-request:
		require.FailNow(t, "the request finished while the row lock was held", "error: %v", err)
	default:
	}

	close(release)
	require.NoError(t, testutil.TryReceive(ctx, t, holder))
	sdkErr := requireStatus(t, testutil.TryReceive(ctx, t, request), http.StatusNotFound)
	require.Equal(t, "The foundation was not found.", sdkErr.Message)
	require.False(t, ft.templateFoundation(ctx, t, template).Valid)
}

// A switch whose template was moved to a third foundation after the switch
// read it is refused, and the template stays where it was moved to.
func TestPutTemplateFoundationChangedMeanwhile(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	from, movedTo, to := ft.foundation(t), ft.foundation(t), ft.foundation(t)
	template := ft.attachedTemplate(ctx, t, from)

	err := ft.changedMeanwhile(ctx, t, template, uuid.NullUUID{UUID: from.ID, Valid: true}, uuid.NullUUID{UUID: movedTo.ID, Valid: true}, func() error {
		_, err := ft.admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: to.ID})
		return err
	}, func() {
		// The switch writes the template while it holds the row of the
		// foundation it attaches the template to.
		tx, err := ft.sqlDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() {
			_ = tx.Rollback()
		}()
		_, err = tx.ExecContext(ctx, "SELECT FROM foundations WHERE id = $1 FOR NO KEY UPDATE NOWAIT", to.ID)
		var pqErr *pq.Error
		require.ErrorAs(t, err, &pqErr)
		require.Equal(t, "lock_not_available", pqErr.Code.Name())
	})
	sdkErr := requireStatus(t, err, http.StatusConflict)
	require.Equal(t, "The template's foundation changed while the request ran.", sdkErr.Message)
	require.Equal(t, uuid.NullUUID{UUID: movedTo.ID, Valid: true}, ft.templateFoundation(ctx, t, template))
}

// A switch whose template was moved to the same foundation after the switch
// read it answers with the template as it is.
func TestPutTemplateFoundationAttachedMeanwhile(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	from, to := ft.foundation(t), ft.foundation(t)
	template := ft.attachedTemplate(ctx, t, from)

	var got codersdk.Template
	err := ft.changedMeanwhile(ctx, t, template, uuid.NullUUID{UUID: from.ID, Valid: true}, uuid.NullUUID{UUID: to.ID, Valid: true}, func() error {
		var err error
		got, err = ft.admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: to.ID})
		return err
	}, nil)
	require.NoError(t, err)
	require.Equal(t, &to.ID, got.FoundationID)
	require.Equal(t, uuid.NullUUID{UUID: to.ID, Valid: true}, ft.templateFoundation(ctx, t, template))
}

// An attach whose template was deleted while the attach waited for the
// foundation's row is answered as for a template that does not exist.
func TestPutTemplateFoundationTemplateDeletedMeanwhile(t *testing.T) {
	t.Parallel()

	// A database of its own: the wait is looked for in all of it.
	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	template := ft.template(t)
	foundation := ft.foundation(t)

	// The holder locks the foundation's row until it is released.
	release, holder := ft.holdFoundationRow(ctx, t, foundation.ID, func(database.Store, database.Foundation) error { return nil })

	request := make(chan error, 1)
	go func() {
		_, err := ft.admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: foundation.ID})
		request <- err
	}()
	foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)
	require.NoError(t, ft.db.UpdateTemplateDeletedByID(ctx, database.UpdateTemplateDeletedByIDParams{
		ID:        template.ID,
		Deleted:   true,
		UpdatedAt: dbtime.Now(),
	}))

	close(release)
	require.NoError(t, testutil.TryReceive(ctx, t, holder))
	sdkErr := requireStatus(t, testutil.TryReceive(ctx, t, request), http.StatusNotFound)
	require.Equal(t, httpapi.ResourceNotFoundResponse.Message, sdkErr.Message)
	require.False(t, ft.templateFoundation(ctx, t, template).Valid)
}

// A detach whose template was moved to another foundation after the detach
// read it is refused, and the template stays where it was moved to.
func TestDeleteTemplateFoundationChangedMeanwhile(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	from, movedTo := ft.foundation(t), ft.foundation(t)
	template := ft.attachedTemplate(ctx, t, from)

	err := ft.changedMeanwhile(ctx, t, template, uuid.NullUUID{UUID: from.ID, Valid: true}, uuid.NullUUID{UUID: movedTo.ID, Valid: true}, func() error {
		_, err := ft.admin.DeleteTemplateFoundation(ctx, template.ID, codersdk.DeleteTemplateFoundationOptions{})
		return err
	}, nil)
	sdkErr := requireStatus(t, err, http.StatusConflict)
	require.Equal(t, "The template's foundation changed while the request ran.", sdkErr.Message)
	require.Equal(t, uuid.NullUUID{UUID: movedTo.ID, Valid: true}, ft.templateFoundation(ctx, t, template))
}

// A detach whose template was detached after the detach read it answers with
// the detached template.
func TestDeleteTemplateFoundationDetachedMeanwhile(t *testing.T) {
	t.Parallel()

	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	from := ft.foundation(t)
	template := ft.attachedTemplate(ctx, t, from)

	var got codersdk.Template
	err := ft.changedMeanwhile(ctx, t, template, uuid.NullUUID{UUID: from.ID, Valid: true}, uuid.NullUUID{}, func() error {
		var err error
		got, err = ft.admin.DeleteTemplateFoundation(ctx, template.ID, codersdk.DeleteTemplateFoundationOptions{})
		return err
	}, nil)
	require.NoError(t, err)
	require.Equal(t, template.ID, got.ID)
	require.Nil(t, got.FoundationID)
	require.False(t, ft.templateFoundation(ctx, t, template).Valid)
}

// A switch is audited with the template as it was when the switch changed
// it. Here the template is attached to another foundation while the switch
// waits for the row of its own.
func TestPutTemplateFoundationAuditsTheTemplateItChanged(t *testing.T) {
	t.Parallel()

	// A database of its own: the wait is looked for in all of it.
	ft := newFoundationsTest(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	template := ft.template(t)
	meanwhile, to := ft.foundation(t), ft.foundation(t)

	// The holder locks the row of the foundation that the request names.
	release, holder := ft.holdFoundationRow(ctx, t, to.ID, func(database.Store, database.Foundation) error { return nil })

	request := make(chan error, 1)
	go func() {
		_, err := ft.admin.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: to.ID})
		request <- err
	}()
	foundationstest.RequireWaitsForLock(ctx, t, ft.sqlDB)

	// While the request waits, the template is attached to another
	// foundation.
	attached, err := ft.db.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
		FoundationID:        uuid.NullUUID{UUID: meanwhile.ID, Valid: true},
		UpdatedAt:           dbtime.Now(),
		ID:                  template.ID,
		CurrentFoundationID: uuid.NullUUID{},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, attached)

	close(release)
	require.NoError(t, testutil.TryReceive(ctx, t, holder))
	require.NoError(t, testutil.TryReceive(ctx, t, request))
	before, after := ft.auditedFoundations(t, template.ID)
	require.Equal(t, uuid.NullUUID{UUID: meanwhile.ID, Valid: true}, before)
	require.Equal(t, uuid.NullUUID{UUID: to.ID, Valid: true}, after)
}
