package chatd_test

import (
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

const readSkillsDirective = "read skills: "

// skillRecordingOpenAI records the system prompt and tool results of every
// streamed call. A user message starting with readSkillsDirective makes the
// model call read_skill once per comma-separated name.
type skillRecordingOpenAI struct {
	mu    sync.Mutex
	calls []skillRecordedCall
}

type skillRecordedCall struct {
	system      string
	toolResults []string
}

func (r *skillRecordingOpenAI) handle(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
	var call skillRecordedCall
	for _, msg := range req.Messages {
		switch msg.Role {
		case "system":
			call.system += msg.Content + "\n"
		case "tool":
			call.toolResults = append(call.toolResults, msg.Content)
		}
	}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	r.mu.Unlock()

	last := req.Messages[len(req.Messages)-1]
	names, ok := strings.CutPrefix(last.Content, readSkillsDirective)
	if last.Role != "user" || !ok {
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("ok")...)
	}
	var specs []openAIToolCallSpec
	for _, name := range strings.Split(names, ",") {
		specs = append(specs, openAIToolCallSpec{
			name: "read_skill",
			args: `{"name":"` + name + `"}`,
		})
	}
	return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(specs...))
}

func (r *skillRecordingOpenAI) recorded() []skillRecordedCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]skillRecordedCall(nil), r.calls...)
}

type authzSkillEnv struct {
	*chatTestEnv
	recorder *skillRecordingOpenAI
}

// newAuthzSkillEnv sets up a chatTestEnv backed by dbauthz (matching
// production per-skill and project ACL enforcement) and a skill-recording
// OpenAI handler.
func newAuthzSkillEnv(t *testing.T) *authzSkillEnv {
	t.Helper()
	recorder := &skillRecordingOpenAI{}
	env := newChatEnv(t,
		withOpenAI(recorder.handle),
		withServerConfig(func(cfg *chatd.Config) {
			cfg.Database = dbauthz.New(
				cfg.Database,
				rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
				slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
				coderdtest.AccessControlStorePointer(),
			)
		}),
	)
	return &authzSkillEnv{
		chatTestEnv: env,
		recorder:    recorder,
	}
}

// runSkillTurn creates a chat when chatID is nil (applying any createOpts) or
// sends text to chatID as userID with their RBAC subject, waits for the turn,
// and returns the chat ID and the model calls recorded during that turn.
func (e *authzSkillEnv) runTurn(
	userID uuid.UUID,
	chatID uuid.UUID,
	text string,
	createOpts ...func(*chatd.CreateOptions),
) (uuid.UUID, []skillRecordedCall) {
	e.t.Helper()
	// Give each turn its own deadline so multi-turn tests cannot exhaust a
	// shared context.
	ctx := testutil.Context(e.t, testutil.WaitLong)
	subject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), e.db, userID, rbac.ScopeAll)
	require.NoError(e.t, err)
	userCtx := dbauthz.As(ctx, subject)
	before := len(e.recorder.recorded())
	content := []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}
	if chatID == uuid.Nil {
		opts := chatd.CreateOptions{
			OrganizationID:     e.org.ID,
			OwnerID:            userID,
			Title:              "skills-test",
			ModelConfigID:      e.model.ID,
			InitialUserContent: content,
		}
		for _, opt := range createOpts {
			opt(&opts)
		}
		chat, err := e.server.CreateChat(userCtx, opts)
		require.NoError(e.t, err)
		chatID = chat.ID
	} else {
		_, err := e.server.SendMessage(userCtx, chatd.SendMessageOptions{
			ChatID:    chatID,
			CreatedBy: userID,
			Content:   content,
		})
		require.NoError(e.t, err)
	}
	waitForChatProcessed(ctx, e.t, e.db, chatID, e.server)
	chat, err := e.db.GetChatByID(ctx, chatID)
	require.NoError(e.t, err)
	require.NotEqual(e.t, database.ChatStatusError, chat.Status, "last_error=%q", chatLastErrorMessage(chat.LastError))
	return chatID, e.recorder.recorded()[before:]
}

func skillMarkdown(name, description, body string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n\n" + body + "\n"
}

