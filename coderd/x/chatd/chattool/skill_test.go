package chattool_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	skillspkg "github.com/coder/coder/v2/coderd/x/skills"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

func validSkillMD(name, desc string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# Instructions\n\nDo the thing.\n"
}

func lookupSkills(sources ...skillspkg.SourceSkills) func(string) (skillspkg.ResolvedSkill, error) {
	resolved := skillspkg.MergeSkills(sources...)
	return func(alias string) (skillspkg.ResolvedSkill, error) { return skillspkg.Lookup(resolved, alias) }
}

func skillSource(source skillspkg.Source, name string) skillspkg.SourceSkills {
	return skillspkg.SourceSkills{Source: source, Skills: []skillspkg.Skill{{Name: name, Source: source}}}
}

func TestFormatResolvedSkillIndex(t *testing.T) {
	t.Parallel()
	assert.Empty(t, chattool.FormatResolvedSkillIndex(nil))

	pers := chattool.FormatResolvedSkillIndex([]skillspkg.ResolvedSkill{{Skill: skillspkg.Skill{Name: "personal-review", Description: "Personal review process", Source: skillspkg.SourcePersonal}, Alias: "personal-review"}})
	assert.Contains(t, pers, "- personal-review: Personal review process")
	assert.NotContains(t, pers, "read_skill_file")
	assert.NotContains(t, pers, "qualified alias")

	ws := chattool.FormatResolvedSkillIndex([]skillspkg.ResolvedSkill{{Skill: skillspkg.Skill{Name: "deep-review", Description: "Review", Source: skillspkg.SourceWorkspace}, Alias: "deep-review"}})
	assert.Equal(t, "<available-skills>\nUse read_skill to load a skill's full instructions before following them.\nUse read_skill_file to read supporting files referenced by a workspace skill.\n\n- deep-review: Review\n</available-skills>", ws)

	mixed := chattool.FormatResolvedSkillIndex([]skillspkg.ResolvedSkill{
		{Skill: skillspkg.Skill{Name: "personal-review", Description: "Personal", Source: skillspkg.SourcePersonal}, Alias: "personal-review"},
		{Skill: skillspkg.Skill{Name: "deep-review", Description: "Workspace", Source: skillspkg.SourceWorkspace}, Alias: "deep-review"},
	})
	assert.Contains(t, mixed, "read_skill_file")
	assert.NotContains(t, mixed, "personal/personal-review")
	assert.NotContains(t, mixed, "workspace/deep-review")

	coll := chattool.FormatResolvedSkillIndex(skillspkg.MergeSkills(
		skillspkg.SourceSkills{Source: skillspkg.SourcePersonal, Skills: []skillspkg.Skill{{Name: "review", Description: "Personal"}}},
		skillspkg.SourceSkills{Source: skillspkg.SourceOrganization, Skills: []skillspkg.Skill{{Name: "review", Description: "Organization"}}},
		skillspkg.SourceSkills{Source: skillspkg.SourceWorkspace, Skills: []skillspkg.Skill{{Name: "review", Description: "Workspace"}}},
	))
	assert.Contains(t, coll, "- personal/review: Personal\n- org/review: Organization\n- workspace/review: Workspace\n")
	assert.Contains(t, coll, "\nWhen a skill is listed with a source prefix, such as personal/name, pass that qualified alias to read_skill.\n")

	atLimit := strings.Repeat("界", 1024)
	trunc := chattool.FormatResolvedSkillIndex(skillspkg.MergeSkills(skillspkg.SourceSkills{Source: skillspkg.SourcePersonal, Skills: []skillspkg.Skill{
		{Name: "at-limit", Description: atLimit},
		{Name: "over-limit", Description: atLimit + "界tail"},
		{Name: "short", Description: "Short description"},
	}}))
	assert.True(t, utf8.ValidString(trunc))
	assert.Contains(t, trunc, "- at-limit: "+atLimit+"\n")
	assert.Contains(t, trunc, "- over-limit: "+strings.Repeat("界", 1023)+"…\n")
	assert.NotContains(t, trunc, "tail")
}

