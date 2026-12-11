package codersdk_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
)

func TestParseSkillContent(t *testing.T) {
	t.Parallel()

	t.Run("ValidWithDescription", func(t *testing.T) {
		t.Parallel()

		content, err := codersdk.ParseSkillContent(
			"---\nname: my-skill\ndescription: Does a thing\n---\nUse this skill.\n",
		)

		require.NoError(t, err)
		require.Equal(t, "my-skill", content.Name)
		require.Equal(t, "Does a thing", content.Description)
		require.Equal(t, "Use this skill.", content.Body)
	})

	t.Run("ValidWithFoldedDescription", func(t *testing.T) {
		t.Parallel()

		content, err := codersdk.ParseSkillContent(strings.Join([]string{
			"---",
			"name: brainstorming",
			"description: >",
			"  Use before any creative work: features, components, functionality changes,",
			"  or behavior modifications. Turns ideas into approved designs through",
			"  collaborative dialog. Hard gate: no implementation action until the",
			"  design is presented and approved.",
			"---",
			"Use this skill.",
		}, "\n"))

		require.NoError(t, err)
		require.Equal(t, "brainstorming", content.Name)
		require.Equal(t, strings.Join([]string{
			"Use before any creative work: features, components, functionality changes,",
			"or behavior modifications. Turns ideas into approved designs through",
			"collaborative dialog. Hard gate: no implementation action until the",
			"design is presented and approved.",
		}, " "), content.Description)
		require.Equal(t, "Use this skill.", content.Body)
	})

	t.Run("ValidWithoutDescription", func(t *testing.T) {
		t.Parallel()

		content, err := codersdk.ParseSkillContent(
			"---\nname: my-skill\n---\nUse this skill.\n",
		)

		require.NoError(t, err)
		require.Equal(t, "my-skill", content.Name)
		require.Empty(t, content.Description)
		require.Equal(t, "Use this skill.", content.Body)
	})

	t.Run("MissingOpeningDelimiter", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent("name: my-skill\n---\nBody.\n")

		require.ErrorContains(t, err, "missing opening frontmatter delimiter")
	})

	t.Run("MissingClosingDelimiter", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent("---\nname: my-skill\nBody.\n")

		require.ErrorContains(t, err, "missing closing frontmatter delimiter")
	})

	t.Run("MissingName", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent(
			"---\ndescription: No name\n---\nBody.\n",
		)

		require.ErrorIs(t, err, codersdk.ErrInvalidSkillName)
		require.ErrorContains(t, err, "frontmatter must contain a 'name' field")
	})

	t.Run("NonStringName", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent(
			"---\nname: null\n---\nBody.\n",
		)

		require.ErrorIs(t, err, codersdk.ErrInvalidSkillName)
	})

	t.Run("NonKebabCaseName", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent(
			"---\nname: Not_Kebab\n---\nBody.\n",
		)

		require.ErrorIs(t, err, codersdk.ErrInvalidSkillName)
		require.ErrorContains(t, err, "Not_Kebab")
	})

	t.Run("NameTooLong", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent(skillContentForTest(
			strings.Repeat("a", codersdk.MaxSkillNameBytes+1),
			"Too long",
			"Body.",
		))

		require.ErrorIs(t, err, codersdk.ErrInvalidSkillName)
		require.ErrorContains(t, err, "maximum is 256 bytes")
	})

	t.Run("DescriptionTooLong", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent(skillContentForTest(
			"my-skill",
			strings.Repeat("a", codersdk.MaxSkillDescriptionBytes+1),
			"Body.",
		))

		require.ErrorIs(t, err, codersdk.ErrSkillDescriptionTooLarge)
		require.ErrorContains(t, err, "maximum is 4096 bytes")
	})

	t.Run("EmptyBody", func(t *testing.T) {
		t.Parallel()

		_, err := codersdk.ParseSkillContent(
			"---\nname: my-skill\n---\n\n",
		)

		require.ErrorIs(t, err, codersdk.ErrSkillBodyRequired)
		require.ErrorContains(t, err, "my-skill")
	})

	t.Run("OversizedContent", func(t *testing.T) {
		t.Parallel()

		raw := strings.Repeat("a", codersdk.MaxSkillContentBytes+1)
		_, err := codersdk.ParseSkillContent(raw)

		require.ErrorIs(t, err, codersdk.ErrSkillTooLarge)
	})
}

