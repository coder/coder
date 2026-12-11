//go:build linux || darwin

package terraform_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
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

// foundationInitWithModules is foundationInit for an Apply: it asks for no
// module files, and sends the module archive that the Init of the Plan
// returned, if it returned one, the way provisionerd does. It returns the
// log with the answer.
func foundationInitWithModules(t *testing.T, sess proto.DRPCProvisioner_SessionClient, files map[string]string, state, moduleFiles []byte) (string, *proto.InitComplete) {
	t.Helper()

	upload, chunks, err := proto.BytesToDataUpload(proto.DataUploadType_UPLOAD_TYPE_MODULE_FILES, moduleFiles)
	require.NoError(t, err)
	hash := []byte{}
	if len(moduleFiles) > 0 {
		hash = upload.DataHash
	}
	err = sess.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{
		TemplateSourceArchive: testutil.CreateTar(t, files),
		State:                 state,
		OmitModuleFiles:       true,
		InitialModuleTarHash:  hash,
	}}})
	require.NoError(t, err)
	if len(moduleFiles) > 0 {
		err = sess.Send(&proto.Request{Type: &proto.Request_File{File: &proto.FileUpload{
			Type: &proto.FileUpload_DataUpload{DataUpload: upload},
		}}})
		require.NoError(t, err)
	}
	for _, chunk := range chunks {
		err = sess.Send(&proto.Request{Type: &proto.Request_File{File: &proto.FileUpload{
			Type: &proto.FileUpload_ChunkPiece{ChunkPiece: chunk},
		}}})
		require.NoError(t, err)
	}
	log, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
	return log, msg.GetInit()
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

// foundationApply applies the plan file on the state in a foundation
// session of its own, and returns the answer with the log.
func foundationApply(t *testing.T, api proto.DRPCProvisionerClient, files map[string]string, state, planFile []byte) (*proto.ApplyComplete, string) {
	t.Helper()

	ctx := testutil.Context(t, testutil.WaitLong)
	sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
	defer sess.Close()
	_, init := foundationInitWithModules(t, sess, files, state, nil)
	require.Empty(t, init.GetError())

	err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{FoundationPlanFile: planFile}}})
	require.NoError(t, err)
	log, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
	return msg.GetApply(), log
}

// appliedState plans the files with no state before them, applies the plan
// and returns the state.
func appliedState(t *testing.T, api proto.DRPCProvisionerClient, files map[string]string) []byte {
	t.Helper()

	plan := foundationPlan(t, api, files, nil, planRequest(proto.WorkspaceTransition_START))
	require.Empty(t, plan.GetError())
	applied, _ := foundationApply(t, api, files, nil, plan.GetFoundationPlanFile())
	require.Empty(t, applied.GetError())
	require.NotEmpty(t, applied.GetState())
	return applied.GetState()
}

// stateResources returns the names of the resources in a state.
func stateResources(t *testing.T, state []byte) []string {
	t.Helper()

	var parsed struct {
		Resources []struct {
			Name string `json:"name"`
		} `json:"resources"`
	}
	require.NoError(t, json.Unmarshal(state, &parsed))
	names := make([]string, 0, len(parsed.Resources))
	for _, resource := range parsed.Resources {
		names = append(names, resource.Name)
	}
	return names
}

func requireOutputs(t *testing.T, want, got []*proto.FoundationOutput) {
	t.Helper()
	require.Equal(t,
		prototext.Format(&proto.ApplyComplete{FoundationOutputs: want}),
		prototext.Format(&proto.ApplyComplete{FoundationOutputs: got}),
	)
}

