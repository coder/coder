//go:build linux || darwin

package terraform_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/encoding/prototext"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisioner/terraform"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// foundationNetwork is the Terraform of a foundation with one resource and
// one output that reads it.
func foundationNetwork(cidr string) map[string]string {
	return map[string]string{"main.tf": fmt.Sprintf(`
resource "terraform_data" "network" {
  input = %q
}

output "cidr" {
  value = terraform_data.network.output
}
`, cidr)}
}

// foundationInit sends the files and the state to a foundation session and
// returns the answer.
func foundationInit(t *testing.T, sess proto.DRPCProvisioner_SessionClient, files map[string]string, state []byte) *proto.InitComplete {
	t.Helper()

	err := sess.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
		TemplateSourceArchive: testutil.CreateTar(t, files),
		State:                 state,
	}}})
	require.NoError(t, err)
	_, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
	return msg.GetInit()
}

// foundationPlan plans the files on the state in a foundation session of
// its own.
func foundationPlan(t *testing.T, api proto.DRPCProvisionerClient, files map[string]string, state []byte, request *proto.PlanRequest) *proto.PlanComplete {
	t.Helper()

	ctx := testutil.Context(t, testutil.WaitLong)
	sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
	defer sess.Close()
	require.Empty(t, foundationInit(t, sess, files, state).GetError())

	err := sess.Send(&proto.Request{Type: &proto.Request_Plan{Plan: request}})
	require.NoError(t, err)
	_, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
	return msg.GetPlan()
}

func planRequest(transition proto.WorkspaceTransition) *proto.PlanRequest {
	return &proto.PlanRequest{Metadata: &proto.Metadata{WorkspaceTransition: transition}}
}

// appliedState applies the files with no state before them and returns the
// state.
func appliedState(t *testing.T, api proto.DRPCProvisionerClient, files map[string]string) []byte {
	t.Helper()

	ctx := testutil.Context(t, testutil.WaitLong)
	sess := configure(ctx, t, api, &proto.Config{})
	defer sess.Close()
	require.Empty(t, sendInitAndGetResp(t, sess, testutil.CreateTar(t, files)).GetError())

	require.NoError(t, sendPlan(sess, proto.WorkspaceTransition_START))
	_, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
	require.Empty(t, msg.GetPlan().GetError())

	require.NoError(t, sendApply(sess, proto.WorkspaceTransition_START))
	_, msg = readProvisionLog(t, sess)
	require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
	require.Empty(t, msg.GetApply().GetError())
	require.NotEmpty(t, msg.GetApply().GetState())
	return msg.GetApply().GetState()
}

func requireSummary(t *testing.T, want, got *proto.FoundationPlanSummary) {
	t.Helper()
	require.Equal(t, prototext.Format(want), prototext.Format(got))
}

func resourceChange(address string, actions ...string) *proto.FoundationPlanSummary_ResourceChange {
	return &proto.FoundationPlanSummary_ResourceChange{Address: address, Actions: actions}
}