func TestLoadSkillFile(t *testing.T) {
	t.Parallel()
	skill := chattool.SkillMeta{Name: "my-skill", Dir: "/work/.agents/skills/my-skill"}

	for _, tc := range []struct {
		name, path, body, wantErr string
		wantLen                   int
	}{
		{"Valid", "roles/reviewer.md", "review instructions", "", 0},
		{"OversizedTruncated", "large.txt", strings.Repeat("x", 512*1024+100), "", 512 * 1024},
		{"Traversal", "../../etc/passwd", "", "traversal", 0},
		{"Absolute", "/etc/passwd", "", "absolute", 0},
		{"Hidden", ".git/config", "", "hidden", 0},
		{"Empty", "", "", "required", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			conn := newMockConn(t)
			if tc.wantErr == "" {
				conn.EXPECT().ReadFileInRoot(gomock.Any(), skill.Dir, tc.path, int64(0), int64(512*1024+1)).
					Return(io.NopCloser(strings.NewReader(tc.body)), "text/markdown", nil)
			}
			got, err := chattool.LoadSkillFile(context.Background(), conn, skill, tc.path)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			if tc.wantLen > 0 {
				assert.Equal(t, tc.wantLen, len(got))
			} else {
				assert.Equal(t, tc.body, got)
			}
		})
	}
}