func foundationOutput(name, outputType, value string) *proto.FoundationOutput {
	return &proto.FoundationOutput{Name: name, Type: []byte(outputType), Value: []byte(value)}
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

	// The Init of an Apply refuses such a block as the Init of a Plan does.
	t.Run("Apply", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()

		log, complete := foundationInitWithModules(t, sess, map[string]string{"main.tf": network + backend}, nil, nil)

		require.Equal(t, `main.tf, line 4: a foundation cannot have a "backend" block, Coder stores its state`, complete.GetError())
		require.NotContains(t, log, "Initializing")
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

// setupWaitingProvisioner is setupProvisioner with a fake Terraform in a
// mode whose command waits. It returns the path of the file that lets the
// command go on. The file is written when the test ends, so a command that
// still waits then does not keep the provisioner from closing.
func setupWaitingProvisioner(t *testing.T, mode string, exitTimeout time.Duration) (proto.DRPCProvisionerClient, string) {
	t.Helper()

	releasePath := filepath.Join(t.TempDir(), "release")
	_, api := setupProvisioner(t, &provisionerServeOptions{
		binaryPath:  fakeFoundationTerraform(t, mode, releasePath),
		exitTimeout: exitTimeout,
	})
	// Cleanups run last in, first out: this one before the provisioner's.
	t.Cleanup(func() { _ = os.WriteFile(releasePath, nil, 0o600) })
	return api, releasePath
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
	// Outside a foundation session Terraform is killed once the exit timeout
	// has passed after the cancel.
	api, releasePath := setupWaitingProvisioner(t, "wait", time.Nanosecond)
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

func TestFoundationApply(t *testing.T) {
	t.Parallel()

	// The plan file of one session is applied in another, which has a
	// directory of its own.
	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := map[string]string{"main.tf": `
resource "terraform_data" "network" {
  input = "10.0.0.0/16"
}

output "cidr" {
  value = terraform_data.network.output
}

output "zones" {
  value = ["a", "b"]
}

output "tags" {
  value = {
    team = "platform"
    cost = 3
  }
}

output "token" {
  value     = "the-value-of-the-token"
  sensitive = true
}
`}
		plan := foundationPlan(t, api, files, nil, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())

		applied, _ := foundationApply(t, api, files, nil, plan.GetFoundationPlanFile())

		require.Empty(t, applied.GetError())
		require.Equal(t, []string{"network"}, stateResources(t, applied.GetState()))
		token := foundationOutput("token", `"string"`, `"the-value-of-the-token"`)
		token.Sensitive = true
		requireOutputs(t, []*proto.FoundationOutput{
			foundationOutput("cidr", `"string"`, `"10.0.0.0/16"`),
			foundationOutput("tags", `["object",{"cost":"number","team":"string"}]`, `{"cost":3,"team":"platform"}`),
			token,
			foundationOutput("zones", `["tuple",["string","string"]]`, `["a","b"]`),
		}, applied.GetFoundationOutputs())
		require.NotEmpty(t, applied.GetTimings())

		// The state is the one a later Plan reads.
		plan = foundationPlan(t, api, files, applied.GetState(), planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())
		require.Equal(t, []string{"no-op"}, plan.GetFoundationPlanSummary().GetResourceChanges()[0].GetActions())
	})

	t.Run("Destroy", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := foundationNetwork("10.0.0.0/16")
		state := appliedState(t, api, files)
		plan := foundationPlan(t, api, files, state, planRequest(proto.WorkspaceTransition_DESTROY))
		require.Empty(t, plan.GetError())

		applied, _ := foundationApply(t, api, files, state, plan.GetFoundationPlanFile())

		require.Empty(t, applied.GetError())
		require.Empty(t, stateResources(t, applied.GetState()))
		require.Empty(t, applied.GetFoundationOutputs())
	})

	// The state changed after the Plan read it.
	t.Run("PlanOfAnotherState", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		state := appliedState(t, api, foundationNetwork("10.0.0.0/16"))
		stalePlan := foundationPlan(t, api, foundationNetwork("10.1.0.0/16"), state, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, stalePlan.GetError())
		plan := foundationPlan(t, api, foundationNetwork("10.2.0.0/16"), state, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())
		applied, _ := foundationApply(t, api, foundationNetwork("10.2.0.0/16"), state, plan.GetFoundationPlanFile())
		require.Empty(t, applied.GetError())
		newState := applied.GetState()

		applied, log := foundationApply(t, api, foundationNetwork("10.1.0.0/16"), newState, stalePlan.GetFoundationPlanFile())

		require.Contains(t, applied.GetError(), "terraform apply")
		require.Contains(t, log, "Saved plan is stale")
		require.Equal(t, string(newState), string(applied.GetState()))
		require.Empty(t, applied.GetFoundationOutputs())
	})

	// Terraform fails after it created the first resource.
	t.Run("Fails", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := map[string]string{"main.tf": `
resource "terraform_data" "network" {
  input = "10.0.0.0/16"
}

resource "terraform_data" "broken" {
  depends_on = [terraform_data.network]

  provisioner "local-exec" {
    command = "exit 1"
  }
}

output "cidr" {
  value = terraform_data.network.output
}
`}
		plan := foundationPlan(t, api, files, nil, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())

		applied, _ := foundationApply(t, api, files, nil, plan.GetFoundationPlanFile())

		require.Contains(t, applied.GetError(), "terraform apply")
		require.Contains(t, stateResources(t, applied.GetState()), "network")
		require.Empty(t, applied.GetFoundationOutputs())
	})

	t.Run("NoPlanFile", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		files := foundationNetwork("10.0.0.0/16")
		state := appliedState(t, api, files)

		applied, _ := foundationApply(t, api, files, state, nil)

		require.Equal(t, "the request has no plan file", applied.GetError())
		require.Empty(t, applied.GetState())
	})

	// The daemon cancels with a kill while Terraform creates the second
	// resource.
	t.Run("Kill", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		// The command of the second resource runs for as long as this file
		// exists, and holds the pipe open for as long as it runs.
		holdPath := filepath.Join(t.TempDir(), "hold")
		require.NoError(t, os.WriteFile(holdPath, nil, 0o600))
		pipePath := filepath.Join(t.TempDir(), "pipe")
		require.NoError(t, unix.Mkfifo(pipePath, 0o600))
		commandGone := make(chan struct{})
		go func() {
			defer close(commandGone)
			// Open returns when the command has the pipe, and Read when
			// nothing has it any more.
			pipe, err := os.Open(pipePath)
			if err != nil {
				return
			}
			defer pipe.Close()
			_, _ = pipe.Read(make([]byte, 1))
		}()
		t.Cleanup(func() {
			// For a command that still runs, and for one that never opened
			// the pipe.
			_ = os.Remove(holdPath)
			pipe, err := os.OpenFile(pipePath, os.O_WRONLY|unix.O_NONBLOCK, 0)
			if err == nil {
				_ = pipe.Close()
			}
			<-commandGone
		})
		files := map[string]string{"main.tf": fmt.Sprintf(`
resource "terraform_data" "network" {
  input = "10.0.0.0/16"
}

resource "terraform_data" "slow" {
  depends_on = [terraform_data.network]

  provisioner "local-exec" {
    command = "exec 3>'%s'; echo the-command-'runs'; while [ -e '%s' ]; do sleep 0.1; done"
  }
}
`, pipePath, holdPath)}
		plan := foundationPlan(t, api, files, nil, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())

		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		require.Empty(t, foundationInit(t, sess, files, nil).GetError())
		err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{FoundationPlanFile: plan.GetFoundationPlanFile()}}})
		require.NoError(t, err)
		// Terraform logs the command before it starts it, so the text to
		// wait for is one that only the command's output holds.
		requireLogContains(t, sess, "the-command-runs")
		err = sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{Kill: true}}})
		require.NoError(t, err)

		log, msg := readProvisionLog(t, sess)
		require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
		require.Contains(t, msg.GetApply().GetError(), "killed on request")
		require.NotContains(t, log, "Interrupt received")
		require.Equal(t, []string{"network"}, stateResources(t, msg.GetApply().GetState()))
		require.Empty(t, msg.GetApply().GetFoundationOutputs())
		// The kill ended the command with Terraform.
		testutil.TryReceive(ctx, t, commandGone)
	})
}

