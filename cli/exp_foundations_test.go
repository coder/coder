package cli_test

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

// foundationMainTF is a root module that the foundation archive validation
// accepts. It calls a local module to cover packaging of nested modules.
const foundationMainTF = `module "network" {
  source = "./modules/network"
}

output "cidr" {
  value = module.network.cidr
}
`

const foundationModuleTF = `output "cidr" {
  value = "10.0.0.0/8"
}
`

type foundationsCLITestEnv struct {
	client *codersdk.Client
	exp    *codersdk.ExperimentalClient
	db     database.Store
	owner  codersdk.CreateFirstUserResponse
}

func newFoundationsCLITestEnv(t *testing.T) foundationsCLITestEnv {
	t.Helper()
	// Seed data directly in the database, bypassing dbauthz, which
	// coderdtest.NewWithDatabase would return.
	db, pubsub := dbtestutil.NewDB(t)
	client := coderdtest.New(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   pubsub,
		IncludeProvisionerDaemon: true,
		DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
			dv.Experiments = []string{string(codersdk.ExperimentFoundations)}
		}),
	})
	owner := coderdtest.CreateFirstUser(t, client)
	return foundationsCLITestEnv{
		client: client,
		exp:    codersdk.NewExperimentalClient(client),
		db:     db,
		owner:  owner,
	}
}

// run runs a CLI command as the owner and returns its stdout and stderr.
func (e foundationsCLITestEnv) run(t *testing.T, args ...string) (stdout string, stderr string, err error) {
	t.Helper()
	inv, root := clitest.New(t, args...)
	clitest.SetupConfig(t, e.client, root)
	var outBuf, errBuf bytes.Buffer
	inv.Stdout = &outBuf
	inv.Stderr = &errBuf
	err = inv.WithContext(testutil.Context(t, testutil.WaitLong)).Run()
	return outBuf.String(), errBuf.String(), err
}

func (e foundationsCLITestEnv) runFoundations(t *testing.T, args ...string) (stdout string, stderr string, err error) {
	t.Helper()
	return e.run(t, append([]string{"exp", "foundations"}, args...)...)
}

// createFoundation creates a foundation with one version through the API.
func (e foundationsCLITestEnv) createFoundation(t *testing.T, mutators ...func(*codersdk.CreateFoundationRequest)) codersdk.Foundation {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	upload, err := e.client.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(t, map[string]string{
		"main.tf":                    foundationMainTF,
		"modules/network/outputs.tf": foundationModuleTF,
	})))
	require.NoError(t, err)
	req := codersdk.CreateFoundationRequest{
		Name:   testutil.GetRandomNameHyphenated(t),
		FileID: upload.ID,
	}
	for _, mutate := range mutators {
		mutate(&req)
	}
	foundation, err := e.exp.CreateFoundation(ctx, e.owner.OrganizationID, req)
	require.NoError(t, err)
	return foundation
}

func (e foundationsCLITestEnv) foundation(t *testing.T, id uuid.UUID) codersdk.Foundation {
	t.Helper()
	foundation, err := e.exp.Foundation(testutil.Context(t, testutil.WaitLong), id)
	require.NoError(t, err)
	return foundation
}

func (e foundationsCLITestEnv) foundationByName(t *testing.T, name string) codersdk.Foundation {
	t.Helper()
	foundations, err := e.exp.Foundations(testutil.Context(t, testutil.WaitLong), e.owner.OrganizationID)
	require.NoError(t, err)
	for _, foundation := range foundations {
		if foundation.Name == name {
			return foundation
		}
	}
	t.Fatalf("foundation %q not found", name)
	return codersdk.Foundation{}
}

func (e foundationsCLITestEnv) template(t *testing.T) codersdk.Template {
	t.Helper()
	version := coderdtest.CreateTemplateVersion(t, e.client, e.owner.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, e.client, version.ID)
	return coderdtest.CreateTemplate(t, e.client, e.owner.OrganizationID, version.ID)
}

// requireNoFoundationBuilds asserts that no Plan, Apply, or Destroy was
// started for the foundation.
func (e foundationsCLITestEnv) requireNoFoundationBuilds(t *testing.T, foundationID uuid.UUID) {
	t.Helper()
	builds, err := e.exp.FoundationBuilds(testutil.Context(t, testutil.WaitLong), foundationID, codersdk.Pagination{})
	require.NoError(t, err)
	require.Empty(t, builds)
}

