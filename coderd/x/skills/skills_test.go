package skills_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/skills"
)

func TestMergeSkills(t *testing.T) {
	t.Parallel()

	resolved := func(alias string, source skills.Source, name, description string) skills.ResolvedSkill {
		return skills.ResolvedSkill{
			Skill: skills.Skill{Name: name, Description: description, Source: source},
			Alias: alias,
		}
	}
	shared := []skills.Skill{{Name: "shared", Description: "Shared"}}

	for _, tc := range []struct {
		name                                       string
		personal, organization, project, workspace []skills.Skill
		want                                       []skills.ResolvedSkill
	}{
		{
			name:         "NonCollidingSkillsUseBareAliasesSortedByName",
			personal:     []skills.Skill{{Name: "personal-skill"}},
			organization: []skills.Skill{{Name: "org-skill"}},
			project:      []skills.Skill{{Name: "project-skill"}},
			workspace:    []skills.Skill{{Name: "workspace-skill"}},
			want: []skills.ResolvedSkill{
				resolved("org-skill", skills.SourceOrganization, "org-skill", ""),
				resolved("personal-skill", skills.SourcePersonal, "personal-skill", ""),
				resolved("project-skill", skills.SourceProject, "project-skill", ""),
				resolved("workspace-skill", skills.SourceWorkspace, "workspace-skill", ""),
			},
		},
		{
			name:      "PersonalAndWorkspaceCollide",
			personal:  shared,
			workspace: shared,
			want: []skills.ResolvedSkill{
				resolved("personal/shared", skills.SourcePersonal, "shared", "Shared"),
				resolved("workspace/shared", skills.SourceWorkspace, "shared", "Shared"),
			},
		},
		{
			name:         "PersonalAndOrganizationCollide",
			personal:     shared,
			organization: shared,
			want: []skills.ResolvedSkill{
				resolved("personal/shared", skills.SourcePersonal, "shared", "Shared"),
				resolved("org/shared", skills.SourceOrganization, "shared", "Shared"),
			},
		},
		{
			name:         "OrganizationAndWorkspaceCollide",
			organization: shared,
			workspace:    shared,
			want: []skills.ResolvedSkill{
				resolved("org/shared", skills.SourceOrganization, "shared", "Shared"),
				resolved("workspace/shared", skills.SourceWorkspace, "shared", "Shared"),
			},
		},
		{
			name:         "AllSourcesCollide",
			personal:     shared,
			organization: shared,
			project:      shared,
			workspace:    shared,
			want: []skills.ResolvedSkill{
				resolved("personal/shared", skills.SourcePersonal, "shared", "Shared"),
				resolved("org/shared", skills.SourceOrganization, "shared", "Shared"),
				resolved("project/shared", skills.SourceProject, "shared", "Shared"),
				resolved("workspace/shared", skills.SourceWorkspace, "shared", "Shared"),
			},
		},
		{
			name: "DuplicatesWithinSourceKeepFirst",
			personal: []skills.Skill{
				{Name: "duplicate-skill", Description: "First"},
				{Name: "duplicate-skill", Description: "Second"},
			},
			want: []skills.ResolvedSkill{
				resolved("duplicate-skill", skills.SourcePersonal, "duplicate-skill", "First"),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, skills.MergeSkills(
				skills.SourceSkills{Source: skills.SourcePersonal, Skills: tc.personal},
				skills.SourceSkills{Source: skills.SourceOrganization, Skills: tc.organization},
				skills.SourceSkills{Source: skills.SourceProject, Skills: tc.project},
				skills.SourceSkills{Source: skills.SourceWorkspace, Skills: tc.workspace},
			))
		})
	}
}

func TestLookup(t *testing.T) {
	t.Parallel()

	shared := []skills.Skill{{Name: "shared"}}
	merged := skills.MergeSkills(
		skills.SourceSkills{Source: skills.SourcePersonal, Skills: append([]skills.Skill{{Name: "personal-skill"}}, shared...)},
		skills.SourceSkills{Source: skills.SourceOrganization, Skills: append([]skills.Skill{{Name: "org-skill"}}, shared...)},
		skills.SourceSkills{Source: skills.SourceWorkspace, Skills: []skills.Skill{{Name: "workspace-skill"}}},
	)

	for _, tc := range []struct {
		name            string
		resolved        []skills.ResolvedSkill
		lookup          string
		wantSource      skills.Source
		wantName        string
		wantErr         error
		wantErrContains []string
	}{
		{name: "BareNameWithoutCollision", resolved: merged, lookup: "workspace-skill", wantSource: skills.SourceWorkspace, wantName: "workspace-skill"},
		{name: "QualifiedPersonalWithoutCollision", resolved: merged, lookup: "personal/personal-skill", wantSource: skills.SourcePersonal, wantName: "personal-skill"},
		{name: "QualifiedOrganizationWithoutCollision", resolved: merged, lookup: "org/org-skill", wantSource: skills.SourceOrganization, wantName: "org-skill"},
		{name: "QualifiedWorkspaceWithoutCollision", resolved: merged, lookup: "workspace/workspace-skill", wantSource: skills.SourceWorkspace, wantName: "workspace-skill"},
		{name: "QualifiedOrganizationOnCollision", resolved: merged, lookup: "org/shared", wantSource: skills.SourceOrganization, wantName: "shared"},
		{
			name:            "BareNameOnCollisionIsAmbiguous",
			resolved:        merged,
			lookup:          "shared",
			wantErr:         skills.ErrSkillAmbiguous,
			wantErrContains: []string{"personal/shared", "org/shared"},
		},
		{
			name: "BareNameFallsBackToSingleQualifiedAliasMatch",
			resolved: []skills.ResolvedSkill{{
				Skill: skills.Skill{Name: "personal-skill", Source: skills.SourcePersonal},
				Alias: "personal/personal-skill",
			}},
			lookup:     "personal-skill",
			wantSource: skills.SourcePersonal,
			wantName:   "personal-skill",
		},
		{name: "UnknownLookupReturnsNotFound", lookup: "missing-skill", wantErr: skills.ErrSkillNotFound, wantErrContains: []string{"missing-skill"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := skills.Lookup(tc.resolved, tc.lookup)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Equal(t, 1, strings.Count(err.Error(), tc.wantErr.Error()))
				for _, want := range tc.wantErrContains {
					require.ErrorContains(t, err, want)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantSource, got.Source)
			require.Equal(t, tc.wantName, got.Name)
		})
	}
}