// requireLogContains reads the session up to a log line that holds the text.
func requireLogContains(t *testing.T, sess proto.DRPCProvisioner_SessionClient, text string) {
	t.Helper()

	for {
		msg, err := sess.Recv()
		require.NoError(t, err)
		log := msg.GetLog()
		require.NotNil(t, log, "got %T before a log line with %q", msg.Type, text)
		if strings.Contains(log.GetOutput(), text) {
			return
		}
	}
}

// Terraform applied the plan, and its outputs cannot be read. The answer
// holds the state.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_OutputsFail(t *testing.T) {
	binPath := fakeFoundationTerraform(t, "outputfails", "")
	_, api := setupProvisioner(t, &provisionerServeOptions{binaryPath: binPath})

	applied, _ := foundationApply(t, api, nil, nil, []byte("plan file"))

	require.Contains(t, applied.GetError(), "terraform output")
	require.JSONEq(t, `{"version": 4, "serial": 1}`, string(applied.GetState()))
	require.Empty(t, applied.GetFoundationOutputs())
}

// Terraform failed and left a directory where the state file is. The answer
// holds both errors, and no state.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_StateNotRead(t *testing.T) {
	binPath := fakeFoundationTerraform(t, "statedirectory", "")
	_, api := setupProvisioner(t, &provisionerServeOptions{binaryPath: binPath})

	applied, _ := foundationApply(t, api, nil, nil, []byte("plan file"))

	require.Equal(t, "terraform apply: exit status 1\nread statefile: the state file is not a regular file", applied.GetError())
	require.Empty(t, applied.GetState())
}

// The plan file of a foundation Apply is the provisioner's own, also when
// the version's files hold a file of that name.
//
//nolint:paralleltest // It sets the umask of the process.
func TestFoundationApply_PlanFile(t *testing.T) {
	// See TestFoundationInit_StateFile.
	umask := unix.Umask(0o022)
	t.Cleanup(func() { unix.Umask(umask) })

	//nolint:paralleltest // See above.
	t.Run("FileOfTheVersion", func(t *testing.T) {
		workDir := t.TempDir()
		_, api := setupProvisioner(t, &provisionerServeOptions{workDir: workDir})
		plan := foundationPlan(t, api, foundationNetwork("10.0.0.0/16"), nil, planRequest(proto.WorkspaceTransition_START))
		require.Empty(t, plan.GetError())
		files := foundationNetwork("10.0.0.0/16")
		files["terraform.tfplan"] = "the plan file of the version"
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		_, init := foundationInitWithModules(t, sess, files, nil, nil)
		require.Empty(t, init.GetError())

		err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{FoundationPlanFile: plan.GetFoundationPlanFile()}}})
		require.NoError(t, err)
		_, msg := readProvisionLog(t, sess)
		require.Empty(t, msg.GetApply().GetError())

		path := sessionFile(t, workDir, "terraform.tfplan")
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		written, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, plan.GetFoundationPlanFile(), written)
	})

	// The error names the file and no directory of the host.
	//nolint:paralleltest // See above.
	t.Run("DirectoryOfTheVersion", func(t *testing.T) {
		_, api := setupProvisioner(t, nil)
		files := foundationNetwork("10.0.0.0/16")
		files["terraform.tfplan/keep"] = "a file in a directory with the name of the plan file"

		applied, _ := foundationApply(t, api, files, nil, []byte("plan file"))

		require.Equal(t, `remove plan file "terraform.tfplan": remove terraform.tfplan: directory not empty`, applied.GetError())
		require.Empty(t, applied.GetState())
	})
}