func TestFoundationPlan(t *testing.T) {
	t.Parallel()

	t.Run("NoState", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)

		plan := foundationPlan(t, api, foundationNetwork("10.0.0.0/16"), nil, planRequest(proto.WorkspaceTransition_START))

		require.Empty(t, plan.GetError())
		require.NotEmpty(t, plan.GetFoundationPlanFile())
		require.Contains(t, plan.GetFoundationPlanDiff(), "# terraform_data.network will be created")
		requireSummary(t, &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				resourceChange("terraform_data.network", "create"),
			},
			OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
				{Name: "cidr", Actions: []string{"create"}, AfterUnknown: true},
			},
		}, plan.GetFoundationPlanSummary())
		require.Empty(t, plan.GetPlan())
		require.NotEmpty(t, plan.GetTimings())
	})

	t.Run("State", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		state := appliedState(t, api, foundationNetwork("10.0.0.0/16"))

		// The same version changes nothing.
		plan := foundationPlan(t, api, foundationNetwork("10.0.0.0/16"), state, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())
		require.NotEmpty(t, plan.GetFoundationPlanFile())
		require.Contains(t, plan.GetFoundationPlanDiff(), "No changes.")
		requireSummary(t, &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				resourceChange("terraform_data.network", "no-op"),
			},
			OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
				{Name: "cidr", Actions: []string{"no-op"}},
			},
		}, plan.GetFoundationPlanSummary())

		// An edited one updates the resource.
		plan = foundationPlan(t, api, foundationNetwork("10.1.0.0/16"), state, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())
		require.Contains(t, plan.GetFoundationPlanDiff(), "# terraform_data.network will be updated in-place")
		requireSummary(t, &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				resourceChange("terraform_data.network", "update"),
			},
			OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
				{Name: "cidr", Actions: []string{"update"}, AfterUnknown: true},
			},
		}, plan.GetFoundationPlanSummary())
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		state := appliedState(t, api, foundationNetwork("10.0.0.0/16"))

		plan := foundationPlan(t, api, foundationNetwork("10.0.0.0/16"), state, planRequest(proto.WorkspaceTransition_DESTROY))

		require.Empty(t, plan.GetError())
		require.NotEmpty(t, plan.GetFoundationPlanFile())
		require.Contains(t, plan.GetFoundationPlanDiff(), "# terraform_data.network will be destroyed")
		requireSummary(t, &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				resourceChange("terraform_data.network", "delete"),
			},
			OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
				{Name: "cidr", Actions: []string{"delete"}},
			},
		}, plan.GetFoundationPlanSummary())
	})

	// A resource that is replaced has both of its actions.
	t.Run("Replace", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := func(trigger string) map[string]string {
			return map[string]string{"main.tf": fmt.Sprintf(`
resource "terraform_data" "network" {
  triggers_replace = %q
}
`, trigger)}
		}
		state := appliedState(t, api, files("first"))

		plan := foundationPlan(t, api, files("second"), state, planRequest(proto.WorkspaceTransition_START))

		require.Empty(t, plan.GetError())
		requireSummary(t, &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				resourceChange("terraform_data.network", "delete", "create"),
			},
		}, plan.GetFoundationPlanSummary())
	})

	// The summary lists managed resources only.
	t.Run("DataSource", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)

		// The data source is read at apply, because its path is unknown
		// before, so the plan lists it.
		plan := foundationPlan(t, api, map[string]string{"main.tf": `
resource "terraform_data" "network" {
  input = "10.0.0.0/16"
}

data "terraform_remote_state" "other" {
  backend = "local"
  config = {
    path = "${terraform_data.network.output}.tfstate"
  }
}
`}, nil, planRequest(proto.WorkspaceTransition_START))

		require.Empty(t, plan.GetError())
		require.Contains(t, plan.GetFoundationPlanDiff(), "data.terraform_remote_state.other will be read during apply")
		requireSummary(t, &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				resourceChange("terraform_data.network", "create"),
			},
		}, plan.GetFoundationPlanSummary())
	})

	// A destroy plan of a foundation with no state runs, and plans nothing.
	t.Run("DestroyNoState", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)

		plan := foundationPlan(t, api, foundationNetwork("10.0.0.0/16"), nil, planRequest(proto.WorkspaceTransition_DESTROY))

		require.Empty(t, plan.GetError())
		require.NotEmpty(t, plan.GetFoundationPlanFile())
		require.Contains(t, plan.GetFoundationPlanDiff(), "No objects need to be destroyed.")
		requireSummary(t, &proto.FoundationPlanSummary{}, plan.GetFoundationPlanSummary())
	})

	// Terraform refuses to plan the destroy, after it wrote what it planned.
	t.Run("FailsAfterThePlanFile", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := map[string]string{"main.tf": `
resource "terraform_data" "network" {
  lifecycle {
    prevent_destroy = true
  }
}
`}
		state := appliedState(t, api, files)

		plan := foundationPlan(t, api, files, state, planRequest(proto.WorkspaceTransition_DESTROY))

		require.Contains(t, plan.GetError(), "terraform plan")
		require.Empty(t, plan.GetFoundationPlanFile())
		require.Contains(t, plan.GetFoundationPlanDiff(), "# terraform_data.network will be destroyed")
		requireSummary(t, &proto.FoundationPlanSummary{
			ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
				resourceChange("terraform_data.network", "delete"),
			},
		}, plan.GetFoundationPlanSummary())
	})

	t.Run("FailsBeforeThePlanFile", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		// A plan file that an earlier plan of other files wrote.
		planFile := foundationPlan(t, api, foundationNetwork("10.0.0.0/16"), nil, planRequest(proto.WorkspaceTransition_START)).GetFoundationPlanFile()
		require.NotEmpty(t, planFile)

		plan := foundationPlan(t, api, map[string]string{
			"main.tf": `
output "cidr" {
  value = terraform_data.network.output
}
`,
			"terraform.tfplan": string(planFile),
		}, nil, planRequest(proto.WorkspaceTransition_START))

		require.Contains(t, plan.GetError(), "terraform plan")
		require.Empty(t, plan.GetFoundationPlanFile())
		require.Empty(t, plan.GetFoundationPlanDiff())
		require.Nil(t, plan.GetFoundationPlanSummary())
	})

	// The state of a foundation is the one the daemon sends, and it sends
	// none.
	t.Run("StateInTheVersionFiles", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := foundationNetwork("10.0.0.0/16")
		state := appliedState(t, api, files)
		files["terraform.tfstate"] = string(state)

		plan := foundationPlan(t, api, files, nil, planRequest(proto.WorkspaceTransition_START))

		require.Empty(t, plan.GetError())
		require.Equal(t, []string{"create"}, plan.GetFoundationPlanSummary().GetResourceChanges()[0].GetActions())
	})

	t.Run("SensitiveOutput", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)

		plan := foundationPlan(t, api, map[string]string{"main.tf": `
output "token" {
  value     = "the-value-of-the-token"
  sensitive = true
}

output "region" {
  value = "eu-north-1"
}
`}, nil, planRequest(proto.WorkspaceTransition_START))

		require.Empty(t, plan.GetError())
		requireSummary(t, &proto.FoundationPlanSummary{
			OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
				{Name: "region", Actions: []string{"create"}},
				{Name: "token", Actions: []string{"create"}, Sensitive: true},
			},
		}, plan.GetFoundationPlanSummary())
		require.Contains(t, plan.GetFoundationPlanDiff(), "eu-north-1")
		require.NotContains(t, plan.GetFoundationPlanDiff(), "the-value-of-the-token")
	})

	t.Run("DiffOverOneMiB", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)

		// The value is 1.2 MiB of a character of four bytes.
		plan := foundationPlan(t, api, map[string]string{"main.tf": `
resource "terraform_data" "large" {
  input = replace(format("%0300000d", 0), "0", "😀")
}
`}, nil, planRequest(proto.WorkspaceTransition_START))

		require.Empty(t, plan.GetError())
		diff := plan.GetFoundationPlanDiff()
		const cut = "\n(The plan is longer than 1 MiB and is cut here.)\n"
		require.Greater(t, len(diff), 1<<20-len(cut)-utf8.UTFMax)
		require.LessOrEqual(t, len(diff), 1<<20)
		require.True(t, utf8.ValidString(diff))
		require.Contains(t, diff[:1024], "# terraform_data.large will be created")
		require.Equal(t, "😀"+cut, diff[len(diff)-len("😀")-len(cut):])
	})

	// A foundation has no variables. A value for one is not passed on.
	t.Run("VariableValue", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)

		request := planRequest(proto.WorkspaceTransition_START)
		request.VariableValues = []*proto.VariableValue{{Name: "region", Value: "from-the-request"}}
		plan := foundationPlan(t, api, map[string]string{"main.tf": `
variable "region" {
  default = "from-the-files"
}

output "region" {
  value = var.region
}
`}, nil, request)

		require.Empty(t, plan.GetError())
		require.Contains(t, plan.GetFoundationPlanDiff(), "from-the-files")
		require.NotContains(t, plan.GetFoundationPlanDiff(), "from-the-request")
	})

	// The error of a Plan names the plan file and no directory of the host.
	t.Run("PlanFileIsADirectory", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := foundationNetwork("10.0.0.0/16")
		files["terraform.tfplan/keep"] = "a file in a directory with the name of the plan file"

		plan := foundationPlan(t, api, files, nil, planRequest(proto.WorkspaceTransition_START))

		require.Equal(t, `remove plan file "terraform.tfplan": remove terraform.tfplan: directory not empty`, plan.GetError())
	})
}

