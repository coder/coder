package chattool_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/dynamicparameters"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestReadTemplate_PresetsAndReadme(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})

	readResult := func(t *testing.T, tmplID uuid.UUID) map[string]any {
		t.Helper()
		tool := chattool.ReadTemplate(db, org.ID, chattool.ReadTemplateOptions{OwnerID: user.ID})
		resp := runToolCtx(testutil.Context(t, testutil.WaitShort), t, tool, "read_template", `{"template_id":"`+tmplID.String()+`"}`)
		require.False(t, resp.IsError, resp.Content)
		return decodeJSON[map[string]any](t, resp)
	}

	t.Run("IncludesPresetsAndNoPresets", func(t *testing.T) {
		t.Parallel()
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID})
		tmpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, ActiveVersionID: tv.ID, AgentsAllowed: true})
		preset := dbgen.Preset(t, db, database.InsertPresetParams{
			TemplateVersionID: tv.ID, Name: "us-east-large", IsDefault: true, Description: "US East large instance",
			Icon: "/icon/us.png", DesiredInstances: sql.NullInt32{Int32: 3, Valid: true},
		})
		_ = dbgen.PresetParameter(t, db, database.InsertPresetParametersParams{
			TemplateVersionPresetID: preset.ID, Names: []string{"region", "instance_type"}, Values: []string{"us-east", "large"},
		})
		_ = dbgen.Preset(t, db, database.InsertPresetParams{TemplateVersionID: tv.ID, Name: "empty-preset"})

		res := readResult(t, tmpl.ID)
		require.Equal(t, tmpl.ID.String(), res["template"].(map[string]any)["id"])
		presets := res["presets"].([]any)
		require.Len(t, presets, 2)
		byName := map[string]map[string]any{}
		for _, p := range presets {
			pm := p.(map[string]any)
			byName[pm["name"].(string)] = pm
		}
		full := byName["us-east-large"]
		require.Equal(t, preset.ID.String(), full["id"])
		require.Equal(t, true, full["default"])
		require.Equal(t, "US East large instance", full["description"])
		require.Equal(t, "/icon/us.png", full["icon"])
		require.EqualValues(t, 3, full["desired_prebuild_instances"])
		pmap := map[string]string{}
		for _, pp := range full["parameters"].([]any) {
			ppm := pp.(map[string]any)
			pmap[ppm["name"].(string)] = ppm["value"].(string)
		}
		require.Equal(t, map[string]string{"region": "us-east", "instance_type": "large"}, pmap)

		empty := byName["empty-preset"]
		require.Equal(t, false, empty["default"])
		for _, k := range []string{"description", "icon", "desired_prebuild_instances"} {
			require.NotContains(t, empty, k)
		}
		require.Empty(t, empty["parameters"].([]any))

		tv2 := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID})
		tmpl2 := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, ActiveVersionID: tv2.ID, AgentsAllowed: true})
		require.NotContains(t, readResult(t, tmpl2.ID), "presets")
	})

	t.Run("Readme", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, readme string
			missingVer   bool
			want         string
			checkTrunc   bool
		}{
			{"Surfaced", "---\ndescription: Go template.\n---\n# Title\n\nUse Docker.\n", false, "Title\nUse Docker.", false},
			{"EmptyOmitsField", " \n\t\n", false, "", false},
			{"NotTruncatedUnderCap", "# Title\n\n" + strings.Repeat("x", 3000), false, "Title\n" + strings.Repeat("x", 3000), false},
			{"DropsImagesKeepsCode", "# Setup\n\n![diagram](./a.svg)\n\nRun the installer.\n\n```sh\nmake build\n```\n\nDone.\n", false, "Setup\nRun the installer.\nmake build\nDone.", false},
			{"TruncatedOverCap", strings.Repeat("x", 9000), false, "", true},
			{"MissingVersionOmitsField", "", true, "", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				verID := uuid.New()
				if !tc.missingVer {
					verID = dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID, Readme: tc.readme}).ID
				}
				tmpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, ActiveVersionID: verID, AgentsAllowed: true})
				info := readResult(t, tmpl.ID)["template"].(map[string]any)
				if tc.checkTrunc {
					gotRunes := []rune(info["readme"].(string))
					require.Len(t, gotRunes, chattool.ReadTemplateReadmeMaxRunes)
					require.Equal(t, '…', gotRunes[len(gotRunes)-1])
					return
				}
				if tc.want == "" {
					require.NotContains(t, info, "readme")
					return
				}
				require.Equal(t, tc.want, info["readme"])
			})
		}
	})
}