func skillContentForTest(name string, description string, body string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n\n" + body + "\n"
}

func TestSkillContentInvocationKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		value    string
		rejected bool
	}{
		{name: "True", value: " true"},
		{name: "False", value: " false"},
		{name: "List", value: " [true]", rejected: true},
		{name: "Map", value: " {a: b}", rejected: true},
		{name: "Empty", value: "", rejected: true},
		{name: "Anchored", value: " &on true", rejected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			content := "---\nname: my-skill\ndescription: Does a thing\ndisable-model-invocation:" + tt.value + "\n---\nBody.\n"
			want := codersdk.ParsedSkillContent{Name: "my-skill", Description: "Does a thing", Body: "Body."}

			// Servers older than the rule stored every spelling, and
			// those skills must still load.
			stored, err := codersdk.ParseStoredSkillContent(content)
			require.NoError(t, err)
			require.Equal(t, want, stored)

			uploaded, err := codersdk.ParseSkillContent(content)
			if tt.rejected {
				require.ErrorIs(t, err, codersdk.ErrSkillInvocationKeyInvalid)
				require.ErrorContains(t, err, "must be a top-level true or false")
				return
			}
			require.NoError(t, err)
			require.Equal(t, want, uploaded)
		})
	}
}

func TestSkillContentWithModelInvocable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		raw            string
		modelInvocable bool
		// want is the returned content. Empty means the frontmatter cannot
		// be edited, so raw comes back with ok false.
		want string
	}{
		{
			name:           "AgreeingContentIsUnchanged",
			raw:            "---\nname: my-skill\n---\nBody.\n",
			modelInvocable: true,
			want:           "---\nname: my-skill\n---\nBody.\n",
		},
		{
			name: "AddsKey",
			raw:  "---\nname: my-skill\ndescription: Does a thing\n---\nBody.\n",
			want: "---\ndisable-model-invocation: true\nname: my-skill\ndescription: Does a thing\n---\nBody.\n",
		},
		{
			name: "AddsKeyWithCRLFAndBOM",
			raw:  "\xef\xbb\xbf---\r\nname: my-skill\r\n---\r\nBody.\r\n",
			want: "\xef\xbb\xbf---\r\ndisable-model-invocation: true\r\nname: my-skill\r\n---\r\nBody.\r\n",
		},
		{
			name: "AddsKeyWithFirstKeyIndentation",
			raw:  "---\n# Skill.\n  name: my-skill\n  description: Does a thing\n---\nBody.\n",
			want: "---\n# Skill.\n  disable-model-invocation: true\n  name: my-skill\n  description: Does a thing\n---\nBody.\n",
		},
		{
			name:           "ReplacesTrue",
			raw:            "---\nname: my-skill\ndisable-model-invocation: true # Ask first.\ndescription: Does a thing\n---\nBody.\n",
			modelInvocable: true,
			want:           "---\nname: my-skill\ndisable-model-invocation: false # Ask first.\ndescription: Does a thing\n---\nBody.\n",
		},
		{
			name: "ReplacesFalse",
			raw:  "---\nname: my-skill\ndisable-model-invocation: false\n---\nBody.\n",
			want: "---\nname: my-skill\ndisable-model-invocation: true\n---\nBody.\n",
		},
		{
			// A second key would make the frontmatter unparsable.
			name:           "ReplacesValueOfQuotedKey",
			raw:            "---\nname: my-skill\n\"disable-model-invocation\" : true\n---\nBody.\n",
			modelInvocable: true,
			want:           "---\nname: my-skill\n\"disable-model-invocation\" : false\n---\nBody.\n",
		},
		{
			// Only YAML booleans count, so the quoted string reads as unset.
			name: "ReplacesQuotedString",
			raw:  "---\nname: my-skill\ndisable-model-invocation: \"true\"\n---\nBody.\n",
			want: "---\nname: my-skill\ndisable-model-invocation: true\n---\nBody.\n",
		},
		{
			// YAML counts columns in characters, not bytes, so the accented
			// letter before the key matters.
			name:           "ReplacesInFlowStyle",
			raw:            "---\n{name: my-skill, description: \"Caf\u00e9\", disable-model-invocation: true, license: MIT}\n---\nBody.\n",
			modelInvocable: true,
			want:           "---\n{name: my-skill, description: \"Caf\u00e9\", disable-model-invocation: false, license: MIT}\n---\nBody.\n",
		},
		{
			name: "AddsKeyInFlowStyle",
			raw:  "---\n{name: my-skill, description: Does a thing}\n---\nBody.\n",
			want: "---\n{disable-model-invocation: true, name: my-skill, description: Does a thing}\n---\nBody.\n",
		},
		{
			// A quoted value can wrap onto a line that looks like the key.
			name:           "WrappedValueIsKept",
			raw:            "---\nname: my-skill\ndescription: \"a\ndisable-model-invocation: b\nc\"\ndisable-model-invocation: true\n---\nBody.\n",
			modelInvocable: true,
			want:           "---\nname: my-skill\ndescription: \"a\ndisable-model-invocation: b\nc\"\ndisable-model-invocation: false\n---\nBody.\n",
		},
		{
			// YAML ends a line at U+2028, so the key is on its fourth line.
			name:           "UnicodeLineBreakBeforeKey",
			raw:            "---\ndescription: \"a\u2028b\"\nname: my-skill\ndisable-model-invocation: true\n---\nBody.\n",
			modelInvocable: true,
			want:           "---\ndescription: \"a\u2028b\"\nname: my-skill\ndisable-model-invocation: false\n---\nBody.\n",
		},
		{
			// The value comes from a merge, so there is no key to replace.
			// A key in the mapping itself overrides the merged one.
			name:           "MergedKeyIsOverridden",
			raw:            "---\nbase: &base {disable-model-invocation: true}\n<<: *base\nname: my-skill\n---\nBody.\n",
			modelInvocable: true,
			want:           "---\ndisable-model-invocation: false\nbase: &base {disable-model-invocation: true}\n<<: *base\nname: my-skill\n---\nBody.\n",
		},
		{
			name: "ListValueCannotBeEdited",
			raw:  "---\nname: my-skill\ndisable-model-invocation:\n  - nested\n---\nBody.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			content, ok := codersdk.SkillContentWithModelInvocable(tt.raw, tt.modelInvocable)
			if tt.want == "" {
				require.False(t, ok)
				require.Equal(t, tt.raw, content)
				return
			}
			require.True(t, ok)
			require.Equal(t, tt.want, content)

			// The edit changes nothing but the setting.
			require.Equal(t, !tt.modelInvocable, codersdk.SkillDisablesModelInvocation(content))
			before, err := codersdk.ParseStoredSkillContent(tt.raw)
			require.NoError(t, err)
			after, err := codersdk.ParseStoredSkillContent(content)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestParseSkillFrontmatter(t *testing.T) {
	t.Parallel()

	t.Run("Basic", func(t *testing.T) {
		t.Parallel()
		name, desc, body, err := codersdk.ParseSkillFrontmatter(
			"---\nname: my-skill\ndescription: Does a thing\n---\nBody text here.\n",
		)
		require.NoError(t, err)
		require.Equal(t, "my-skill", name)
		require.Equal(t, "Does a thing", desc)
		require.Equal(t, "Body text here.", body)
	})

	t.Run("QuotedValues", func(t *testing.T) {
		t.Parallel()
		name, desc, _, err := codersdk.ParseSkillFrontmatter(
			"---\nname: \"quoted-name\"\ndescription: 'single-quoted'\n---\n",
		)
		require.NoError(t, err)
		require.Equal(t, "quoted-name", name)
		require.Equal(t, "single-quoted", desc)
	})

	t.Run("EscapedDoubleQuotedValue", func(t *testing.T) {
		t.Parallel()
		_, desc, _, err := codersdk.ParseSkillFrontmatter(
			"---\nname: escaped\ndescription: \"Review \\\"critical\\\" C:\\\\paths.\"\n---\nBody\n",
		)
		require.NoError(t, err)
		require.Equal(t, "Review \"critical\" C:\\paths.", desc)
	})

	t.Run("FoldedDescription", func(t *testing.T) {
		t.Parallel()
		name, desc, body, err := codersdk.ParseSkillFrontmatter(
			strings.Join([]string{
				"---",
				"name: brainstorming",
				"description: >",
				"  Use before any creative work: features, components, functionality changes,",
				"  or behavior modifications. Turns ideas into approved designs through",
				"  collaborative dialog. Hard gate: no implementation action until the",
				"  design is presented and approved.",
				"",
				"---",
				"Use this skill.",
			}, "\n"),
		)
		require.NoError(t, err)
		require.Equal(t, "brainstorming", name)
		require.Equal(t, strings.Join([]string{
			"Use before any creative work: features, components, functionality changes,",
			"or behavior modifications. Turns ideas into approved designs through",
			"collaborative dialog. Hard gate: no implementation action until the",
			"design is presented and approved.",
		}, " "), desc)
		require.Equal(t, "Use this skill.", body)
	})

	t.Run("YAMLComments", func(t *testing.T) {
		t.Parallel()
		_, desc, _, err := codersdk.ParseSkillFrontmatter(
			"---\nname: plain-hash\ndescription: Build # test\n---\nBody\n",
		)
		require.NoError(t, err)
		require.Equal(t, "Build", desc)
	})

	t.Run("ErrorNullDescription", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := codersdk.ParseSkillFrontmatter(
			"---\nname: null-description\ndescription: null\n---\nBody\n",
		)
		require.ErrorContains(t, err, `frontmatter field "description" must be a string`)
	})

	t.Run("NoDescription", func(t *testing.T) {
		t.Parallel()
		name, desc, body, err := codersdk.ParseSkillFrontmatter(
			"---\nname: minimal\n---\nSome body.\n",
		)
		require.NoError(t, err)
		require.Equal(t, "minimal", name)
		require.Empty(t, desc)
		require.Equal(t, "Some body.", body)
	})

	t.Run("HTMLCommentsStripped", func(t *testing.T) {
		t.Parallel()
		_, _, body, err := codersdk.ParseSkillFrontmatter(
			"---\nname: strip-test\n---\nBefore <!-- hidden --> after.\n",
		)
		require.NoError(t, err)
		require.Equal(t, "Before  after.", body)
	})

	t.Run("MultilineHTMLComment", func(t *testing.T) {
		t.Parallel()
		_, _, body, err := codersdk.ParseSkillFrontmatter(
			"---\nname: multi\n---\nKeep this.\n<!--\nRemove\nall of this.\n-->\nAnd this.\n",
		)
		require.NoError(t, err)
		require.Contains(t, body, "Keep this.")
		require.Contains(t, body, "And this.")
		require.NotContains(t, body, "Remove")
	})

	t.Run("BOMPrefix", func(t *testing.T) {
		t.Parallel()
		name, _, _, err := codersdk.ParseSkillFrontmatter(
			"\xef\xbb\xbf---\nname: bom-skill\n---\n",
		)
		require.NoError(t, err)
		require.Equal(t, "bom-skill", name)
	})

	t.Run("EmptyBody", func(t *testing.T) {
		t.Parallel()
		_, _, body, err := codersdk.ParseSkillFrontmatter(
			"---\nname: nobody\ndescription: has no body\n---\n",
		)
		require.NoError(t, err)
		require.Empty(t, body)
	})

	t.Run("YAMLKeysAreCaseSensitive", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := codersdk.ParseSkillFrontmatter(
			"---\nName: upper\nDescription: Also upper\n---\n",
		)
		require.ErrorIs(t, err, codersdk.ErrSkillFrontmatterNameRequired)
	})

	t.Run("UnknownKeysIgnored", func(t *testing.T) {
		t.Parallel()
		name, _, _, err := codersdk.ParseSkillFrontmatter(
			"---\nname: test\nauthor: someone\nversion: 1.0\n---\n",
		)
		require.NoError(t, err)
		require.Equal(t, "test", name)
	})

	t.Run("ErrorMissingOpenDelimiter", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := codersdk.ParseSkillFrontmatter("no frontmatter here")
		require.ErrorContains(t, err, "missing opening frontmatter delimiter")
	})

	t.Run("ErrorMissingCloseDelimiter", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := codersdk.ParseSkillFrontmatter("---\nname: oops\n")
		require.ErrorContains(t, err, "missing closing frontmatter delimiter")
	})

	t.Run("ErrorMissingName", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := codersdk.ParseSkillFrontmatter(
			"---\ndescription: no name\n---\n",
		)
		require.ErrorIs(t, err, codersdk.ErrSkillFrontmatterNameRequired)
		require.ErrorContains(t, err, "frontmatter missing required 'name' field")
	})

	t.Run("ErrorNullName", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := codersdk.ParseSkillFrontmatter(
			"---\nname: null\n---\nBody\n",
		)
		require.ErrorIs(t, err, codersdk.ErrSkillFrontmatterNameRequired)
		require.ErrorContains(t, err, `frontmatter field "name" must be a string`)
	})

	t.Run("WhitespaceAroundDelimiters", func(t *testing.T) {
		t.Parallel()
		name, _, _, err := codersdk.ParseSkillFrontmatter(
			"  ---  \nname: spaced\n  ---  \n",
		)
		require.NoError(t, err)
		require.Equal(t, "spaced", name)
	})
}