// The Terraform files of a foundation have no block that says where the
// state is kept.
func TestFoundationInit_StateBlocks(t *testing.T) {
	t.Parallel()

	const network = `resource "terraform_data" "network" {}
`
	const backend = `
terraform {
  backend "local" {
    path = "elsewhere.tfstate"
  }
}
`
	initialize := func(t *testing.T, config *proto.Config, files map[string]string) (string, *proto.InitComplete) {
		t.Helper()
		_, api := setupProvisioner(t, nil)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, config)
		defer sess.Close()
		err := sess.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
			TemplateSourceArchive: testutil.CreateTar(t, files),
		}}})
		require.NoError(t, err)
		log, msg := readProvisionLog(t, sess)
		require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
		return log, msg.GetInit()
	}

	for _, tc := range []struct {
		name      string
		files     map[string]string
		wantError string
	}{
		{
			name:      "Backend",
			files:     map[string]string{"main.tf": network + backend},
			wantError: `main.tf, line 4: a foundation cannot have a "backend" block, Coder stores its state`,
		},
		{
			name: "Cloud",
			files: map[string]string{"main.tf": network, "versions.tf": `terraform {
  required_version = ">= 1.1"
}

terraform {
  cloud {
    organization = "example"
  }
}
`},
			wantError: `versions.tf, line 6: a foundation cannot have a "cloud" block, Coder stores its state`,
		},
		{
			name:      "JSON",
			files:     map[string]string{"main.tf": network, "backend.tf.json": `{"terraform": {"backend": {"local": {}}}}`},
			wantError: `backend.tf.json, line 1: a foundation cannot have a "backend" block, Coder stores its state`,
		},
		{
			name: "StateStore",
			files: map[string]string{"main.tf": network + `
terraform {
  state_store "example_store" {
    provider "example" {}
  }
}
`},
			wantError: `main.tf, line 4: a foundation cannot have a "state_store" block, Coder stores its state`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			log, complete := initialize(t, &proto.Config{FoundationBuild: true}, tc.files)

			require.Equal(t, tc.wantError, complete.GetError())
			// Terraform did not run.
			require.NotContains(t, log, "Initializing")
		})
	}

	// Terraform does not load a file whose name starts with a dot.
	t.Run("FileNotLoaded", func(t *testing.T) {
		t.Parallel()
		log, complete := initialize(t, &proto.Config{FoundationBuild: true}, map[string]string{
			"main.tf":     network,
			".backend.tf": backend,
		})

		require.Empty(t, complete.GetError())
		require.NotContains(t, log, "Successfully configured the backend")
	})

	t.Run("Template", func(t *testing.T) {
		t.Parallel()
		log, complete := initialize(t, &proto.Config{}, map[string]string{"main.tf": network + backend})

		require.Empty(t, complete.GetError())
		require.Contains(t, log, `Successfully configured the backend "local"`)
	})
}