func TestReadTemplate_OwnerEvaluatedParameters(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})

	newTmpl := func(t *testing.T, seed database.Template, rows ...database.TemplateVersionParameter) database.Template {
		t.Helper()
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID})
		seed.OrganizationID, seed.CreatedBy, seed.ActiveVersionID, seed.AgentsAllowed = org.ID, user.ID, tv.ID, true
		tmpl := dbgen.Template(t, db, seed)
		for _, r := range rows {
			r.TemplateVersionID = tv.ID
			_ = dbgen.TemplateVersionParameter(t, db, r)
		}
		return tmpl
	}
	regionRow := database.TemplateVersionParameter{
		Name: "Region", Type: "string", DefaultValue: "us-pittsburgh",
		Options: json.RawMessage(`[{"name":"Pittsburgh","value":"us-pittsburgh"},{"name":"Falkenstein","value":"eu-helsinki"}]`),
	}
	tmpl := newTmpl(t, database.Template{}, regionRow)

	regex := "^[a-z-]+$"
	emptyValErr := codersdk.FriendlyDiagnostic{Severity: codersdk.DiagnosticSeverityError, Summary: "Invalid parameter value according to 'validation' block", Detail: `lowercase only (value "" does not match "^[a-z-]+$")`}
	ownerRendered := []codersdk.PreviewParameter{{
		PreviewParameterData: codersdk.PreviewParameterData{
			Name: "Region", Type: codersdk.OptionTypeString, FormType: codersdk.ParameterFormTypeRadio,
			DefaultValue: codersdk.NullHCLString{Value: "eu-helsinki", Valid: true},
			Options: []codersdk.PreviewParameterOption{
				{Name: "Pittsburgh", Value: codersdk.NullHCLString{Value: "us-pittsburgh", Valid: true}},
				{Name: "Falkenstein", Value: codersdk.NullHCLString{Value: "eu-helsinki", Valid: true}},
			},
			Validations: []codersdk.PreviewParameterValidation{{Regex: &regex}},
		},
		Value: codersdk.NullHCLString{Value: "eu-helsinki", Valid: true},
	}}

	readAll := func(t *testing.T, tmplID uuid.UUID, render chattool.RenderTemplateParametersFn) (map[string]map[string]any, string) {
		t.Helper()
		tool := chattool.ReadTemplate(db, org.ID, chattool.ReadTemplateOptions{OwnerID: user.ID, RenderParameters: render, Logger: slogtest.Make(t, nil)})
		resp := runToolCtx(testutil.Context(t, testutil.WaitShort), t, tool, "read_template", `{"template_id":"`+tmplID.String()+`"}`)
		require.False(t, resp.IsError, resp.Content)
		res := decodeJSON[struct {
			Parameters []map[string]any `json:"parameters"`
			Note       string           `json:"parameters_note"`
		}](t, resp)
		byName := make(map[string]map[string]any, len(res.Parameters))
		for _, p := range res.Parameters {
			byName[p["name"].(string)] = p
		}
		require.Len(t, byName, len(res.Parameters))
		return byName, res.Note
	}
	readRegion := func(t *testing.T, render chattool.RenderTemplateParametersFn) (map[string]any, string) {
		t.Helper()
		params, note := readAll(t, tmpl.ID, render)
		require.Len(t, params, 1)
		return params["Region"], note
	}
	renderStatic := func(params ...codersdk.PreviewParameter) chattool.RenderTemplateParametersFn {
		return func(context.Context, uuid.UUID, uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
			return params, nil, nil
		}
	}

	t.Run("SingleParameterCases", func(t *testing.T) {
		t.Parallel()
		broken := ownerRendered[0]
		broken.DefaultValue, broken.Value = codersdk.NullHCLString{Value: "not-an-option", Valid: true}, codersdk.NullHCLString{}
		broken.Diagnostics = []codersdk.FriendlyDiagnostic{{Severity: codersdk.DiagnosticSeverityError, Summary: "Value must be a valid option", Detail: "not-an-option is not one of the options"}}

		unknown := ownerRendered[0]
		unknown.DefaultValue, unknown.Value, unknown.Diagnostics = codersdk.NullHCLString{}, codersdk.NullHCLString{}, []codersdk.FriendlyDiagnostic{emptyValErr}

		unknownOpt := ownerRendered[0]
		unknownOpt.Options = []codersdk.PreviewParameterOption{
			{Name: "Pittsburgh", Value: codersdk.NullHCLString{Value: "us-pittsburgh", Valid: true}},
			{Name: "Native (" + user.Username + ")", Value: codersdk.NullHCLString{}},
		}
		unknownOpt.Diagnostics = []codersdk.FriendlyDiagnostic{{Severity: codersdk.DiagnosticSeverityError, Summary: "Parameter contains 1 invalid options", Detail: "cannot be resolved"}}

		for _, tc := range []struct {
			name   string
			render chattool.RenderTemplateParametersFn
			check  func(t *testing.T, r map[string]any, note string)
		}{
			{"OwnerDefaultsWin", func(_ context.Context, ownerID, versionID uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
				require.Equal(t, user.ID, ownerID)
				require.Equal(t, tmpl.ActiveVersionID, versionID)
				return ownerRendered, []codersdk.FriendlyDiagnostic{{Severity: codersdk.DiagnosticSeverityWarning, Summary: "ignored"}}, nil
			}, func(t *testing.T, r map[string]any, note string) {
				require.Equal(t, "eu-helsinki", r["default"])
				require.Equal(t, false, r["mutable"])
				require.Equal(t, "radio", r["form_type"])
				require.Equal(t, regex, r["validation_regex"])
				require.Len(t, r["options"].([]any), 2)
				require.NotContains(t, r, "default_note")
				for _, s := range []string{"values a build for this workspace owner uses", "omits every parameter", "re-evaluated against the values passed to create_workspace", "no preset applies"} {
					require.Contains(t, note, s)
				}
			}},
			{"ParameterError", renderStatic(broken), func(t *testing.T, r map[string]any, note string) {
				require.NotContains(t, r, "default")
				require.Equal(t, `Value must be a valid option: not-an-option is not one of the options; the evaluated default "not-an-option" cannot be used, pass a value explicitly`, r["error"])
				require.Contains(t, note, "values a build for this workspace owner uses")
			}},
			{"RenderErrorFallsBack", func(context.Context, uuid.UUID, uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
				return nil, nil, xerrors.New("boom")
			}, func(t *testing.T, r map[string]any, note string) {
				require.Equal(t, "us-pittsburgh", r["default"])
				require.Contains(t, note, "recorded at template import")
			}},
			{"ErrorDiagnosticFallsBack", func(context.Context, uuid.UUID, uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
				return ownerRendered, []codersdk.FriendlyDiagnostic{{Severity: codersdk.DiagnosticSeverityError, Summary: "bad template"}}, nil
			}, func(t *testing.T, r map[string]any, note string) {
				require.Equal(t, "us-pittsburgh", r["default"])
				require.Contains(t, note, "recorded at template import")
			}},
			{"NotReadyReportsImporting", func(context.Context, uuid.UUID, uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
				return nil, nil, xerrors.Errorf("prepare: %w", dynamicparameters.ErrTemplateVersionNotReady)
			}, func(t *testing.T, r map[string]any, note string) {
				require.Equal(t, "us-pittsburgh", r["default"])
				require.Contains(t, note, "still importing")
			}},
			{"UnresolvedDefaultNotFilled", renderStatic(unknown), func(t *testing.T, r map[string]any, note string) {
				require.NotContains(t, r, "default")
				require.Contains(t, r["default_note"], "no default could be evaluated")
				require.NotContains(t, r, "error")
				require.Contains(t, note, "values a build for this workspace owner uses")
			}},
			{"UnknownOptionValuesOmitted", renderStatic(unknownOpt), func(t *testing.T, r map[string]any, _ string) {
				require.Contains(t, r["error"], "invalid options")
				opts := r["options"].([]any)
				require.Len(t, opts, 1)
				require.Equal(t, "us-pittsburgh", opts[0].(map[string]any)["value"])
			}},
			{"NoRendererUsesImportDefaults", nil, func(t *testing.T, r map[string]any, note string) {
				require.Equal(t, "us-pittsburgh", r["default"])
				require.Contains(t, note, "recorded at template import")
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r, note := readRegion(t, tc.render)
				tc.check(t, r, note)
			})
		}
	})

	t.Run("RequiredWithoutValueIsNotAnError", func(t *testing.T) {
		t.Parallel()
		req := codersdk.PreviewParameter{
			PreviewParameterData: codersdk.PreviewParameterData{Name: "Region", Type: codersdk.OptionTypeString, Required: true, Mutable: true, Validations: []codersdk.PreviewParameterValidation{{Regex: &regex}}},
			Diagnostics:          []codersdk.FriendlyDiagnostic{emptyValErr, {Severity: codersdk.DiagnosticSeverityError, Summary: "Required parameter not provided", Extra: codersdk.DiagnosticExtra{Code: "required"}}},
		}
		stat := req
		stat.DefaultValue, stat.Diagnostics = codersdk.NullHCLString{Valid: true}, []codersdk.FriendlyDiagnostic{emptyValErr}
		for _, rendered := range []codersdk.PreviewParameter{req, stat} {
			r, note := readRegion(t, renderStatic(rendered))
			require.Equal(t, true, r["required"])
			require.NotContains(t, r, "default")
			require.NotContains(t, r, "error")
			require.Equal(t, regex, r["validation_regex"])
			require.Contains(t, note, "values a build for this workspace owner uses")
		}
	})

	t.Run("LoggingAndSpecialFlows", func(t *testing.T) {
		t.Parallel()
		call := fantasy.ToolCall{ID: "call-owner", Name: "read_template", Input: `{"template_id":"` + tmpl.ID.String() + `"}`}
		isWarn := func(e slog.SinkEntry) bool { return e.Level == slog.LevelWarn }

		// Fallback log omits diagnostic text and uses unique field names.
		const ownerKey = "ssh-ed25519 AAAAOWNERKEY"
		sink := testutil.NewFakeSink(t)
		tool := chattool.ReadTemplate(db, org.ID, chattool.ReadTemplateOptions{
			OwnerID: user.ID, Logger: sink.Logger(),
			RenderParameters: func(context.Context, uuid.UUID, uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
				return nil, []codersdk.FriendlyDiagnostic{
					{Severity: codersdk.DiagnosticSeverityError, Summary: `Found 2 duplicate parameters with name "` + ownerKey + `"`},
					{Severity: codersdk.DiagnosticSeverityError, Summary: "Invalid type", Detail: ownerKey},
				}, nil
			},
		})
		_, err := tool.Run(testutil.Context(t, testutil.WaitShort), call)
		require.NoError(t, err)
		warns := sink.Entries(isWarn)
		require.Len(t, warns, 1)
		require.NotContains(t, fmt.Sprintf("%+v", warns[0]), ownerKey)
		seen := map[string]struct{}{}
		for _, f := range warns[0].Fields {
			require.NotContains(t, seen, f.Name)
			seen[f.Name] = struct{}{}
		}

		// Canceled render does not warn.
		ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitShort))
		defer cancel()
		sink2 := testutil.NewFakeSink(t)
		tool2 := chattool.ReadTemplate(db, org.ID, chattool.ReadTemplateOptions{
			OwnerID: user.ID, Logger: sink2.Logger(),
			RenderParameters: func(ctx context.Context, _, _ uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
				cancel()
				return nil, nil, ctx.Err()
			},
		})
		_, err = tool2.Run(ctx, call)
		require.NoError(t, err)
		require.Empty(t, sink2.Entries(isWarn))

		// Classic flow skips owner evaluation.
		classic := newTmpl(t, database.Template{UseClassicParameterFlow: true}, regionRow)
		params, note := readAll(t, classic.ID, func(context.Context, uuid.UUID, uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
			t.Fatal("renderer must not run for classic-flow templates")
			return nil, nil, nil
		})
		require.Equal(t, "us-pittsburgh", params["Region"]["default"])
		require.Contains(t, note, "values a build for this workspace owner uses")

		// Incomplete render recovers module/unrendered parameters with caveat.
		withMod := newTmpl(t, database.Template{}, regionRow, database.TemplateVersionParameter{Name: "jetbrains_ide", Type: "string", DefaultValue: "GO"})
		_, err = db.InsertTemplateVersionParameter(testutil.Context(t, testutil.WaitShort), database.InsertTemplateVersionParameterParams{
			TemplateVersionID: withMod.ActiveVersionID, Name: "admin_only", Type: "string", Required: true, Options: json.RawMessage("[]"),
		})
		require.NoError(t, err)
		params, note = readAll(t, withMod.ID, func(context.Context, uuid.UUID, uuid.UUID) ([]codersdk.PreviewParameter, []codersdk.FriendlyDiagnostic, error) {
			return ownerRendered, []codersdk.FriendlyDiagnostic{{Severity: codersdk.DiagnosticSeverityWarning, Summary: "Module not loaded", Extra: codersdk.DiagnosticExtra{Code: "module_not_loaded"}}}, nil
		})
		require.Len(t, params, 3)
		require.Equal(t, "eu-helsinki", params["Region"]["default"])
		require.NotContains(t, params["Region"], "note")
		require.Equal(t, "GO", params["jetbrains_ide"]["default"])
		require.Contains(t, params["jetbrains_ide"]["note"], "may not apply to this owner")
		require.Equal(t, true, params["admin_only"]["required"])
		require.Contains(t, params["admin_only"]["note"], "may not apply to this owner")
		require.Contains(t, note, "values a build for this workspace owner uses")

		// Validation bounds are not filled from import rows.
		constrained := database.TemplateVersionParameter{Name: "cpu", Type: "number", DefaultValue: "4", ValidationMin: sql.NullInt32{Int32: 2, Valid: true}, ValidationMax: sql.NullInt32{Int32: 16, Valid: true}}
		withVal := newTmpl(t, database.Template{}, constrained)
		maxCPU := int64(16)
		params, _ = readAll(t, withVal.ID, renderStatic(codersdk.PreviewParameter{
			PreviewParameterData: codersdk.PreviewParameterData{Name: "cpu", Type: codersdk.OptionTypeNumber, Mutable: true, DefaultValue: codersdk.NullHCLString{Value: "4", Valid: true}, Validations: []codersdk.PreviewParameterValidation{{Max: &maxCPU}}},
			Value:                codersdk.NullHCLString{Value: "4", Valid: true},
		}))
		require.Equal(t, "4", params["cpu"]["default"])
		require.EqualValues(t, 16, params["cpu"]["validation_max"])
		require.NotContains(t, params["cpu"], "validation_min")
		require.NotContains(t, params["cpu"], "default_note")
	})
}
