package chattool_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func runListTemplates(ctx context.Context, t *testing.T, tool fantasy.AgentTool, input string) (map[string]any, []map[string]any) {
	t.Helper()
	resp := runToolCtx(ctx, t, tool, "list_templates", input)
	require.False(t, resp.IsError, resp.Content)
	res := decodeJSON[map[string]any](t, resp)
	raw := res["templates"].([]any)
	items := make([]map[string]any, len(raw))
	for i, r := range raw {
		items[i] = r.(map[string]any)
	}
	return res, items
}

func seedUserOrg(t *testing.T, db database.Store) (database.User, database.Organization) {
	t.Helper()
	u := dbgen.User(t, db, database.User{})
	o := dbgen.Organization(t, db, database.Organization{})
	_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: u.ID, OrganizationID: o.ID})
	return u, o
}

func TestListTemplates_OrgFilterAndAgentsAllowed(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)

	t.Run("OrganizationFilter", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		user, orgA := seedUserOrg(t, db)
		orgB := dbgen.Organization(t, db, database.Organization{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: orgB.ID})

		tA := dbgen.Template(t, db, database.Template{OrganizationID: orgA.ID, CreatedBy: user.ID, Name: "alpha", AgentsAllowed: true})
		tB := dbgen.Template(t, db, database.Template{OrganizationID: orgB.ID, CreatedBy: user.ID, Name: "beta", AgentsAllowed: true})

		_, items := runListTemplates(ctx, t, chattool.ListTemplates(db, orgA.ID, chattool.ListTemplatesOptions{OwnerID: user.ID}), "{}")
		require.Len(t, items, 1)
		require.Equal(t, tA.ID.String(), items[0]["id"])

		res, items := runListTemplates(ctx, t, chattool.ListTemplates(db, uuid.Nil, chattool.ListTemplatesOptions{OwnerID: user.ID}), "{}")
		require.GreaterOrEqual(t, len(items), 2)
		require.Equal(t, chattool.NextStepAskUser, res["next_step"])
		require.NotContains(t, res, "recommended_template_id")

		rt := chattool.ReadTemplate(db, orgA.ID, chattool.ReadTemplateOptions{OwnerID: user.ID})
		resp := runToolCtx(ctx, t, rt, "read_template", `{"template_id":"`+tB.ID.String()+`"}`)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "not found")

		resp = runToolCtx(ctx, t, rt, "read_template", `{"template_id":"`+tA.ID.String()+`"}`)
		require.False(t, resp.IsError)
		require.Equal(t, tA.ID.String(), decodeJSON[map[string]any](t, resp)["template"].(map[string]any)["id"])
	})

	t.Run("AgentsAllowedEnforcement", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		user, org := seedUserOrg(t, db)
		allowed := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "template-alpha", AgentsAllowed: true})
		blocked := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "template-beta", AgentsAllowed: false})

		_, items := runListTemplates(ctx, t, chattool.ListTemplates(db, org.ID, chattool.ListTemplatesOptions{OwnerID: user.ID}), "{}")
		require.Len(t, items, 1)
		require.Equal(t, allowed.ID.String(), items[0]["id"])

		rt := chattool.ReadTemplate(db, org.ID, chattool.ReadTemplateOptions{OwnerID: user.ID})
		okResp := runToolCtx(ctx, t, rt, "read_template", `{"template_id":"`+allowed.ID.String()+`"}`)
		require.False(t, okResp.IsError)
		require.Equal(t, allowed.ID.String(), decodeJSON[map[string]any](t, okResp)["template"].(map[string]any)["id"])

		const wantBlocked = "template not available for chat workspaces; use list_templates to find allowed templates"
		badResp := runToolCtx(ctx, t, rt, "read_template", `{"template_id":"`+blocked.ID.String()+`"}`)
		require.True(t, badResp.IsError)
		require.Equal(t, wantBlocked, badResp.Content)

		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{OrganizationID: org.ID, IsDefault: true})
		for _, tc := range []struct {
			tmpl    database.Template
			blocked bool
		}{{allowed, false}, {blocked, true}} {
			chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Title: tc.tmpl.Name, Status: database.ChatStatusWaiting})
			called := false
			tool := chattool.CreateWorkspace(db, org.ID, chat.ID, chattool.CreateWorkspaceOptions{
				OwnerID: user.ID,
				CreateFn: func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
					called = true
					return codersdk.Workspace{}, database.Chat{}, nil
				},
			})
			resp := runToolCtx(ctx, t, tool, "create_workspace", `{"template_id":"`+tc.tmpl.ID.String()+`"}`)
			require.Equal(t, !tc.blocked, called)
			if tc.blocked {
				require.True(t, resp.IsError)
				require.Equal(t, wantBlocked, resp.Content)
			}
		}
	})
}