// A foundation Plan whose lock file and modules cannot be archived fails.
func TestFoundationInit_Archive(t *testing.T) {
	t.Parallel()

	// Terraform keeps a module manifest that the configuration does not
	// use, and the module it names is not there to archive.
	files := map[string]string{
		"main.tf":                         `resource "terraform_data" "network" {}`,
		".terraform/modules/modules.json": `{"Modules":[{"Key":"gone","Source":"./gone","Dir":"gone"}]}`,
	}

	t.Run("Foundation", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()

		complete := foundationInit(t, sess, files, nil)

		require.Contains(t, complete.GetError(), "archive the lock file and the modules: ")
		require.Empty(t, complete.GetModuleFiles())
	})

	// A template session goes on, with an error in the provisioner's log.
	t.Run("Template", func(t *testing.T) {
		t.Parallel()
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		_, api := setupProvisioner(t, &provisionerServeOptions{logger: &logger})
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{})
		defer sess.Close()

		complete := foundationInit(t, sess, files, nil)

		require.Empty(t, complete.GetError())
	})
}

// sessionFile returns the path of the file in the directory of the one
// session that is open under the work directory.
func sessionFile(t *testing.T, workDir, name string) string {
	t.Helper()

	sessions, err := filepath.Glob(filepath.Join(workDir, "Session*"))
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	return filepath.Join(sessions[0], name)
}