// A foundation session runs in the workspace "default": the state that an
// Apply returns is the one it made, whatever the version's files or the
// environment of the provisioner select.
//
//nolint:paralleltest // One case sets a variable in the environment of the process.
func TestFoundationApply_Workspace(t *testing.T) {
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
		// firstBuild is true when the daemon sends no state.
		firstBuild bool
	}{
		{
			name:  "FileOfTheVersion",
			files: map[string]string{".terraform/environment": "other"},
		},
		{
			name:       "FileOfTheVersionFirstBuild",
			files:      map[string]string{".terraform/environment": "other"},
			firstBuild: true,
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
	} {
		//nolint:paralleltest // See above.
		t.Run(tc.name, func(t *testing.T) {
			_, api := setupProvisioner(t, nil)
			if tc.workspace != "" {
				t.Setenv("TF_WORKSPACE", tc.workspace)
			}
			// The log names the other variables of Terraform.
			t.Setenv("TF_INPUT", "0")
			var state []byte
			if !tc.firstBuild {
				state = appliedState(t, api, foundationNetwork("10.0.0.0/8"))
			}
			files := foundationNetwork("192.168.0.0/16")
			for name, content := range tc.files {
				files[name] = content
			}
			plan := foundationPlan(t, api, files, state, planRequest(proto.WorkspaceTransition_START))
			require.Empty(t, plan.GetError())

			applied, log := foundationApply(t, api, files, state, plan.GetFoundationPlanFile())

			require.Empty(t, applied.GetError())
			// The log does not name the workspace that the environment of
			// the provisioner selects.
			require.NotContains(t, log, "TF_WORKSPACE")
			require.Contains(t, log, "terraform environment variable: TF_INPUT=0")
			require.Contains(t, string(applied.GetState()), "192.168.0.0/16")
			require.NotContains(t, string(applied.GetState()), "10.0.0.0/8")
			requireOutputs(t, []*proto.FoundationOutput{
				foundationOutput("cidr", `"string"`, `"192.168.0.0/16"`),
			}, applied.GetFoundationOutputs())
		})
	}
}

// warningSession is a session that keeps the output of each log line it
// receives at warning level.
type warningSession struct {
	proto.DRPCProvisioner_SessionClient
	warnings []string
}

func (s *warningSession) Recv() (*proto.Response, error) {
	msg, err := s.DRPCProvisioner_SessionClient.Recv()
	if log := msg.GetLog(); log.GetLevel() == proto.LogLevel_WARN {
		s.warnings = append(s.warnings, log.GetOutput())
	}
	return msg, err
}

