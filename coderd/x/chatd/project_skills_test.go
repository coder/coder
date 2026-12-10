package chatd_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/testutil"
)

func TestProjectSkillsFollowProjectAccess(t *testing.T) {
	t.Parallel()

	env := newAuthzSkillEnv(t)
	owner := env.user
	// The teammate is an organization admin, whose role can read every
	// project in the organization. Only the project share may grant
	// project skills, as for project instructions and memory.
	teammate := dbgen.User(t, env.db, database.User{})
	dbgen.OrganizationMember(t, env.db, database.OrganizationMember{
		UserID:         teammate.ID,
		OrganizationID: env.org.ID,
		Roles:          []string{rbac.RoleOrgAdmin()},
	})
	project := dbgen.ChatProject(t, env.db, database.ChatProject{
		OrganizationID: env.org.ID,
		OwnerID:        owner.ID,
	})
	projectACL := database.ChatACL{teammate.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}
	require.NoError(t, env.db.UpdateChatProjectACLByID(env.ctx, database.UpdateChatProjectACLByIDParams{
		ID:       project.ID,
		UserACL:  projectACL,
		GroupACL: database.ChatACL{},
	}))

	for _, skill := range []struct{ name, description string }{
		{"project-review", "Project review process"},
		{"shared", "Project shared process"},
		{"project-disabled", "Disabled project process"},
		{"project-manual", "Manual project process"},
	} {
		_, err := env.db.InsertProjectSkill(env.ctx, database.InsertProjectSkillParams{
			ID:             uuid.New(),
			ProjectID:      project.ID,
			Name:           skill.name,
			Description:    skill.description,
			Content:        skillMarkdown(skill.name, skill.description, "Instructions for "+skill.name+"."),
			ModelInvocable: sql.NullBool{Bool: skill.name != "project-manual", Valid: true},
		})
		require.NoError(t, err)
	}
	_, err := env.db.UpdateProjectSkillByProjectIDAndName(env.ctx, database.UpdateProjectSkillByProjectIDAndNameParams{
		Enabled:   sql.NullBool{Bool: false, Valid: true},
		ProjectID: project.ID,
		Name:      "project-disabled",
	})
	require.NoError(t, err)
	insertPersonalSkill := func(ctx context.Context, userID uuid.UUID, name, description string) {
		t.Helper()
		_, err := env.db.InsertUserSkill(ctx, database.InsertUserSkillParams{
			ID:          uuid.New(),
			UserID:      userID,
			Name:        name,
			Description: description,
			Content:     skillMarkdown(name, description, "Personal instructions."),
		})
		require.NoError(t, err)
	}
	insertPersonalSkill(env.ctx, owner.ID, "shared", "Personal shared process")

	runTurn := func(userID, chatID uuid.UUID, text string, createOpts ...func(*chatd.CreateOptions)) (uuid.UUID, []skillRecordedCall) {
		t.Helper()
		chatID, calls := env.runTurn(userID, chatID, text, createOpts...)
		require.Len(t, calls, 2)
		return chatID, calls
	}
	lastToolResults := func(call skillRecordedCall, n int) []string {
		require.GreaterOrEqual(t, len(call.toolResults), n)
		return call.toolResults[len(call.toolResults)-n:]
	}
	inProject := func(o *chatd.CreateOptions) {
		o.ProjectID = uuid.NullUUID{UUID: project.ID, Valid: true}
	}

	// A project chat lists enabled project skills. A name shared with a
	// personal skill gets qualified aliases, and disabled skills and skills
	// that are not model-invocable are hidden.
	projectChatID, calls := runTurn(owner.ID, uuid.Nil, readSkillsDirective+"project-review,project/shared,project-disabled,project-manual", inProject)
	require.Contains(t, calls[0].system, "- project-review: Project review process\n")
	require.Contains(t, calls[0].system, "- project/shared: Project shared process\n")
	require.Contains(t, calls[0].system, "- personal/shared: Personal shared process\n")
	require.NotContains(t, calls[0].system, "project-disabled")
	require.NotContains(t, calls[0].system, "project-manual")
	results := lastToolResults(calls[1], 4)
	require.Contains(t, results[0], "Instructions for project-review.")
	require.Contains(t, results[1], "Instructions for shared.")
	require.Equal(t, `skill "project-disabled" not found`, results[2])
	require.Equal(t, `skill "project-manual" not found`, results[3])

	// A chat outside the project does not see project skills.
	_, calls = runTurn(owner.ID, uuid.Nil, readSkillsDirective+"project-review")
	require.NotContains(t, calls[0].system, "project-review")
	require.Contains(t, calls[0].system, "- shared: Personal shared process\n")
	require.Equal(t, []string{`skill "project-review" not found`}, lastToolResults(calls[1], 1))

	// A subagent inherits the project of its root chat.
	rootChat := uuid.NullUUID{UUID: projectChatID, Valid: true}
	_, calls = runTurn(owner.ID, uuid.Nil, readSkillsDirective+"project-review", func(o *chatd.CreateOptions) {
		o.ParentChatID = rootChat
		o.RootChatID = rootChat
	})
	require.Contains(t, calls[0].system, "- project-review: Project review process\n")
	require.Contains(t, lastToolResults(calls[1], 1)[0], "Instructions for project-review.")

	// A user the project is shared with gets its skills, with bare names
	// because they have no colliding personal skill. The teammate has no
	// other skills yet, so project skills alone enable read_skill.
	teammateChatID, calls := runTurn(teammate.ID, uuid.Nil, readSkillsDirective+"shared", inProject)
	require.Contains(t, calls[0].system, "- shared: Project shared process\n")
	require.Contains(t, lastToolResults(calls[1], 1)[0], "Instructions for shared.")

	// Revoking the share removes project skills on the next turn, even
	// though the admin role still reads the project. The teammate's personal
	// skill keeps read_skill available to observe that.
	ctx := testutil.Context(t, testutil.WaitShort)
	insertPersonalSkill(ctx, teammate.ID, "teammate-notes", "Teammate notes")
	require.NoError(t, env.db.UpdateChatProjectACLByID(ctx, database.UpdateChatProjectACLByIDParams{
		ID:       project.ID,
		UserACL:  database.ChatACL{},
		GroupACL: database.ChatACL{},
	}))
	_, calls = runTurn(teammate.ID, teammateChatID, readSkillsDirective+"shared")
	require.NotContains(t, calls[0].system, "Project shared process")
	require.Equal(t, []string{`skill "shared" not found`}, lastToolResults(calls[1], 1))

	// A deleted project skill is gone on the next turn.
	ctx = testutil.Context(t, testutil.WaitShort)
	_, err = env.db.DeleteProjectSkillByProjectIDAndName(ctx, database.DeleteProjectSkillByProjectIDAndNameParams{
		ProjectID: project.ID,
		Name:      "project-review",
	})
	require.NoError(t, err)
	_, calls = runTurn(owner.ID, projectChatID, readSkillsDirective+"project-review")
	require.NotContains(t, calls[0].system, "project-review: Project review process")
	require.Equal(t, []string{`skill "project-review" not found`}, lastToolResults(calls[1], 1))
}