// The state file of a foundation session is the provisioner's own, also
// when the version's files hold a file of that name.
//
//nolint:paralleltest // It sets the umask of the process.
func TestFoundationInit_StateFile(t *testing.T) {
	// With this umask a file that is written with mode 0600 stands apart
	// from one that keeps the mode of the archive.
	umask := unix.Umask(0o022)
	t.Cleanup(func() { unix.Umask(umask) })

	//nolint:paralleltest // See above.
	t.Run("FileOfTheVersion", func(t *testing.T) {
		workDir := t.TempDir()
		_, api := setupProvisioner(t, &provisionerServeOptions{workDir: workDir})
		state := appliedState(t, api, foundationNetwork("10.0.0.0/16"))
		files := foundationNetwork("10.0.0.0/16")
		files["terraform.tfstate"] = "the state file of the version"
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()

		require.Empty(t, foundationInit(t, sess, files, state).GetError())

		path := sessionFile(t, workDir, "terraform.tfstate")
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		written, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, string(state), string(written))
	})

	// The error names the file and no directory of the host.
	//nolint:paralleltest // See above.
	t.Run("DirectoryOfTheVersion", func(t *testing.T) {
		_, api := setupProvisioner(t, nil)
		files := foundationNetwork("10.0.0.0/16")
		files["terraform.tfstate/keep"] = "a file in a directory with the name of the state file"
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()

		complete := foundationInit(t, sess, files, nil)

		require.Equal(t, `remove statefile "terraform.tfstate": remove terraform.tfstate: directory not empty`, complete.GetError())
	})
}

// A foundation session runs in the workspace "default", whatever the
// version's files or the environment of the provisioner select. The Plan is
// made on the state that the daemon sent.
//
//nolint:paralleltest // One case sets a variable in the environment of the process.
func TestFoundationPlan_Workspace(t *testing.T) {
	const otherState = `{
  "version": 4,
  "terraform_version": "1.9.0",
  "serial": 7,
  "lineage": "5f1c9a1e-36c2-4f8e-9d0b-2a6c1f0e7b55",
  "outputs": {},
  "resources": []
}`
	for _, tc := range []struct {
		name string
		// files are added to the files of the version.
		files map[string]string
		// workspace is TF_WORKSPACE in the environment of the provisioner.
		workspace string
	}{
		{
			name:  "FileOfTheVersion",
			files: map[string]string{".terraform/environment": "other"},
		},
		{
			name: "StateOfTheVersion",
			files: map[string]string{
				".terraform/environment":                      "other",
				"terraform.tfstate.d/other/terraform.tfstate": otherState,
			},
		},
		{
			name:      "EnvironmentOfTheProvisioner",
			workspace: "other",
		},
		{
			// Terraform refuses this name for a workspace, also at init.
			name:      "EnvironmentOfTheProvisionerNotAName",
			workspace: "not a name",
		},
	} {
		//nolint:paralleltest // See above.
		t.Run(tc.name, func(t *testing.T) {
			_, api := setupProvisioner(t, nil)
			state := appliedState(t, api, foundationNetwork("10.0.0.0/16"))
			if tc.workspace != "" {
				t.Setenv("TF_WORKSPACE", tc.workspace)
			}
			files := foundationNetwork("10.0.0.0/16")
			for name, content := range tc.files {
				files[name] = content
			}

			plan := foundationPlan(t, api, files, state, planRequest(proto.WorkspaceTransition_START))

			require.Empty(t, plan.GetError())
			requireSummary(t, &proto.FoundationPlanSummary{
				ResourceChanges: []*proto.FoundationPlanSummary_ResourceChange{
					resourceChange("terraform_data.network", "no-op"),
				},
				OutputChanges: []*proto.FoundationPlanSummary_OutputChange{
					{Name: "cidr", Actions: []string{"no-op"}},
				},
			}, plan.GetFoundationPlanSummary())
		})
	}
}

// The error of a failed `terraform show` holds the first 4 KiB of what
// Terraform wrote.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationPlan_ShowFails(t *testing.T) {
	// The first 4 KiB of what the fake Terraform writes end inside a
	// character of two bytes, which the error leaves out.
	head := make([]byte, 4<<10-1)
	for i := range head {
		head[i] = 'x'
	}
	written := string(head)
	for _, tc := range []struct {
		name      string
		wantError string
	}{
		{name: "json", wantError: "show terraform plan file: " + written},
		{name: "rendering", wantError: "render terraform plan file: " + written + ": exit status 1"},
	} {
		//nolint:paralleltest // See TestFoundationPlan_Cancel.
		t.Run(tc.name, func(t *testing.T) {
			_, api := setupProvisioner(t, &provisionerServeOptions{
				binaryPath: fakeFoundationTerraform(t, "showfails", tc.name),
			})

			plan := foundationPlan(t, api, nil, nil, planRequest(proto.WorkspaceTransition_START))

			require.Equal(t, tc.wantError, plan.GetError())
			require.Empty(t, plan.GetFoundationPlanFile())
		})
	}
}