// An Apply runs with the provider versions of its Plan.
func TestFoundationInit_LockFile(t *testing.T) {
	t.Parallel()

	files := map[string]string{"main.tf": `terraform {
  required_providers {
    fake = { source = "example.com/coder/fake" }
  }
}`}
	// The provisioner of the Plan offers one version of the provider.
	_, planAPI := setupProvisioner(t, &provisionerServeOptions{
		cliConfigPath: writeFakeProviderMirror(t, "fake/1.0.0"),
	})
	planInit := func(t *testing.T) []byte {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, planAPI, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		init := foundationInit(t, sess, files, nil)
		require.Empty(t, init.GetError())
		require.Contains(t, string(importedLockFile(t, init.GetModuleFiles())), `version = "1.0.0"`)
		return init.GetModuleFiles()
	}
	applyInit := func(t *testing.T, moduleFiles []byte, packages ...string) (string, *proto.InitComplete) {
		t.Helper()
		_, api := setupProvisioner(t, &provisionerServeOptions{
			cliConfigPath: writeFakeProviderMirror(t, packages...),
		})
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		return foundationInitWithModules(t, sess, files, nil, moduleFiles)
	}
	// namedLockFileArchive is a module archive that holds the lock file
	// under the name.
	namedLockFileArchive := func(t *testing.T, name, lockFile string) []byte {
		t.Helper()
		return testutil.CreateTar(t, map[string]string{".terraform/coder/lockfiles/" + name + ".lock.hcl": lockFile})
	}
	// lockFileArchive is a module archive that holds the lock file, named
	// for a platform that is not this one.
	lockFileArchive := func(t *testing.T, lockFile string) []byte {
		t.Helper()
		return namedLockFileArchive(t, "plan9_mips", lockFile)
	}
	hash := regexp.MustCompile(`h1:[A-Za-z0-9+/=]+`)
	// applyInitWarnings is applyInit with the files of another version. It
	// returns the lock file of the session after the Init, or "" if it has
	// none, and the lines of the log that are warnings.
	applyInitWarnings := func(t *testing.T, versionFiles map[string]string, moduleFiles []byte) (string, *proto.InitComplete, string, string) {
		t.Helper()
		workDir := t.TempDir()
		_, api := setupProvisioner(t, &provisionerServeOptions{
			cliConfigPath: writeFakeProviderMirror(t, "fake/1.0.0", "fake/1.1.0"),
			workDir:       workDir,
		})
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := &warningSession{DRPCProvisioner_SessionClient: configure(ctx, t, api, &proto.Config{FoundationBuild: true})}
		defer sess.Close()
		log, init := foundationInitWithModules(t, sess, versionFiles, nil, moduleFiles)
		lockFile, err := os.ReadFile(sessionFile(t, workDir, ".terraform.lock.hcl"))
		if !os.IsNotExist(err) {
			require.NoError(t, err)
		}
		return log, init, string(lockFile), strings.Join(sess.warnings, "\n")
	}
	// applyInitLockFile is applyInitWarnings without the warnings.
	applyInitLockFile := func(t *testing.T, versionFiles map[string]string, moduleFiles []byte) (string, *proto.InitComplete, string) {
		t.Helper()
		log, init, lockFile, _ := applyInitWarnings(t, versionFiles, moduleFiles)
		return log, init, lockFile
	}

	t.Run("Installed", func(t *testing.T) {
		t.Parallel()
		log, init := applyInit(t, planInit(t), "fake/1.0.0", "fake/1.1.0")
		require.Empty(t, init.GetError())
		require.Contains(t, log, "example.com/coder/fake v1.0.0")
		require.NotContains(t, log, "example.com/coder/fake v1.1.0")
		// The Plan was made on this platform.
		require.NotContains(t, log, "The plan was made on")
	})

	// The provisioner of the Apply cannot install the version of the Plan.
	t.Run("NotOffered", func(t *testing.T) {
		t.Parallel()
		log, init := applyInit(t, planInit(t), "fake/1.1.0")
		require.Contains(t, init.GetError(), "initialize terraform")
		require.NotContains(t, log, "example.com/coder/fake v1.1.0")
		require.NotContains(t, log, "Retrying terraform init")
	})

	// The lock file of the archive is restored whatever platform it is
	// named for, and a warning says that the Plan was made on that platform.
	// The file here is the one this platform made, under another name: the
	// test does not show an Apply with the lock file of another platform.
	t.Run("NameOfAnotherPlatform", func(t *testing.T) {
		t.Parallel()
		planLockFile := string(importedLockFile(t, planInit(t)))

		log, init, lockFile, warnings := applyInitWarnings(t, files, lockFileArchive(t, planLockFile))

		require.Empty(t, init.GetError())
		require.Contains(t, log, "example.com/coder/fake v1.0.0")
		require.Equal(t, planLockFile, lockFile)
		require.Regexp(t, regexp.MustCompile(`The plan was made on plan9_mips and this provisioner daemon runs on ([a-z0-9]+_[a-z0-9]+)\. `+
			`The build goes through only if the lock file of the version holds the provider checksums of both platforms\. `+
			`To add them, run: terraform providers lock -platform=plan9_mips -platform=[a-z0-9]+_[a-z0-9]+`), warnings)
	})

	// A name that has not the form of a platform is in no line of the log.
	// The lock file is restored all the same.
	for _, tc := range []struct {
		name         string
		lockFileName string
	}{
		// The name starts with the name of a platform.
		{name: "NameWithASpaceAndASemicolon", lockFileName: "plan9_mips; reboot"},
		{name: "NameInCapitals", lockFileName: "LINUX_AMD64"},
		{name: "NameOfMoreThan32Bytes", lockFileName: strings.Repeat("a", 20) + "_" + strings.Repeat("b", 20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			planLockFile := string(importedLockFile(t, planInit(t)))

			log, init, lockFile, warnings := applyInitWarnings(t, files, namedLockFileArchive(t, tc.lockFileName, planLockFile))

			require.Empty(t, init.GetError())
			require.Equal(t, planLockFile, lockFile)
			// The session may hold other warnings, one for each TF_ variable
			// of the environment.
			require.Regexp(t, regexp.MustCompile(`(?m)^The lock file of the plan's archive is named for no platform\. `+
				`This provisioner daemon runs on [a-z0-9]+_[a-z0-9]+\.$`), warnings)
			for _, part := range []string{"plan9", "reboot", tc.lockFileName, "terraform providers lock"} {
				// The lock file itself is not named in a line either.
				require.NotContains(t, log, part)
			}
		})
	}

	// Terraform would add a hash to the lock file, and leaves it as it is.
	t.Run("HashNotAdded", func(t *testing.T) {
		t.Parallel()
		planLockFile := hash.ReplaceAllString(string(importedLockFile(t, planInit(t))), "zh:"+strings.Repeat("0", 64))

		log, init, lockFile := applyInitLockFile(t, files, lockFileArchive(t, planLockFile))

		require.Empty(t, init.GetError())
		require.Contains(t, log, "Provider lock file not updated")
		require.Equal(t, planLockFile, lockFile)
	})

	t.Run("HashDoesNotMatch", func(t *testing.T) {
		t.Parallel()
		planLockFile := hash.ReplaceAllString(string(importedLockFile(t, planInit(t))), "h1:"+strings.Repeat("A", 43)+"=")

		log, init, lockFile := applyInitLockFile(t, files, lockFileArchive(t, planLockFile))

		require.Contains(t, init.GetError(), "initialize terraform")
		require.Contains(t, log, "doesn't match any of the checksums")
		require.Equal(t, planLockFile, lockFile)
	})

	// The Plan left no lock file, so the Apply has none: the lock file of
	// the version's files is removed. Terraform needs one for the provider.
	t.Run("NoLockFile", func(t *testing.T) {
		t.Parallel()
		versionFiles := map[string]string{
			"main.tf":             files["main.tf"],
			".terraform.lock.hcl": string(importedLockFile(t, planInit(t))),
		}

		log, init, lockFile := applyInitLockFile(t, versionFiles, nil)

		require.Contains(t, init.GetError(), "initialize terraform")
		require.Contains(t, log, "Provider dependency changes detected")
		require.Empty(t, lockFile)
	})

	// With no provider to install there is nothing to lock.
	t.Run("NoProvider", func(t *testing.T) {
		t.Parallel()

		log, init, lockFile := applyInitLockFile(t, foundationNetwork("10.0.0.0/16"), nil)

		require.Empty(t, init.GetError())
		require.Empty(t, lockFile)
		// The archive holds no lock file, so the log names no platform.
		require.NotContains(t, log, "The plan was made on")
		require.NotContains(t, log, "is named for no platform")
	})

	// The error names the lock file and no directory of the host.
	t.Run("DirectoryOfTheVersion", func(t *testing.T) {
		t.Parallel()
		_, api := setupProvisioner(t, nil)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		versionFiles := map[string]string{
			"main.tf":                  files["main.tf"],
			".terraform.lock.hcl/keep": "a file in a directory with the name of the lock file",
		}

		_, init := foundationInitWithModules(t, sess, versionFiles, nil, nil)

		require.Equal(t, "remove lock file: remove .terraform.lock.hcl: directory not empty", init.GetError())
	})

	t.Run("TwoLockFiles", func(t *testing.T) {
		t.Parallel()
		planLockFile := string(importedLockFile(t, planInit(t)))
		moduleFiles := testutil.CreateTar(t, map[string]string{
			".terraform/coder/lockfiles/plan9_mips.lock.hcl":  planLockFile,
			".terraform/coder/lockfiles/plan9_amd64.lock.hcl": planLockFile,
		})

		_, init, _ := applyInitLockFile(t, files, moduleFiles)

		require.Equal(t, "the module archive of the plan holds 2 lock files", init.GetError())
	})
}