func TestSkillDisablesModelInvocation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  bool
		// wantBoolean is whether the key holds a YAML boolean at all.
		wantBoolean bool
	}{
		{name: "True", value: "true", want: true, wantBoolean: true},
		{name: "TitleCaseTrue", value: "True", want: true, wantBoolean: true},
		{name: "Absent", value: "", want: false},
		{name: "False", value: "false", want: false, wantBoolean: true},
		{name: "QuotedTrue", value: `"true"`, want: false},
		{name: "Yes", value: "yes", want: false},
		{name: "One", value: "1", want: false},
		{name: "Null", value: "null", want: false},
		{name: "List", value: "[true]", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			key := ""
			if tt.value != "" {
				key = "disable-model-invocation: " + tt.value + "\n"
			}
			content := "---\nname: manual-only\ndescription: Runs on request\n" + key + "---\nBody text.\n"

			require.Equal(t, tt.want, codersdk.SkillDisablesModelInvocation(content))
			disabled, ok := codersdk.SkillDisableModelInvocationValue(content)
			require.Equal(t, tt.want, disabled)
			require.Equal(t, tt.wantBoolean, ok)
			name, description, body, err := codersdk.ParseSkillFrontmatter(content)
			require.NoError(t, err)
			require.Equal(t, "manual-only", name)
			require.Equal(t, "Runs on request", description)
			require.Equal(t, "Body text.", body)
		})
	}
}