// publishFoundationSnapshot completes an Apply of the foundation that
// publishes the given outputs as its current snapshot.
func publishFoundationSnapshot(t *testing.T, db database.Store, foundationID uuid.UUID, seed database.FoundationOutputSnapshot) uuid.UUID {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)

	build := dbgen.FoundationBuild(t, db, database.FoundationBuild{
		FoundationID: foundationID,
		Action:       database.FoundationBuildActionApply,
	})
	seed.FoundationID = foundationID
	seed.BuildID = build.ID
	snapshot := dbgen.FoundationOutputSnapshot(t, db, seed)
	_, err := db.AcquireFoundationBuildFence(ctx, database.AcquireFoundationBuildFenceParams{
		FoundationID: foundationID,
		BuildID:      build.ID,
	})
	require.NoError(t, err)
	_, err = db.CompleteFoundationBuild(ctx, database.CompleteFoundationBuildParams{
		FoundationID:     foundationID,
		BuildID:          build.ID,
		Status:           database.FoundationStatusApplied,
		StateBuildID:     uuid.NullUUID{UUID: build.ID, Valid: true},
		OutputSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
	})
	require.NoError(t, err)
	return snapshot.ID
}

// writeFoundationDir writes files, keyed by slash separated paths, into a
// new directory.
func writeFoundationDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	return dir
}

// archiveFiles lists the regular files in a tar archive.
func archiveFiles(t *testing.T, data []byte) []string {
	t.Helper()
	var names []string
	reader := tar.NewReader(bytes.NewReader(data))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		require.NoError(t, err)
		if header.Typeflag == tar.TypeReg {
			names = append(names, header.Name)
		}
	}
}