// A canceled apply of a foundation is interrupted and waited for, and its
// result is whole when Terraform ends well.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_Cancel(t *testing.T) {
	api, releasePath := setupWaitingProvisioner(t, "wait", time.Nanosecond)
	ctx := testutil.Context(t, testutil.WaitLong)
	sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
	defer sess.Close()
	require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

	err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{FoundationPlanFile: []byte("plan file")}}})
	require.NoError(t, err)
	requireLog(t, sess, "apply_start")
	err = sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{}}})
	require.NoError(t, err)
	requireLog(t, sess, "interrupt")

	// Terraform still runs, and ends when it chooses to.
	require.NoError(t, os.WriteFile(releasePath, nil, 0o600))
	requireLog(t, sess, "apply_end")
	_, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
	require.Empty(t, msg.GetApply().GetError())
	require.JSONEq(t, `{"version": 4, "serial": 1}`, string(msg.GetApply().GetState()))
	requireOutputs(t, []*proto.FoundationOutput{
		foundationOutput("region", `"string"`, `"eu-north-1"`),
	}, msg.GetApply().GetFoundationOutputs())
}

// The daemon cancels an apply that it has canceled once more, to kill it.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_KillAfterCancel(t *testing.T) {
	api, _ := setupWaitingProvisioner(t, "wait", 0)
	ctx := testutil.Context(t, testutil.WaitLong)
	sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
	defer sess.Close()
	require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

	err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{FoundationPlanFile: []byte("plan file")}}})
	require.NoError(t, err)
	requireLog(t, sess, "apply_start")
	err = sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{}}})
	require.NoError(t, err)
	requireLog(t, sess, "interrupt")
	err = sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{Kill: true}}})
	require.NoError(t, err)

	_, msg := readProvisionLog(t, sess)
	require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
	require.Contains(t, msg.GetApply().GetError(), "killed on request")
	require.JSONEq(t, `{"version": 4, "serial": 1}`, string(msg.GetApply().GetState()))
	require.Empty(t, msg.GetApply().GetFoundationOutputs())
}

// The result of an apply is as large as the connection to the daemon
// carries, and no larger.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationApply_Size(t *testing.T) {
	t.Run("OverFourMiB", func(t *testing.T) {
		size := drpcsdk.MaxMessageSize + 1
		binPath := fakeFoundationTerraform(t, "statefile", strconv.Itoa(size))
		_, api := setupProvisioner(t, &provisionerServeOptions{binaryPath: binPath})

		applied, _ := foundationApply(t, api, nil, nil, []byte("plan file"))

		require.Empty(t, applied.GetError())
		require.Len(t, applied.GetState(), size)
	})

	t.Run("TooLarge", func(t *testing.T) {
		binPath := fakeFoundationTerraform(t, "statefile", strconv.Itoa(drpcsdk.MaxProvisionerMessageSize))
		_, api := setupProvisioner(t, &provisionerServeOptions{binaryPath: binPath})

		applied, _ := foundationApply(t, api, nil, nil, []byte("plan file"))

		require.Regexp(t, `^apply result is \d+ bytes, above the `+strconv.Itoa(drpcsdk.MaxProvisionerMessageSize)+` byte message limit$`, applied.GetError())
		require.Empty(t, applied.GetState())
		require.Empty(t, applied.GetFoundationOutputs())
	})
}

// A cancel that asks for a kill ends the running command of a foundation
// build at once, whichever it is.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundation_Kill(t *testing.T) {
	kill := &proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{Kill: true}}}

	t.Run("Init", func(t *testing.T) {
		api, _ := setupWaitingProvisioner(t, "initwait", 0)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()

		require.NoError(t, sendInit(sess, testutil.CreateTar(t, nil)))
		requireLog(t, sess, "init_start")
		require.NoError(t, sess.Send(kill))

		_, msg := readProvisionLog(t, sess)
		require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
		require.Contains(t, msg.GetInit().GetError(), "killed on request")
	})

	t.Run("Plan", func(t *testing.T) {
		api, _ := setupWaitingProvisioner(t, "wait", 0)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

		require.NoError(t, sendPlan(sess, proto.WorkspaceTransition_START))
		requireLog(t, sess, "plan_start")
		require.NoError(t, sess.Send(kill))

		_, msg := readProvisionLog(t, sess)
		require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
		require.Contains(t, msg.GetPlan().GetError(), "killed on request")
	})

	// Outside a foundation build a canceled command is interrupted, and
	// killed by the exit timer.
	t.Run("NotAFoundationBuild", func(t *testing.T) {
		api, _ := setupWaitingProvisioner(t, "initwait", time.Nanosecond)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{})
		defer sess.Close()

		require.NoError(t, sendInit(sess, testutil.CreateTar(t, nil)))
		requireLog(t, sess, "init_start")
		require.NoError(t, sess.Send(kill))

		_, msg := readProvisionLog(t, sess)
		require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
		require.Contains(t, msg.GetInit().GetError(), "did not exit within the exit timeout")
	})
}