func TestListTemplates_QueryMatchingPaginationAndRanking(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)

	t.Run("QueryMatchingAndScoreTiers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		user, org := seedUserOrg(t, db)
		tpl := func(name, display, desc string) database.Template {
			return dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: name, DisplayName: display, Description: desc, AgentsAllowed: true})
		}
		disp := tpl("tpl-42", "Data Science Lab", "")
		desc := tpl("node-general", "", "A JavaScript and TypeScript workspace.")
		_ = tpl("unrelated", "", "A plain Linux workspace.")
		exact := tpl("python", "", "")
		prefix := tpl("python-alpha", "", "")
		contains := tpl("go-python", "", "")
		descMatch := tpl("generic-dev", "", "Python-capable general environment.")
		hyphen := tpl("python-gpu", "", "")
		descHyphen := tpl("ml-tools", "", "Includes machine-learning libraries.")

		tool := chattool.ListTemplates(db, org.ID, chattool.ListTemplatesOptions{OwnerID: user.ID})
		for _, tc := range []struct {
			query, wantNext string
			wantIDs         []uuid.UUID
		}{
			{"Data Science", chattool.NextStepUseRecommended, []uuid.UUID{disp.ID}},
			{"TypeScript", chattool.NextStepUseRecommended, []uuid.UUID{desc.ID}},
			{"-", chattool.NextStepNoMatches, nil},
			{"does-not-exist", chattool.NextStepNoMatches, nil},
			{"python", chattool.NextStepUseRecommended, []uuid.UUID{exact.ID, prefix.ID, hyphen.ID, contains.ID, descMatch.ID}},
			{"python gpu", chattool.NextStepUseRecommended, []uuid.UUID{hyphen.ID}},
			{"machine learning", chattool.NextStepUseRecommended, []uuid.UUID{descHyphen.ID}},
		} {
			res, items := runListTemplates(ctx, t, tool, fmt.Sprintf(`{"query":%q}`, tc.query))
			require.Equal(t, tc.wantNext, res["next_step"], tc.query)
			require.Len(t, items, len(tc.wantIDs), tc.query)
			if len(tc.wantIDs) == 0 {
				require.NotContains(t, res, "recommended_template_id")
				continue
			}
			require.Equal(t, tc.wantIDs[0].String(), res["recommended_template_id"], tc.query)
			if tc.query == "python" {
				// exact > prefix (alpha/gpu) > contains > description
				require.Equal(t, exact.ID.String(), items[0]["id"])
				require.Equal(t, contains.ID.String(), items[3]["id"])
				require.Equal(t, descMatch.ID.String(), items[4]["id"])
			} else {
				require.Equal(t, tc.wantIDs[0].String(), items[0]["id"])
			}
		}
	})

	t.Run("RanksAllCandidatesBeforePagination", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		user, org := seedUserOrg(t, db)
		var target database.Template
		for i := range 11 {
			tp := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: fmt.Sprintf("template-%02d", i), AgentsAllowed: true})
			if i == 10 {
				target = tp
			}
		}
		dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID, TemplateID: target.ID, LastUsedAt: time.Now().Add(-time.Hour)})

		tool := chattool.ListTemplates(db, org.ID, chattool.ListTemplatesOptions{OwnerID: user.ID})
		res, items := runListTemplates(ctx, t, tool, `{}`)
		require.Len(t, items, 10)
		require.Equal(t, float64(1), res["page"])
		require.Equal(t, float64(2), res["next_page"])
		require.Equal(t, target.ID.String(), items[0]["id"])
		require.Equal(t, float64(1), items[0]["your_workspace_count"])
		require.NotEmpty(t, items[0]["last_used_by_you"])
		require.Equal(t, chattool.NextStepUseRecommended, res["next_step"])
		require.Equal(t, target.ID.String(), res["recommended_template_id"])

		res2, items2 := runListTemplates(ctx, t, tool, `{"page":2}`)
		require.Len(t, items2, 1)
		require.Equal(t, float64(2), res2["page"])
		require.NotContains(t, res2, "next_page")
	})

	t.Run("RecommendationSignals", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, input string
			seed        func(t *testing.T, user database.User, org database.Organization) (topID, secondID uuid.UUID)
			wantNext    string
			wantRecTop  bool
			checkTop    func(t *testing.T, top map[string]any)
		}{
			{
				name: "QueryRelevanceOutranksPersonalUsage", input: `{"query":"python"}`, wantNext: chattool.NextStepUseRecommended, wantRecTop: true,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					top := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "python-gpu", Description: "GPU", AgentsAllowed: true})
					used := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "generic-dev", Description: "Python env", AgentsAllowed: true})
					dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: u.ID, OrganizationID: o.ID, TemplateID: used.ID, LastUsedAt: now.Add(-14 * 24 * time.Hour)})
					return top.ID, used.ID
				},
			},
			{
				name: "PersonalUsageBreaksTie", input: `{"query":"python"}`, wantNext: chattool.NextStepUseRecommended, wantRecTop: true,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					unused := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "python-alpha", AgentsAllowed: true})
					used := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "python-beta", AgentsAllowed: true})
					dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: u.ID, OrganizationID: o.ID, TemplateID: used.ID, LastUsedAt: now.Add(-time.Hour)})
					return used.ID, unused.ID
				},
			},
			{
				name: "OrgPopularityFallback", input: `{}`, wantNext: chattool.NextStepUseRecommended, wantRecTop: true,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					pop := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "popular", AgentsAllowed: true})
					less := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "less", AgentsAllowed: true})
					for range 2 {
						dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: dbgen.User(t, db, database.User{}).ID, OrganizationID: o.ID, TemplateID: pop.ID})
					}
					dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: dbgen.User(t, db, database.User{}).ID, OrganizationID: o.ID, TemplateID: less.ID})
					return pop.ID, less.ID
				},
				checkTop: func(t *testing.T, top map[string]any) { require.Equal(t, float64(2), top["active_developers"]) },
			},
			{
				name: "WeakOrgPopularity", input: `{}`, wantNext: chattool.NextStepAskUser,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					one := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "one", AgentsAllowed: true})
					unused := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "unused", AgentsAllowed: true})
					dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: dbgen.User(t, db, database.User{}).ID, OrganizationID: o.ID, TemplateID: one.ID})
					return one.ID, unused.ID
				},
				checkTop: func(t *testing.T, top map[string]any) { require.Equal(t, float64(1), top["active_developers"]) },
			},
			{
				name: "StalePersonalUsage", input: `{}`, wantNext: chattool.NextStepAskUser,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					old := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "old", AgentsAllowed: true})
					unused := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "unused", AgentsAllowed: true})
					for range 2 {
						dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: u.ID, OrganizationID: o.ID, TemplateID: old.ID, LastUsedAt: now.Add(-180 * 24 * time.Hour)})
					}
					return old.ID, unused.ID
				},
				checkTop: func(t *testing.T, top map[string]any) { require.NotContains(t, top, "your_workspace_count") },
			},
			{
				name: "RecentPersonalUsage", input: `{}`, wantNext: chattool.NextStepUseRecommended, wantRecTop: true,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					rec := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "recent", AgentsAllowed: true})
					unused := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "unused", AgentsAllowed: true})
					for range 2 {
						dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: u.ID, OrganizationID: o.ID, TemplateID: rec.ID, LastUsedAt: now.Add(-2 * 24 * time.Hour)})
					}
					return rec.ID, unused.ID
				},
				checkTop: func(t *testing.T, top map[string]any) { require.Equal(t, float64(2), top["your_workspace_count"]) },
			},
			{
				name: "DeletedRecentPersonalUsage", input: `{}`, wantNext: chattool.NextStepUseRecommended, wantRecTop: true,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					del := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "deleted", AgentsAllowed: true})
					unused := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "unused", AgentsAllowed: true})
					dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: u.ID, OrganizationID: o.ID, TemplateID: del.ID, LastUsedAt: now.Add(-2 * 24 * time.Hour), Deleted: true})
					return del.ID, unused.ID
				},
				checkTop: func(t *testing.T, top map[string]any) {
					require.NotEmpty(t, top["last_used_by_you"])
					require.NotContains(t, top, "your_workspace_count")
				},
			},
			{
				name: "AmbiguousTopMatches", input: `{"query":"go"}`, wantNext: chattool.NextStepAskUser,
				seed: func(t *testing.T, u database.User, o database.Organization) (uuid.UUID, uuid.UUID) {
					a := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "go-alpha", AgentsAllowed: true})
					b := dbgen.Template(t, db, database.Template{OrganizationID: o.ID, CreatedBy: u.ID, Name: "go-beta", AgentsAllowed: true})
					return a.ID, b.ID
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				clock := quartz.NewMock(t)
				clock.Set(now).MustWait(ctx)
				user, org := seedUserOrg(t, db)
				topID, secondID := tc.seed(t, user, org)

				res, items := runListTemplates(ctx, t, chattool.ListTemplates(db, org.ID, chattool.ListTemplatesOptions{OwnerID: user.ID, Clock: clock}), tc.input)
				require.Len(t, items, 2)
				require.Equal(t, tc.wantNext, res["next_step"])
				if tc.wantRecTop {
					require.Equal(t, topID.String(), res["recommended_template_id"])
					require.Equal(t, topID.String(), items[0]["id"])
					require.Equal(t, secondID.String(), items[1]["id"])
				} else {
					require.NotContains(t, res, "recommended_template_id")
				}
				if tc.checkTop != nil {
					tc.checkTop(t, items[0])
				}
			})
		}
	})
}