func TestExpFoundations(t *testing.T) {
	t.Parallel()

	env := newFoundationsCLITestEnv(t)

	t.Run("List", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t, func(req *codersdk.CreateFoundationRequest) {
			req.DisplayName = "Shared Network"
		})
		template := env.template(t)
		_, err := env.exp.UpdateTemplateFoundation(ctx, template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: f.ID})
		require.NoError(t, err)
		require.NotNil(t, f.LatestVersionID)
		version, err := env.exp.FoundationVersion(ctx, f.ID, *f.LatestVersionID)
		require.NoError(t, err)

		stdout, _, err := env.runFoundations(t, "list")
		require.NoError(t, err)
		require.Contains(t, stdout, "LATEST VERSION")
		require.Contains(t, stdout, "ATTACHED TEMPLATES")
		require.Contains(t, stdout, f.Name)
		require.Contains(t, stdout, "Shared Network")
		require.Contains(t, stdout, string(codersdk.FoundationStatusNeverApplied))
		require.Contains(t, stdout, version.Name)

		stdout, _, err = env.runFoundations(t, "list", "-o", "json")
		require.NoError(t, err)
		var foundations []codersdk.Foundation
		require.NoError(t, json.Unmarshal([]byte(stdout), &foundations))
		var got *codersdk.Foundation
		for i := range foundations {
			if foundations[i].ID == f.ID {
				got = &foundations[i]
			}
		}
		require.NotNil(t, got, "foundation missing from JSON output")
		require.Equal(t, f.Name, got.Name)
		require.Equal(t, f.LatestVersionID, got.LatestVersionID)
		require.Len(t, got.Templates, 1)
		require.Equal(t, template.ID, got.Templates[0].ID)
		require.True(t, got.Templates[0].Associated)
	})

	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()
		// A foundation in another organization is not found by name.
		otherOrg := dbgen.Organization(t, env.db, database.Organization{})
		other := dbgen.Foundation(t, env.db, database.Foundation{
			OrganizationID: otherOrg.ID,
			Name:           testutil.GetRandomNameHyphenated(t),
			CreatedBy:      env.owner.UserID,
		})

		for _, args := range [][]string{
			{"outputs", other.Name},
			{"edit", other.Name, "--display-name", "Renamed"},
			{"push", other.Name, "--directory", t.TempDir(), "--yes"},
			{"attach", other.Name, "some-template"},
		} {
			_, _, err := env.runFoundations(t, args...)
			require.ErrorContains(t, err, `foundation "`+other.Name+`" not found in organization`, "args: %v", args)
		}
	})

	t.Run("CreateWithNestedModule", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		name := testutil.GetRandomNameHyphenated(t)
		dir := writeFoundationDir(t, map[string]string{
			"main.tf":                         foundationMainTF,
			"modules/network/outputs.tf":      foundationModuleTF,
			".terraform.lock.hcl":             "# Provider locks.\n",
			".terraform/modules/modules.json": `{"Modules":[]}`,
			"terraform.tfstate":               "{}",
		})

		stdout, _, err := env.runFoundations(t, "create", name,
			"--directory", dir,
			"--display-name", "Network",
			"--description", "Shared network",
			"--provisioner-tag", "env=prod",
			"--yes",
		)
		require.NoError(t, err)
		require.Contains(t, stdout, "No build was started")
		require.Contains(t, stdout, "coder exp foundations plan "+name)
		require.Contains(t, stdout, "coder exp foundations apply "+name)
		require.Contains(t, stdout, `env="prod"`)

		f := env.foundationByName(t, name)
		require.Equal(t, "Network", f.DisplayName)
		require.Equal(t, "Shared network", f.Description)
		require.Equal(t, "prod", f.ProvisionerTags["env"])
		require.True(t, f.PreventDestroyWithWorkspaces)
		require.NotNil(t, f.LatestVersionID)
		env.requireNoFoundationBuilds(t, f.ID)

		version, err := env.exp.FoundationVersion(ctx, f.ID, *f.LatestVersionID)
		require.NoError(t, err)
		data, _, err := env.client.Download(ctx, version.FileID)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{
			"main.tf",
			"modules/network/outputs.tf",
			".terraform.lock.hcl",
		}, archiveFiles(t, data))
	})

	t.Run("CreateWithoutFiles", func(t *testing.T) {
		t.Parallel()
		name := testutil.GetRandomNameHyphenated(t)

		_, _, err := env.runFoundations(t, "create", name, "--no-files", "--directory", t.TempDir())
		require.ErrorContains(t, err, "--no-files and --directory cannot be used together")

		stdout, _, err := env.runFoundations(t, "create", name, "--no-files", "--prevent-destroy-with-workspaces=false")
		require.NoError(t, err)
		require.Contains(t, stdout, "with no version")
		require.Contains(t, stdout, "coder exp foundations push "+name)

		f := env.foundationByName(t, name)
		require.Nil(t, f.LatestVersionID)
		require.False(t, f.PreventDestroyWithWorkspaces)
	})

	t.Run("Edit", func(t *testing.T) {
		t.Parallel()
		f := env.createFoundation(t)
		require.True(t, f.PreventDestroyWithWorkspaces)

		_, _, err := env.runFoundations(t, "edit", f.Name)
		require.ErrorContains(t, err, "no changes requested")

		// Destroy protection is only sent when the flag is set.
		stdout, _, err := env.runFoundations(t, "edit", f.Name,
			"--display-name", "Edited",
			"--description", "Edited description",
			"--icon", "/icon/network.svg",
			"--provisioner-tag", "pool=infra",
			"--provisioner-tag", "region=us",
		)
		require.NoError(t, err)
		require.Contains(t, stdout, `pool="infra" region="us"`)
		got := env.foundation(t, f.ID)
		require.Equal(t, "Edited", got.DisplayName)
		require.Equal(t, "Edited description", got.Description)
		require.Equal(t, "/icon/network.svg", got.Icon)
		require.Equal(t, "infra", got.ProvisionerTags["pool"])
		require.Equal(t, "us", got.ProvisionerTags["region"])
		require.True(t, got.PreventDestroyWithWorkspaces)

		stdout, _, err = env.runFoundations(t, "edit", f.Name, "--prevent-destroy-with-workspaces=false")
		require.NoError(t, err)
		require.Contains(t, stdout, "Prevent destroy with workspaces: false")
		got = env.foundation(t, f.ID)
		require.False(t, got.PreventDestroyWithWorkspaces)
		require.Equal(t, "Edited", got.DisplayName)

		// Tags given again replace the set, and "-" clears it.
		_, _, err = env.runFoundations(t, "edit", f.Name, "--provisioner-tag", "pool=edge")
		require.NoError(t, err)
		got = env.foundation(t, f.ID)
		require.Equal(t, "edge", got.ProvisionerTags["pool"])
		require.NotContains(t, got.ProvisionerTags, "region")
		require.False(t, got.PreventDestroyWithWorkspaces)
		_, _, err = env.runFoundations(t, "edit", f.Name, "--provisioner-tag=-")
		require.NoError(t, err)
		got = env.foundation(t, f.ID)
		require.NotContains(t, got.ProvisionerTags, "pool")

		newName := testutil.GetRandomNameHyphenated(t)
		_, _, err = env.runFoundations(t, "edit", f.Name, "--name", newName, "--prevent-destroy-with-workspaces=true")
		require.NoError(t, err)
		got = env.foundation(t, f.ID)
		require.Equal(t, newName, got.Name)
		require.True(t, got.PreventDestroyWithWorkspaces)
	})

	t.Run("Push", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		dir := writeFoundationDir(t, map[string]string{
			"main.tf":                    foundationMainTF,
			"modules/network/outputs.tf": foundationModuleTF,
			"variables.tf":               "variable \"region\" {\n  default = \"us\"\n}\n",
		})

		stdout, _, err := env.runFoundations(t, "push", f.Name,
			"--directory", dir,
			"--name", "second",
			"--message", "Add a region variable",
			"--ignore-lockfile",
			"--yes",
		)
		require.NoError(t, err)
		require.Contains(t, stdout, "No build was started")

		versions, err := env.exp.FoundationVersions(ctx, f.ID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, "second", versions[0].Name)
		require.Equal(t, "Add a region variable", versions[0].Message)
		require.Equal(t, &versions[0].ID, env.foundation(t, f.ID).LatestVersionID)
		env.requireNoFoundationBuilds(t, f.ID)

		data, _, err := env.client.Download(ctx, versions[0].FileID)
		require.NoError(t, err)
		require.Contains(t, archiveFiles(t, data), "variables.tf")

		_, _, err = env.runFoundations(t, "push", f.Name, "--directory", dir, "--name", "bad name", "--yes")
		require.ErrorContains(t, err, `version name "bad name" is invalid`)
	})

	t.Run("Outputs", func(t *testing.T) {
		t.Parallel()
		f := env.createFoundation(t)
		_, stderr, err := env.runFoundations(t, "outputs", f.Name)
		require.NoError(t, err)
		require.Contains(t, stderr, "has no outputs")

		publishFoundationSnapshot(t, env.db, f.ID, database.FoundationOutputSnapshot{
			PublicValues:    json.RawMessage(`{"cidr":"10.0.0.0/8","labels":{"team":"infra"}}`),
			SensitiveValues: []byte(`{"password":"hunter2"}`),
			OutputMetadata: json.RawMessage(`{
				"cidr": {"type": "string", "sensitive": false},
				"labels": {"type": ["map", "string"], "sensitive": false},
				"password": {"type": "string", "sensitive": true}
			}`),
		})

		stdout, _, err := env.runFoundations(t, "outputs", f.Name)
		require.NoError(t, err)
		require.Contains(t, stdout, "10.0.0.0/8")
		require.Contains(t, stdout, `{"team":"infra"}`)
		require.Contains(t, stdout, `["map","string"]`)
		require.Contains(t, stdout, "password")
		require.Contains(t, stdout, "********")
		require.NotContains(t, stdout, "hunter2")

		stdout, _, err = env.runFoundations(t, "outputs", f.Name, "-o", "json")
		require.NoError(t, err)
		var outputs []codersdk.FoundationOutput
		require.NoError(t, json.Unmarshal([]byte(stdout), &outputs))
		require.Len(t, outputs, 3)
		for _, output := range outputs {
			switch output.Name {
			case "cidr":
				require.False(t, output.Sensitive)
				require.JSONEq(t, `"10.0.0.0/8"`, string(output.Value))
			case "labels":
				require.JSONEq(t, `{"team":"infra"}`, string(output.Value))
			case "password":
				require.True(t, output.Sensitive)
				require.Empty(t, output.Value)
			default:
				t.Fatalf("unexpected output %q", output.Name)
			}
		}
		require.NotContains(t, stdout, "hunter2")
	})

	t.Run("AttachWarnsAboutOldProvisioners", func(t *testing.T) {
		t.Parallel()
		f := env.createFoundation(t)

		// Only a daemon older than the API version foundation consumers
		// require serves this template's tags.
		tags := database.StringMap{
			"pool":                  testutil.GetRandomNameHyphenated(t),
			provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			provisionersdk.TagOwner: "",
		}
		job := dbgen.ProvisionerJob(t, env.db, nil, database.ProvisionerJob{
			OrganizationID: env.owner.OrganizationID,
			InitiatorID:    env.owner.UserID,
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			Tags:           tags,
		})
		version := dbgen.TemplateVersion(t, env.db, database.TemplateVersion{
			OrganizationID: env.owner.OrganizationID,
			CreatedBy:      env.owner.UserID,
			JobID:          job.ID,
		})
		template := dbgen.Template(t, env.db, database.Template{
			OrganizationID:  env.owner.OrganizationID,
			CreatedBy:       env.owner.UserID,
			ActiveVersionID: version.ID,
		})
		dbgen.ProvisionerDaemon(t, env.db, database.ProvisionerDaemon{
			OrganizationID: env.owner.OrganizationID,
			Tags:           tags,
			Provisioners:   []database.ProvisionerType{template.Provisioner},
			APIVersion:     "1.20",
		})

		_, stderr, err := env.runFoundations(t, "attach", f.Name, template.Name)
		require.NoError(t, err)
		require.Contains(t, stderr, "reports API version 1.21 or later")
	})

	t.Run("AttachDetach", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		template := env.template(t)

		stdout, stderr, err := env.runFoundations(t, "attach", f.Name, template.Name)
		require.NoError(t, err)
		require.Contains(t, stdout, "is attached to foundation")
		require.Contains(t, stdout, "pending Apply")
		// The test daemon reports the current API version.
		require.NotContains(t, stderr, "reports API version")
		got, err := env.client.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Equal(t, &f.ID, got.FoundationID)
		attached := env.foundation(t, f.ID).Templates
		require.Len(t, attached, 1)
		require.True(t, attached[0].Associated)
		require.False(t, attached[0].InLastApply)

		stdout, _, err = env.runFoundations(t, "detach", template.Name)
		require.NoError(t, err)
		require.Contains(t, stdout, "was detached from foundation "+f.Name)
		got, err = env.client.Template(ctx, template.ID)
		require.NoError(t, err)
		require.Nil(t, got.FoundationID)

		stdout, _, err = env.runFoundations(t, "detach", template.Name)
		require.NoError(t, err)
		require.Contains(t, stdout, "is not attached to a foundation")

		// Reattaching a template that the last Apply included is not
		// pending Apply.
		publishFoundationSnapshot(t, env.db, f.ID, database.FoundationOutputSnapshot{
			TemplateIDs: []uuid.UUID{template.ID},
		})
		stdout, _, err = env.runFoundations(t, "attach", f.Name, template.Name)
		require.NoError(t, err)
		require.Contains(t, stdout, "last Apply already covers the template")
		require.NotContains(t, stdout, "pending Apply")

		_, _, err = env.runFoundations(t, "attach", f.Name, "missing-template")
		require.ErrorContains(t, err, `get template "missing-template"`)
	})

	t.Run("TemplatePushWithFoundation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		f := env.createFoundation(t)
		snapshotID := publishFoundationSnapshot(t, env.db, f.ID, database.FoundationOutputSnapshot{})
		source := clitest.CreateTemplateVersionSource(t, &echo.Responses{
			Parse:          echo.ParseComplete,
			ProvisionApply: echo.ApplyComplete,
		})
		templateName := testutil.GetRandomNameHyphenated(t)

		_, _, err := env.run(t, "templates", "push", templateName,
			"--directory", source,
			"--test.provisioner", string(database.ProvisionerTypeEcho),
			"--foundation", "missing-foundation",
			"--yes",
		)
		require.ErrorContains(t, err, `foundation "missing-foundation" not found in organization`)

		_, _, err = env.run(t, "templates", "push", templateName,
			"--directory", source,
			"--test.provisioner", string(database.ProvisionerTypeEcho),
			"--foundation", f.Name,
			"--yes",
		)
		require.NoError(t, err)

		template, err := env.client.TemplateByName(ctx, env.owner.OrganizationID, templateName)
		require.NoError(t, err)
		// The foundation is only the import context; the template stays
		// detached.
		require.Nil(t, template.FoundationID)
		version, err := env.client.TemplateVersion(ctx, template.ActiveVersionID)
		require.NoError(t, err)
		require.Equal(t, &snapshotID, version.ImportFoundationSnapshotID)
	})
}