func TestReadSkillTool(t *testing.T) {
	t.Parallel()
	type skillPayload struct {
		Name string `json:"name"`
		Dir  string `json:"dir"`
	}
	wsMeta := func(name string) []chattool.SkillMeta {
		return []chattool.SkillMeta{{Name: name, Description: "test", Dir: "/work/.agents/skills/" + name, Meta: []byte(validSkillMD(name, "test"))}}
	}

	t.Run("SuccessCases", func(t *testing.T) {
		t.Parallel()
		// Pinned workspace body + LS supporting files.
		conn := newMockConn(t)
		conn.EXPECT().LS(gomock.Any(), "", gomock.Any()).Return(workspacesdk.LSResponse{Contents: []workspacesdk.LSFile{{Name: "SKILL.md"}, {Name: "helper.md"}}}, nil).Times(2)
		wsTool := chattool.ReadSkill(chattool.ReadSkillOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
			GetSkills:        func() []chattool.SkillMeta { return wsMeta("my-skill") },
			ResolveAlias:     lookupSkills(skillSource(skillspkg.SourceWorkspace, "my-skill")),
		})
		resp := runTool(t, wsTool, "read_skill", `{"name":"my-skill"}`)
		assert.False(t, resp.IsError)
		assert.Contains(t, resp.Content, "Do the thing.")
		assert.Contains(t, resp.Content, "helper.md")
		assert.Equal(t, "/work/.agents/skills/my-skill", decodeJSON[skillPayload](t, resp).Dir)

		resp = runTool(t, wsTool, "read_skill", `{"name":"workspace/my-skill"}`)
		assert.False(t, resp.IsError)
		p := decodeJSON[skillPayload](t, resp)
		assert.Equal(t, skillPayload{Name: "workspace/my-skill", Dir: "/work/.agents/skills/my-skill"}, p)

		// Unreachable workspace still serves pinned body with empty file list.
		offlineTool := chattool.ReadSkill(chattool.ReadSkillOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return nil, xerrors.New("workspace is stopped") },
			GetSkills:        func() []chattool.SkillMeta { return wsMeta("my-skill") },
			ResolveAlias:     lookupSkills(skillSource(skillspkg.SourceWorkspace, "my-skill")),
		})
		resp = runTool(t, offlineTool, "read_skill", `{"name":"my-skill"}`)
		assert.False(t, resp.IsError)
		assert.Contains(t, resp.Content, `"files":[]`)
		assert.Equal(t, "/work/.agents/skills/my-skill", decodeJSON[skillPayload](t, resp).Dir)

		// Personal skill (bare and qualified) + collision round-trip.
		var loadedName string
		conn2 := newMockConn(t)
		conn2.EXPECT().LS(gomock.Any(), "", gomock.Any()).Return(workspacesdk.LSResponse{}, nil)
		collTool := chattool.ReadSkill(chattool.ReadSkillOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn2, nil },
			GetSkills:        func() []chattool.SkillMeta { return wsMeta("deploy") },
			ResolveAlias:     lookupSkills(skillSource(skillspkg.SourcePersonal, "deploy"), skillSource(skillspkg.SourcePersonal, "solo"), skillSource(skillspkg.SourceWorkspace, "deploy")),
			LoadStoredSkillBody: func(_ context.Context, s skillspkg.Skill) (skillspkg.ParsedSkill, error) {
				loadedName = s.Name
				return skillspkg.ParsedSkill{Skill: skillspkg.Skill{Name: s.Name, Source: skillspkg.SourcePersonal}, Body: "Personal instructions."}, nil
			},
		})
		resp = runTool(t, collTool, "read_skill", `{"name":"solo"}`)
		assert.False(t, resp.IsError)
		assert.Contains(t, resp.Content, "Personal instructions.")
		assert.NotContains(t, resp.Content, `"dir"`)

		resp = runTool(t, collTool, "read_skill", `{"name":"personal/deploy"}`)
		assert.False(t, resp.IsError)
		assert.Equal(t, "personal/deploy", decodeJSON[skillPayload](t, resp).Name)
		assert.Equal(t, "deploy", loadedName)

		resp = runTool(t, collTool, "read_skill", `{"name":"workspace/deploy"}`)
		assert.False(t, resp.IsError)
		assert.Equal(t, skillPayload{Name: "workspace/deploy", Dir: "/work/.agents/skills/deploy"}, decodeJSON[skillPayload](t, resp))
	})

	t.Run("Errors", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, input string
			opts        chattool.ReadSkillOptions
			wantIn      []string
			wantNotIn   string
		}{
			{"MissingPersonal", `{"name":"missing-skill"}`, chattool.ReadSkillOptions{
				ResolveAlias: lookupSkills(skillSource(skillspkg.SourcePersonal, "missing-skill")),
				LoadStoredSkillBody: func(context.Context, skillspkg.Skill) (skillspkg.ParsedSkill, error) {
					return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
				},
			}, []string{`skill "missing-skill" not found`}, ""},
			{"LoaderErrorSanitized", `{"name":"my-skill"}`, chattool.ReadSkillOptions{
				ResolveAlias: lookupSkills(skillSource(skillspkg.SourcePersonal, "my-skill")),
				LoadStoredSkillBody: func(context.Context, skillspkg.Skill) (skillspkg.ParsedSkill, error) {
					return skillspkg.ParsedSkill{}, xerrors.New("synthetic private storage failure")
				},
			}, []string{`failed to load personal skill "my-skill"`}, "synthetic private storage failure"},
			{"ResolverErrorSanitized", `{"name":"my-skill"}`, chattool.ReadSkillOptions{
				ResolveAlias: func(string) (skillspkg.ResolvedSkill, error) {
					return skillspkg.ResolvedSkill{}, xerrors.New("synthetic private resolver failure")
				},
			}, []string{`failed to resolve skill "my-skill"`}, "synthetic private resolver failure"},
			{"Ambiguous", `{"name":"deploy"}`, chattool.ReadSkillOptions{
				ResolveAlias: lookupSkills(skillSource(skillspkg.SourcePersonal, "deploy"), skillSource(skillspkg.SourceWorkspace, "deploy")),
			}, []string{"skill lookup is ambiguous", "personal/deploy", "workspace/deploy"}, ""},
			{"Unknown", `{"name":"nonexistent"}`, chattool.ReadSkillOptions{
				GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { t.Fatal("unexpected"); return nil, nil },
				ResolveAlias:     lookupSkills(),
			}, []string{"not found"}, ""},
			{"EmptyName", `{"name":""}`, chattool.ReadSkillOptions{
				GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { t.Fatal("unexpected"); return nil, nil },
			}, []string{"required"}, ""},
		} {
			resp := runTool(t, chattool.ReadSkill(tc.opts), "read_skill", tc.input)
			assert.True(t, resp.IsError, tc.name)
			for _, w := range tc.wantIn {
				assert.Contains(t, resp.Content, w, tc.name)
			}
			if tc.wantNotIn != "" {
				assert.NotContains(t, resp.Content, tc.wantNotIn, tc.name)
			}
		}
	})
}