func TestOrganizationSkillsFollowChatOwnerAccess(t *testing.T) {
	t.Parallel()

	env := newAuthzSkillEnv(t)
	member := env.user
	outsider := dbgen.User(t, env.db, database.User{})
	dbgen.OrganizationMember(t, env.db, database.OrganizationMember{UserID: outsider.ID, OrganizationID: env.org.ID})
	team := dbgen.Group(t, env.db, database.Group{OrganizationID: env.org.ID})
	dbgen.GroupMember(t, env.db, database.GroupMemberTable{UserID: member.ID, GroupID: team.ID})

	everyone := database.ChatACL{env.org.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}
	teamOnly := dbgen.OrganizationSkill(t, env.db, database.Skill{
		OrganizationID: uuid.NullUUID{UUID: env.org.ID, Valid: true},
		Name:           "team-review",
		Description:    "Team review process",
		Content:        skillMarkdown("team-review", "Team review process", "Team review instructions."),
		GroupACL:       database.ChatACL{team.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}},
		UserACL:        database.ChatACL{},
	})
	for _, s := range []struct{ name, description string }{
		{"org-wide", "Org-wide process"},
		{"org-disabled", "Disabled org process"},
		{"org-manual", "Manual org process"},
	} {
		dbgen.OrganizationSkill(t, env.db, database.Skill{
			OrganizationID: uuid.NullUUID{UUID: env.org.ID, Valid: true},
			Name:           s.name,
			Description:    s.description,
			GroupACL:       everyone,
			UserACL:        database.ChatACL{},
		})
	}
	_, err := env.db.UpdateOrganizationSkillByOrganizationIDAndName(env.ctx, database.UpdateOrganizationSkillByOrganizationIDAndNameParams{
		Enabled:        sql.NullBool{Bool: false, Valid: true},
		OrganizationID: env.org.ID,
		Name:           "org-disabled",
	})
	require.NoError(t, err)
	_, err = env.db.UpdateOrganizationSkillByOrganizationIDAndName(env.ctx, database.UpdateOrganizationSkillByOrganizationIDAndNameParams{
		ModelInvocable: sql.NullBool{Bool: false, Valid: true},
		OrganizationID: env.org.ID,
		Name:           "org-manual",
	})
	require.NoError(t, err)
	for _, name := range []string{"personal-on", "personal-off", "personal-manual"} {
		_, err := env.db.InsertUserSkill(env.ctx, database.InsertUserSkillParams{
			ID:             uuid.New(),
			UserID:         member.ID,
			Name:           name,
			Description:    "Personal process " + name,
			Content:        skillMarkdown(name, "Personal process "+name, "Personal instructions."),
			ModelInvocable: sql.NullBool{Bool: name != "personal-manual", Valid: true},
		})
		require.NoError(t, err)
	}
	_, err = env.db.UpdateUserSkillByUserIDAndName(env.ctx, database.UpdateUserSkillByUserIDAndNameParams{
		Enabled: sql.NullBool{Bool: false, Valid: true},
		UserID:  member.ID,
		Name:    "personal-off",
	})
	require.NoError(t, err)

	// A team member sees enabled personal and org skills, including the
	// team-only one, and can read it. Disabled skills and skills that are
	// not model-invocable are not offered.
	memberChatID, calls := env.runTurn(member.ID, uuid.Nil, readSkillsDirective+"team-review,org-disabled,personal-off,org-manual,personal-manual")
	require.Len(t, calls, 2)
	require.Contains(t, calls[0].system, "- team-review: Team review process\n")
	require.Contains(t, calls[0].system, "- org-wide: Org-wide process\n")
	require.Contains(t, calls[0].system, "- personal-on: Personal process personal-on\n")
	for _, hidden := range []string{"org-disabled", "personal-off", "org-manual", "personal-manual"} {
		require.NotContains(t, calls[0].system, hidden)
	}
	require.Len(t, calls[1].toolResults, 5)
	require.Contains(t, calls[1].toolResults[0], "Team review instructions.")
	require.Equal(t, []string{
		`skill "org-disabled" not found`,
		`skill "personal-off" not found`,
		`skill "org-manual" not found`,
		`skill "personal-manual" not found`,
	}, calls[1].toolResults[1:])

	// An org member outside the team, with no personal or workspace skills,
	// gets read_skill for the org-wide skill only.
	_, calls = env.runTurn(outsider.ID, uuid.Nil, readSkillsDirective+"org-wide,team-review")
	require.Len(t, calls, 2)
	require.Contains(t, calls[0].system, "- org-wide: Org-wide process\n")
	require.NotContains(t, calls[0].system, "team-review")
	require.Len(t, calls[1].toolResults, 2)
	require.Contains(t, calls[1].toolResults[0], "Fixture instructions.")
	require.Equal(t, `skill "team-review" not found`, calls[1].toolResults[1])

	// Revoking the team grant takes effect on the member's next step.
	_, err = env.db.UpdateOrganizationSkillACLByID(env.ctx, database.UpdateOrganizationSkillACLByIDParams{
		ID:       teamOnly.ID,
		GroupACL: database.ChatACL{},
		UserACL:  database.ChatACL{},
	})
	require.NoError(t, err)
	_, calls = env.runTurn(member.ID, memberChatID, readSkillsDirective+"team-review")
	require.Len(t, calls, 2)
	require.NotContains(t, calls[0].system, "team-review")
	require.Contains(t, calls[0].system, "- org-wide: Org-wide process\n")
	require.Equal(t, `skill "team-review" not found`, calls[1].toolResults[len(calls[1].toolResults)-1])
}