func TestListTemplates_ReadmeExcerptAndRankingSQL(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)

	t.Run("ReadmeExcerptUnderRBAC", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		user, org := seedUserOrg(t, db)
		seed := func(name, readme string) database.Template {
			tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID, Readme: readme})
			tmpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: name, ActiveVersionID: tv.ID, AgentsAllowed: true})
			require.NoError(t, db.UpdateTemplateVersionByID(ctx, database.UpdateTemplateVersionByIDParams{
				ID: tv.ID, TemplateID: uuid.NullUUID{UUID: tmpl.ID, Valid: true}, UpdatedAt: tv.UpdatedAt, Name: tv.Name, Message: tv.Message,
			}))
			return tmpl
		}
		longReadme := strings.TrimSpace(strings.Repeat("Go with Docker. ", 90))
		tWith := seed("with-readme", longReadme+"\n")
		tFM := seed("frontmatter-readme", "---\ndisplay_name: With Frontmatter\ntags: [a, b]\n---\nRouting prose for the agent.\n")
		seed("empty-readme", " \n\t\n")
		seed("frontmatter-only", "---\ndisplay_name: Only Frontmatter\n---\n")
		_ = dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "missing-version", ActiveVersionID: uuid.New(), AgentsAllowed: true})

		_, items := runListTemplates(ctx, t, chattool.ListTemplates(newAuthzDB(t, db), org.ID, chattool.ListTemplatesOptions{OwnerID: user.ID}), "{}")
		byID := map[string]map[string]any{}
		gotHas := map[string]bool{}
		for _, m := range items {
			byID[m["id"].(string)] = m
			_, gotHas[m["name"].(string)] = m["readme_excerpt"]
		}
		if diff := cmp.Diff(map[string]bool{"with-readme": true, "frontmatter-readme": true, "empty-readme": false, "frontmatter-only": false, "missing-version": false}, gotHas); diff != "" {
			t.Fatalf("readme_excerpt mismatch:\n%s", diff)
		}
		ex := []rune(byID[tWith.ID.String()]["readme_excerpt"].(string))
		require.Len(t, ex, chattool.ListTemplatesReadmeExcerptMaxRunes)
		require.Equal(t, '…', ex[len(ex)-1])
		require.Equal(t, string([]rune(longReadme)[:chattool.ListTemplatesReadmeExcerptMaxRunes-1]), string(ex[:len(ex)-1]))
		require.Equal(t, "Routing prose for the agent.", byID[tFM.ID.String()]["readme_excerpt"])
	})

	t.Run("GetTemplateRankingSignalsByOwnerID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		now := time.Now()
		user, org := seedUserOrg(t, db)
		other := dbgen.User(t, db, database.User{})
		_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: other.ID, OrganizationID: org.ID})

		used := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "used", AgentsAllowed: true})
		unused := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "unused", AgentsAllowed: true})
		activeAt, delAt := now.Add(-2*24*time.Hour), now.Add(-3*24*time.Hour)
		dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID, TemplateID: used.ID, LastUsedAt: activeAt})
		dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID, TemplateID: used.ID, LastUsedAt: delAt, Deleted: true})
		dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID, TemplateID: used.ID, LastUsedAt: now.Add(-90 * 24 * time.Hour)})
		dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: other.ID, OrganizationID: org.ID, TemplateID: used.ID, LastUsedAt: now.Add(-24 * time.Hour)})
		dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: database.PrebuildsSystemUserID, OrganizationID: org.ID, TemplateID: used.ID, LastUsedAt: now.Add(-24 * time.Hour)})

		rows, err := db.GetTemplateRankingSignalsByOwnerID(ctx, database.GetTemplateRankingSignalsByOwnerIDParams{
			TemplateIDs: []uuid.UUID{used.ID, unused.ID}, OwnerID: user.ID, OrganizationID: org.ID,
			PrebuildsUserID: database.PrebuildsSystemUserID, LookbackCutoff: now.Add(-60 * 24 * time.Hour),
		})
		require.NoError(t, err)
		byT := map[uuid.UUID]database.GetTemplateRankingSignalsByOwnerIDRow{}
		for _, r := range rows {
			byT[r.TemplateID] = r
		}
		require.Len(t, byT, 2)
		require.Equal(t, int64(1), byT[used.ID].ActiveCount)
		require.Equal(t, int64(1), byT[used.ID].DeletedRecentCount)
		require.Equal(t, int64(2), byT[used.ID].OrgDevs)
		require.True(t, byT[used.ID].LastUsedAt.Valid)
		require.WithinDuration(t, activeAt, byT[used.ID].LastUsedAt.Time, time.Microsecond)
		require.Equal(t, database.GetTemplateRankingSignalsByOwnerIDRow{TemplateID: unused.ID}, byT[unused.ID])
	})
}