func TestReadSkillFileAndAliasResolverContract(t *testing.T) {
	t.Parallel()
	const maxBytes = int64(512*1024 + 1)
	hidden := []chattool.SkillMeta{{
		Name: "manual", Dir: "/work/.agents/skills/manual",
		Meta: []byte("---\nname: manual\ndescription: Manual only\ndisable-model-invocation: true\n---\nRun scripts/run.sh.\n"),
	}}
	resolveNone := func(alias string) (skillspkg.ResolvedSkill, error) {
		return skillspkg.ResolvedSkill{}, xerrors.Errorf("%q: %w", alias, skillspkg.ErrSkillNotFound)
	}

	t.Run("ReadsSupportingFiles", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		conn.EXPECT().ReadFileInRoot(gomock.Any(), "/work/.agents/skills/my-skill", "roles/reviewer.md", int64(0), maxBytes).
			Return(io.NopCloser(strings.NewReader("reviewer guide")), "text/markdown", nil)
		tool := chattool.ReadSkillFile(chattool.ReadSkillOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
			GetSkills: func() []chattool.SkillMeta {
				return []chattool.SkillMeta{{Name: "my-skill", Dir: "/work/.agents/skills/my-skill"}}
			},
			ResolveAlias: lookupSkills(skillSource(skillspkg.SourceWorkspace, "my-skill")),
		})
		resp := runTool(t, tool, "read_skill_file", `{"name":"my-skill","path":"roles/reviewer.md"}`)
		assert.False(t, resp.IsError)
		assert.Contains(t, resp.Content, "reviewer guide")

		// Model-hidden skill serves supporting files via bare & workspace-qualified names, and even when stored skills share the bare name.
		conn2 := newMockConn(t)
		conn2.EXPECT().ReadFileInRoot(gomock.Any(), "/work/.agents/skills/manual", "scripts/run.sh", int64(0), maxBytes).
			DoAndReturn(func(context.Context, string, string, int64, int64) (io.ReadCloser, string, error) {
				return io.NopCloser(strings.NewReader("echo manual")), "text/plain", nil
			}).Times(3)
		hiddenTool := chattool.ReadSkillFile(chattool.ReadSkillOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn2, nil },
			GetSkills:        func() []chattool.SkillMeta { return hidden },
			ResolveAlias:     resolveNone,
		})
		for _, name := range []string{"manual", "workspace/manual"} {
			resp := runTool(t, hiddenTool, "read_skill_file", `{"name":"`+name+`","path":"scripts/run.sh"}`)
			assert.False(t, resp.IsError, resp.Content)
			assert.Contains(t, resp.Content, "echo manual")
		}
		sharedTool := chattool.ReadSkillFile(chattool.ReadSkillOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn2, nil },
			GetSkills:        func() []chattool.SkillMeta { return hidden },
			ResolveAlias:     lookupSkills(skillSource(skillspkg.SourcePersonal, "manual"), skillSource(skillspkg.SourceOrganization, "manual")),
		})
		assert.False(t, runTool(t, sharedTool, "read_skill_file", `{"name":"manual","path":"scripts/run.sh"}`).IsError)
		resp = runTool(t, sharedTool, "read_skill_file", `{"name":"personal/manual","path":"scripts/run.sh"}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "not supported for personal skills")

		// Listed skill serves a supporting file whose own frontmatter sets disable-model-invocation.
		conn3 := newMockConn(t)
		conn3.EXPECT().ReadFileInRoot(gomock.Any(), "/work/.agents/skills/auto-helper", "example-skill.md", int64(0), maxBytes).
			Return(io.NopCloser(strings.NewReader("---\nname: example\ndisable-model-invocation: true\n---\nCodeword.\n")), "text/markdown", nil)
		listedTool := chattool.ReadSkillFile(chattool.ReadSkillOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn3, nil },
			GetSkills: func() []chattool.SkillMeta {
				return []chattool.SkillMeta{{Name: "auto-helper", Dir: "/work/.agents/skills/auto-helper", Meta: []byte(validSkillMD("auto-helper", "Listed"))}}
			},
			ResolveAlias: lookupSkills(skillSource(skillspkg.SourceWorkspace, "auto-helper")),
		})
		resp = runTool(t, listedTool, "read_skill_file", `{"name":"auto-helper","path":"example-skill.md"}`)
		assert.False(t, resp.IsError)
		assert.Contains(t, resp.Content, "Codeword.")
	})

	t.Run("ErrorsAndRewrites", func(t *testing.T) {
		t.Parallel()
		forbidConn := func(context.Context) (workspacesdk.AgentConn, error) { t.Fatal("unexpected"); return nil, nil }
		for _, tc := range []struct {
			name, input string
			opts        chattool.ReadSkillOptions
			wantIn      []string
		}{
			{"PersonalUnsupported", `{"name":"my-skill","path":"helper.md"}`, chattool.ReadSkillOptions{ResolveAlias: lookupSkills(skillSource(skillspkg.SourcePersonal, "my-skill"))}, []string{"not supported for personal skills"}},
			{"Ambiguous", `{"name":"deploy","path":"helper.md"}`, chattool.ReadSkillOptions{ResolveAlias: lookupSkills(skillSource(skillspkg.SourcePersonal, "deploy"), skillSource(skillspkg.SourceWorkspace, "deploy"))}, []string{"skill lookup is ambiguous", "personal/deploy", "workspace/deploy"}},
			{"Traversal", `{"name":"my-skill","path":"../../etc/passwd"}`, chattool.ReadSkillOptions{GetWorkspaceConn: forbidConn, GetSkills: func() []chattool.SkillMeta {
				return []chattool.SkillMeta{{Name: "my-skill", Dir: "/work/.agents/skills/my-skill"}}
			}, ResolveAlias: lookupSkills(skillSource(skillspkg.SourceWorkspace, "my-skill"))}, []string{"traversal"}},
			{"HiddenRefusesSKILLmd", `{"name":"workspace/manual","path":"SKILL.md"}`, chattool.ReadSkillOptions{GetWorkspaceConn: forbidConn, GetSkills: func() []chattool.SkillMeta { return hidden }, ResolveAlias: resolveNone}, []string{"cannot be read with read_skill_file"}},
			{"HiddenRefusesLowerSkillMd", `{"name":"workspace/manual","path":"skill.md"}`, chattool.ReadSkillOptions{GetWorkspaceConn: forbidConn, GetSkills: func() []chattool.SkillMeta { return hidden }, ResolveAlias: resolveNone}, []string{"cannot be read with read_skill_file"}},
			{"HiddenRefusesTrailingSlash", `{"name":"workspace/manual","path":"SKILL.md/"}`, chattool.ReadSkillOptions{GetWorkspaceConn: forbidConn, GetSkills: func() []chattool.SkillMeta { return hidden }, ResolveAlias: resolveNone}, []string{"cannot be read with read_skill_file"}},
		} {
			resp := runTool(t, chattool.ReadSkillFile(tc.opts), "read_skill_file", tc.input)
			assert.True(t, resp.IsError, tc.name)
			for _, w := range tc.wantIn {
				assert.Contains(t, resp.Content, w, tc.name)
			}
		}

		escape := codersdk.NewTestError(http.StatusBadRequest, http.MethodGet, "http://agent/api/v0/read-file?root=%2Fsecret")
		escape.Message = "openat refs.md: path escapes from parent"
		outdated := codersdk.NewTestError(http.StatusBadRequest, http.MethodGet, "http://agent/api/v0/read-file?root=%2Fsecret")
		outdated.Message = "Query parameters have invalid values."
		outdated.Validations = []codersdk.ValidationError{{Field: "root", Detail: `"root" is not a valid query param`}}
		for _, tc := range []struct {
			name string
			err  error
			want string
		}{
			{"RawRefusal", xerrors.New("openat refs.md: path escapes from parent"), "read skill file: openat refs.md: path escapes from parent"},
			{"SDKRefusal", escape, "read skill file: openat refs.md: path escapes from parent"},
			{"OutdatedAgent", outdated, "read skill file: the workspace agent is outdated; restart the workspace to read skill files"},
		} {
			conn := newMockConn(t)
			conn.EXPECT().ReadFileInRoot(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, "", tc.err)
			tool := chattool.ReadSkillFile(chattool.ReadSkillOptions{
				GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
				GetSkills: func() []chattool.SkillMeta {
					return []chattool.SkillMeta{{Name: "my-skill", Dir: "/work/.agents/skills/my-skill"}}
				},
				ResolveAlias: lookupSkills(skillSource(skillspkg.SourceWorkspace, "my-skill")),
			})
			resp := runTool(t, tool, "read_skill_file", `{"name":"my-skill","path":"refs.md"}`)
			assert.True(t, resp.IsError, tc.name)
			assert.Equal(t, tc.want, resp.Content, tc.name)
		}

		// Both tools require ResolveAlias.
		noResOpts := chattool.ReadSkillOptions{GetSkills: func() []chattool.SkillMeta {
			return []chattool.SkillMeta{{Name: "my-skill", Meta: []byte(validSkillMD("my-skill", "test"))}}
		}}
		for _, tl := range []fantasy.AgentTool{chattool.ReadSkill(noResOpts), chattool.ReadSkillFile(noResOpts)} {
			resp := runTool(t, tl, tl.Info().Name, `{"name":"my-skill","path":"helper.md"}`)
			assert.True(t, resp.IsError)
			assert.Contains(t, resp.Content, "skill alias resolver is not configured")
		}
	})
}