// fakeFoundationTerraform writes a script that stands in for Terraform and
// returns its path. The mode and its argument are those of
// testdata/fake_foundation.sh.
func fakeFoundationTerraform(t *testing.T, mode, arg string) string {
	t.Helper()

	cwd, err := os.Getwd()
	require.NoError(t, err)
	fakeBin := filepath.Join(cwd, "testdata", "fake_foundation.sh")
	binPath := filepath.Join(t.TempDir(), "terraform")
	content := fmt.Sprintf("#!/bin/sh\nexec %q %s %s %q \"$@\"\n", fakeBin, terraform.TerraformVersion.String(), mode, arg)
	err = os.WriteFile(binPath, []byte(content), 0o755) //#nosec
	require.NoError(t, err)
	return binPath
}

// requireLog reads the session up to the log line.
func requireLog(t *testing.T, sess proto.DRPCProvisioner_SessionClient, output string) {
	t.Helper()

	for {
		msg, err := sess.Recv()
		require.NoError(t, err)
		log := msg.GetLog()
		require.NotNil(t, log, "got %T before the log line %q", msg.Type, output)
		if log.GetOutput() == output {
			return
		}
	}
}

// A canceled plan of a foundation is interrupted and waited for.
//
//nolint:paralleltest // Two processes that exec fake_foundation.sh at once can cause "text file busy".
func TestFoundationPlan_Cancel(t *testing.T) {
	// The fake goes on once this file exists.
	releasePath := filepath.Join(t.TempDir(), "release")
	binPath := fakeFoundationTerraform(t, "wait", releasePath)
	// Outside a foundation session Terraform is killed once this time has
	// passed after the cancel.
	_, api := setupProvisioner(t, &provisionerServeOptions{
		binaryPath:  binPath,
		exitTimeout: time.Nanosecond,
	})
	ctx := testutil.Context(t, testutil.WaitLong)
	sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
	defer sess.Close()
	require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

	require.NoError(t, sendPlan(sess, proto.WorkspaceTransition_START))
	requireLog(t, sess, "plan_start")
	err := sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{}}})
	require.NoError(t, err)
	requireLog(t, sess, "interrupt")

	// Terraform still runs, and ends when it chooses to.
	require.NoError(t, os.WriteFile(releasePath, nil, 0o600))
	requireLog(t, sess, "plan_end")
	_, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
	require.Contains(t, msg.GetPlan().GetError(), "exit status 1")
	require.NotContains(t, msg.GetPlan().GetError(), "exit timeout")
}

// The result of a plan is as large as the connection to the daemon carries,
// and no larger.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationPlan_Size(t *testing.T) {
	t.Run("OverFourMiB", func(t *testing.T) {
		size := drpcsdk.MaxMessageSize + 1
		binPath := fakeFoundationTerraform(t, "planfile", strconv.Itoa(size))
		_, api := setupProvisioner(t, &provisionerServeOptions{binaryPath: binPath})

		plan := foundationPlan(t, api, nil, nil, planRequest(proto.WorkspaceTransition_START))

		require.Empty(t, plan.GetError())
		require.Len(t, plan.GetFoundationPlanFile(), size)
	})

	t.Run("TooLarge", func(t *testing.T) {
		binPath := fakeFoundationTerraform(t, "planfile", strconv.Itoa(drpcsdk.MaxProvisionerMessageSize))
		_, api := setupProvisioner(t, &provisionerServeOptions{binaryPath: binPath})

		plan := foundationPlan(t, api, nil, nil, planRequest(proto.WorkspaceTransition_START))

		require.Regexp(t, `^plan result is \d+ bytes, above the `+strconv.Itoa(drpcsdk.MaxProvisionerMessageSize)+` byte message limit$`, plan.GetError())
		require.Empty(t, plan.GetFoundationPlanFile())
		require.Empty(t, plan.GetFoundationPlanDiff())
		require.Nil(t, plan.GetFoundationPlanSummary())
	})
}