func TestOrganizationSkillsFollowMemberPreferences(t *testing.T) {
	t.Parallel()

	env := newAuthzSkillEnv(t)
	member := env.user
	other := dbgen.User(t, env.db, database.User{})
	dbgen.OrganizationMember(t, env.db, database.OrganizationMember{UserID: other.ID, OrganizationID: env.org.ID})

	everyone := database.ChatACL{env.org.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}
	orgSkill := func(name string) database.Skill {
		return dbgen.OrganizationSkill(t, env.db, database.Skill{
			OrganizationID: uuid.NullUUID{UUID: env.org.ID, Valid: true},
			Name:           name,
			Description:    "Process " + name,
			GroupACL:       everyone,
			UserACL:        database.ChatACL{},
		})
	}
	optedOut := orgSkill("opted-out")
	orgSkill("kept")
	require.NoError(t, env.db.InsertOrganizationMemberDisabledSkill(env.ctx, database.InsertOrganizationMemberDisabledSkillParams{
		OrganizationID: env.org.ID,
		UserID:         member.ID,
		SkillID:        optedOut.ID,
	}))

	// While the setting is off, stored choices have no effect.
	_, calls := env.runTurn(member.ID, uuid.Nil, "hello")
	require.Len(t, calls, 1)
	require.Contains(t, calls[0].system, "- opted-out: Process opted-out\n")
	require.Contains(t, calls[0].system, "- kept: Process kept\n")

	// With the setting on, the opted-out skill leaves the member's index and
	// read_skill, while another member still gets it.
	_, err := env.db.UpdateOrganizationMembersCanDisableSkills(env.ctx, database.UpdateOrganizationMembersCanDisableSkillsParams{
		ID:                      env.org.ID,
		MembersCanDisableSkills: true,
		UpdatedAt:               dbtime.Now(),
	})
	require.NoError(t, err)
	_, calls = env.runTurn(member.ID, uuid.Nil, readSkillsDirective+"opted-out,kept")
	require.Len(t, calls, 2)
	require.NotContains(t, calls[0].system, "opted-out")
	require.Contains(t, calls[0].system, "- kept: Process kept\n")
	require.Len(t, calls[1].toolResults, 2)
	require.Equal(t, `skill "opted-out" not found`, calls[1].toolResults[0])
	require.Contains(t, calls[1].toolResults[1], "Fixture instructions.")

	_, calls = env.runTurn(other.ID, uuid.Nil, readSkillsDirective+"opted-out")
	require.Len(t, calls, 2)
	require.Contains(t, calls[0].system, "- opted-out: Process opted-out\n")
	require.Contains(t, calls[1].toolResults[0], "Fixture instructions.")

	// The master switch excludes every organization skill, including one
	// created after it was set.
	require.NoError(t, env.db.UpsertOrganizationMemberSkillSettings(env.ctx, database.UpsertOrganizationMemberSkillSettingsParams{
		OrganizationID:    env.org.ID,
		UserID:            member.ID,
		AllSkillsDisabled: true,
	}))
	orgSkill("added-later")
	_, calls = env.runTurn(member.ID, uuid.Nil, "hello")
	require.Len(t, calls, 1)
	for _, name := range []string{"opted-out", "kept", "added-later"} {
		require.NotContains(t, calls[0].system, name)
	}
	_, calls = env.runTurn(other.ID, uuid.Nil, "hello")
	require.Len(t, calls, 1)
	require.Contains(t, calls[0].system, "- added-later: Process added-later\n")
}