// foundationFileProvisioner is setupProvisioner with a fake Terraform that
// records the foundation file of each plan and apply. It returns the
// directory of the records.
func foundationFileProvisioner(t *testing.T) (proto.DRPCProvisionerClient, string) {
	t.Helper()

	records := t.TempDir()
	_, api := setupProvisioner(t, &provisionerServeOptions{
		binaryPath: fakeFoundationTerraform(t, "foundationfile", records),
	})
	return api, records
}

// requireFoundationFile checks what the step of the fake Terraform was
// given: a file of the session with the content, named by the environment.
// It returns the path of the file.
func requireFoundationFile(t *testing.T, records, step, want string) string {
	t.Helper()

	path, err := os.ReadFile(filepath.Join(records, step+".path"))
	require.NoError(t, err)
	require.Equal(t, "coder_foundation.json", filepath.Base(string(path)))
	require.Contains(t, filepath.Base(filepath.Dir(string(path))), "Session")
	got, err := os.ReadFile(filepath.Join(records, step+".json"))
	require.NoError(t, err)
	require.JSONEq(t, want, string(got))
	return string(path)
}

// Terraform gets the foundation file in every session.
//
//nolint:paralleltest // See TestFoundationPlan_Cancel.
func TestFoundationFile(t *testing.T) {
	// The modes below are checked with the umask that leaves a mode of 0644
	// as it is. The test and its subtests do not run in parallel.
	umask := unix.Umask(0o022)
	t.Cleanup(func() { unix.Umask(umask) })

	metadata := &proto.Metadata{FoundationId: "6f1a2c9e-3b7d-4e55-9a41-0c8d5e2f7b13", FoundationName: "platform"}
	outputs := []*proto.FoundationOutput{
		{Name: "namespace", Type: []byte(`"string"`), Value: []byte(`"coder-workspaces"`)},
		{Name: "token", Type: []byte(`"string"`), Value: []byte(`"secret"`), Sensitive: true},
		{Name: "zones", Type: []byte(`["list","string"]`), Value: []byte(`["a","b"]`)},
	}
	plan := func(t *testing.T, sess proto.DRPCProvisioner_SessionClient, request *proto.PlanRequest) *proto.PlanComplete {
		t.Helper()
		err := sess.Send(&proto.Request{Type: &proto.Request_Plan{Plan: request}})
		require.NoError(t, err)
		_, msg := readProvisionLog(t, sess)
		require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
		return msg.GetPlan()
	}
	apply := func(t *testing.T, sess proto.DRPCProvisioner_SessionClient, request *proto.ApplyRequest) *proto.ApplyComplete {
		t.Helper()
		err := sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: request}})
		require.NoError(t, err)
		_, msg := readProvisionLog(t, sess)
		require.NotNil(t, msg.GetApply(), "got %T", msg.Type)
		return msg.GetApply()
	}

	//nolint:paralleltest // See TestFoundationPlan_Cancel.
	t.Run("Template", func(t *testing.T) {
		api, records := foundationFileProvisioner(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{})
		defer sess.Close()
		require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

		const want = `{
			"id": "6f1a2c9e-3b7d-4e55-9a41-0c8d5e2f7b13",
			"name": "platform",
			"foundation_build": false,
			"outputs": {
				"namespace": {"type": "string", "sensitive": false, "value": "coder-workspaces"},
				"token": {"type": "string", "sensitive": true, "value": "secret"},
				"zones": {"type": ["list", "string"], "sensitive": false, "value": ["a", "b"]}
			}
		}`
		planned := plan(t, sess, &proto.PlanRequest{Metadata: metadata, FoundationOutputs: outputs})
		require.Empty(t, planned.GetError())
		path := requireFoundationFile(t, records, "plan", want)
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

		// The Apply of the session gets the file that its Plan wrote.
		applied := apply(t, sess, &proto.ApplyRequest{Metadata: metadata})
		require.Empty(t, applied.GetError())
		require.Equal(t, path, requireFoundationFile(t, records, "apply", want))

		// The file goes with the directory of the session.
		require.NoError(t, sess.Close())
		testutil.Eventually(ctx, t, func(context.Context) bool {
			_, err := os.Stat(path)
			return errors.Is(err, os.ErrNotExist)
		}, testutil.IntervalFast)
	})

	// A template that is attached to no foundation.
	//nolint:paralleltest // See TestFoundationPlan_Cancel.
	t.Run("NoFoundation", func(t *testing.T) {
		api, records := foundationFileProvisioner(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{})
		defer sess.Close()
		require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

		planned := plan(t, sess, &proto.PlanRequest{Metadata: &proto.Metadata{}})

		require.Empty(t, planned.GetError())
		requireFoundationFile(t, records, "plan", `{"id": "", "name": "", "foundation_build": false, "outputs": {}}`)
	})

	// A file of that name among the version's files is replaced.
	//nolint:paralleltest // See TestFoundationPlan_Cancel.
	t.Run("FileOfTheVersion", func(t *testing.T) {
		api, records := foundationFileProvisioner(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{})
		defer sess.Close()
		files := map[string]string{"coder_foundation.json": `{"id": "from-the-files"}`}
		require.Empty(t, foundationInit(t, sess, files, nil).GetError())

		planned := plan(t, sess, &proto.PlanRequest{Metadata: &proto.Metadata{}})

		require.Empty(t, planned.GetError())
		path := requireFoundationFile(t, records, "plan", `{"id": "", "name": "", "foundation_build": false, "outputs": {}}`)
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	})

	//nolint:paralleltest // See TestFoundationPlan_Cancel.
	t.Run("OutputNotJSON", func(t *testing.T) {
		api, _ := foundationFileProvisioner(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{})
		defer sess.Close()
		require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

		planned := plan(t, sess, &proto.PlanRequest{Metadata: metadata, FoundationOutputs: []*proto.FoundationOutput{
			{Name: "namespace", Value: []byte(`"coder-workspaces"`)},
		}})

		require.Equal(t, `the type or the value of the foundation output "namespace" is not JSON`, planned.GetError())
	})

	// The build of the foundation itself: its ID and name, and no outputs.
	const wantFoundationBuild = `{
		"id": "6f1a2c9e-3b7d-4e55-9a41-0c8d5e2f7b13",
		"name": "platform",
		"foundation_build": true,
		"outputs": {}
	}`

	//nolint:paralleltest // See TestFoundationPlan_Cancel.
	t.Run("FoundationPlan", func(t *testing.T) {
		api, records := foundationFileProvisioner(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

		planned := plan(t, sess, &proto.PlanRequest{
			Metadata:              metadata,
			FoundationOutputs:     outputs,
			RichParameterValues:   []*proto.RichParameterValue{{Name: "region", Value: "parameter-of-the-request"}},
			ExternalAuthProviders: []*proto.ExternalAuthProvider{{Id: "github", AccessToken: "token-of-the-request"}},
		})

		require.Empty(t, planned.GetError())
		requireFoundationFile(t, records, "plan", wantFoundationBuild)
		// The plan gets no parameter and no external auth value.
		environment, err := os.ReadFile(filepath.Join(records, "plan.env"))
		require.NoError(t, err)
		require.Contains(t, string(environment), "CODER_FOUNDATION_FILE=")
		require.NotContains(t, string(environment), "parameter-of-the-request")
		require.NotContains(t, string(environment), "token-of-the-request")
	})

	// The session of an Apply has no Plan before it.
	//nolint:paralleltest // See TestFoundationPlan_Cancel.
	t.Run("FoundationApply", func(t *testing.T) {
		api, records := foundationFileProvisioner(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		sess := configure(ctx, t, api, &proto.Config{FoundationBuild: true})
		defer sess.Close()
		require.Empty(t, foundationInit(t, sess, nil, nil).GetError())

		applied := apply(t, sess, &proto.ApplyRequest{Metadata: metadata, FoundationPlanFile: []byte("plan file")})

		require.Empty(t, applied.GetError())
		requireFoundationFile(t, records, "apply", wantFoundationBuild)
	})

	// The version's files hold a directory of that name, which the
	// provisioner does not remove. The error names the file by its path in
	// the directory of the session.
	const wantNotReplaced = `remove foundation file "coder_foundation.json": remove coder_foundation.json: directory not empty`
	for _, tc := range []struct {
		name   string
		config *proto.Config
		// step runs the step that writes the file and returns its error.
		step func(t *testing.T, sess proto.DRPCProvisioner_SessionClient) string
	}{
		{
			name:   "TemplatePlanCannotReplace",
			config: &proto.Config{},
			step: func(t *testing.T, sess proto.DRPCProvisioner_SessionClient) string {
				return plan(t, sess, &proto.PlanRequest{Metadata: metadata}).GetError()
			},
		},
		{
			name:   "FoundationPlanCannotReplace",
			config: &proto.Config{FoundationBuild: true},
			step: func(t *testing.T, sess proto.DRPCProvisioner_SessionClient) string {
				return plan(t, sess, &proto.PlanRequest{Metadata: metadata}).GetError()
			},
		},
		{
			name:   "FoundationApplyCannotReplace",
			config: &proto.Config{FoundationBuild: true},
			step: func(t *testing.T, sess proto.DRPCProvisioner_SessionClient) string {
				return apply(t, sess, &proto.ApplyRequest{Metadata: metadata, FoundationPlanFile: []byte("plan file")}).GetError()
			},
		},
	} {
		//nolint:paralleltest // See TestFoundationPlan_Cancel.
		t.Run(tc.name, func(t *testing.T) {
			api, _ := foundationFileProvisioner(t)
			ctx := testutil.Context(t, testutil.WaitLong)
			sess := configure(ctx, t, api, tc.config)
			defer sess.Close()
			files := map[string]string{"coder_foundation.json/kept": "a file of the version"}
			require.Empty(t, foundationInit(t, sess, files, nil).GetError())

			require.Equal(t, wantNotReplaced, tc.step(t, sess))
		})
	}
}
