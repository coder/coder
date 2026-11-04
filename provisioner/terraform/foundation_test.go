//go:build linux || darwin

package terraform_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// foundationMetadata is the metadata coderd sends for a foundation's own
// build.
func foundationMetadata(transition proto.WorkspaceTransition) *proto.Metadata {
	return &proto.Metadata{
		CoderUrl:              "https://coder.example.com",
		WorkspaceTransition:   transition,
		FoundationId:          "9f0c8a8e-5c4f-4d7e-8f43-0b0f3c8f8d61",
		FoundationName:        "network",
		FoundationTemplateIds: []string{"0d8f5a62-27b8-4a8e-a6f6-08a1c5a1f6b5"},
	}
}

// workspaceMetadata is the metadata coderd sends for a workspace build
// without a foundation.
func workspaceMetadata(transition proto.WorkspaceTransition) *proto.Metadata {
	return &proto.Metadata{
		CoderUrl:            "https://coder.example.com",
		WorkspaceTransition: transition,
		WorkspaceId:         "5b1fb1a9-2a62-4c8b-9a0c-3e4c3f7e9a10",
		WorkspaceBuildId:    "e2b1f0a4-6d3b-4f8e-9b7c-1a2d3c4e5f60",
		WorkspaceName:       "dev",
		WorkspaceOwner:      "alice",
		TemplateId:          "0d8f5a62-27b8-4a8e-a6f6-08a1c5a1f6b5",
		TemplateVersionId:   "c6d7e8f9-0a1b-4c2d-8e3f-4a5b6c7d8e9f",
	}
}

// consumerMetadata is the metadata coderd sends for a workspace build that
// reads a foundation's outputs.
func consumerMetadata(outputs []*proto.FoundationOutput) *proto.Metadata {
	return &proto.Metadata{
		CoderUrl:              "https://coder.example.com",
		WorkspaceTransition:   proto.WorkspaceTransition_START,
		WorkspaceId:           "5b1fb1a9-2a62-4c8b-9a0c-3e4c3f7e9a10",
		WorkspaceBuildId:      "e2b1f0a4-6d3b-4f8e-9b7c-1a2d3c4e5f60",
		WorkspaceName:         "dev",
		WorkspaceOwner:        "alice",
		TemplateId:            "0d8f5a62-27b8-4a8e-a6f6-08a1c5a1f6b5",
		TemplateVersionId:     "c6d7e8f9-0a1b-4c2d-8e3f-4a5b6c7d8e9f",
		FoundationId:          "9f0c8a8e-5c4f-4d7e-8f43-0b0f3c8f8d61",
		FoundationName:        "network",
		FoundationTemplateIds: []string{"0d8f5a62-27b8-4a8e-a6f6-08a1c5a1f6b5"},
		FoundationSnapshotId:  "7a6b5c4d-3e2f-4a1b-9c8d-7e6f5a4b3c2d",
		FoundationOutputs:     outputs,
	}
}

func foundationSession(t *testing.T, opts *provisionerServeOptions, files map[string]string) proto.DRPCProvisioner_SessionClient {
	t.Helper()
	ctx, api := setupProvisioner(t, opts)
	sess := configure(ctx, t, api, &proto.Config{})
	initComplete := sendInitAndGetResp(t, sess, testutil.CreateTar(t, files))
	require.Empty(t, initComplete.GetError())
	return sess
}

// provisionWithLogs sends req and returns the response that completes it,
// with the logs sent before it.
func provisionWithLogs(t *testing.T, sess proto.DRPCProvisioner_SessionClient, req *proto.Request) (*proto.Response, []*proto.Log) {
	t.Helper()
	require.NoError(t, sess.Send(req))
	var logs []*proto.Log
	for {
		msg, err := sess.Recv()
		require.NoError(t, err)
		if log := msg.GetLog(); log != nil {
			t.Logf("log: [%s] %s", log.GetLevel(), log.GetOutput())
			logs = append(logs, log)
			continue
		}
		return msg, logs
	}
}

func foundationPlan(t *testing.T, sess proto.DRPCProvisioner_SessionClient, req *proto.PlanRequest) (*proto.PlanComplete, []*proto.Log) {
	t.Helper()
	resp, logs := provisionWithLogs(t, sess, &proto.Request{Type: &proto.Request_Plan{Plan: req}})
	plan := resp.GetPlan()
	require.NotNil(t, plan)
	return plan, logs
}

func foundationApply(t *testing.T, sess proto.DRPCProvisioner_SessionClient, metadata *proto.Metadata) (*proto.ApplyComplete, []*proto.Log) {
	t.Helper()
	resp, logs := provisionWithLogs(t, sess, &proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{
		Metadata: metadata,
	}}})
	apply := resp.GetApply()
	require.NotNil(t, apply)
	return apply, logs
}

type wantOutputChange struct {
	actions            []string
	afterUnknown       bool
	sensitive          bool
	typeChanged        bool
	sensitivityChanged bool
}

func requirePlanSummary(t *testing.T, summary *proto.FoundationPlanSummary, resources map[string][]string, outputs map[string]wantOutputChange) {
	t.Helper()
	require.NotNil(t, summary)
	gotResources := map[string][]string{}
	for _, change := range summary.GetResourceChanges() {
		gotResources[change.GetAddress()] = change.GetActions()
	}
	require.Equal(t, resources, gotResources)
	gotOutputs := map[string]wantOutputChange{}
	for _, change := range summary.GetOutputChanges() {
		gotOutputs[change.GetName()] = wantOutputChange{
			actions:            change.GetActions(),
			afterUnknown:       change.GetAfterUnknown(),
			sensitive:          change.GetSensitive(),
			typeChanged:        change.GetTypeChanged(),
			sensitivityChanged: change.GetSensitivityChanged(),
		}
	}
	require.Equal(t, outputs, gotOutputs)
}

// requireNoValues requires a plan summary to carry none of values.
func requireNoValues(t *testing.T, summary *proto.FoundationPlanSummary, values ...string) {
	t.Helper()
	encoded, err := protojson.Marshal(summary)
	require.NoError(t, err)
	for _, value := range values {
		require.NotContains(t, string(encoded), value)
	}
}

func foundationOutputsByName(outputs []*proto.FoundationOutput) map[string]*proto.FoundationOutput {
	byName := map[string]*proto.FoundationOutput{}
	for _, output := range outputs {
		byName[output.GetName()] = output
	}
	return byName
}

func requireOutput(t *testing.T, outputs map[string]*proto.FoundationOutput, name, value, outputType string, sensitive bool) {
	t.Helper()
	output, ok := outputs[name]
	require.True(t, ok, "missing output %q", name)
	require.JSONEq(t, value, string(output.GetValue()), "value of %q", name)
	require.JSONEq(t, outputType, string(output.GetType()), "type of %q", name)
	require.Equal(t, sensitive, output.GetSensitive(), "sensitivity of %q", name)
}

func TestFoundationBuild(t *testing.T) {
	t.Parallel()

	const outputsTF = `
output "plain" {
  value = "plain-value"
}
output "secret" {
  value     = "s3cret-value"
  sensitive = true
}
output "nested" {
  value = {
    list = [1, 2]
    map  = { a = "nested-value" }
  }
}
output "computed" {
  value = terraform_data.changed.output
}
`
	initial := map[string]string{"main.tf": `
resource "terraform_data" "kept" {
  input = "kept-value"
}
resource "terraform_data" "changed" {
  input = "input-before"
}
resource "terraform_data" "removed" {
  input = "removed-value"
}
resource "terraform_data" "replaced" {
  triggers_replace = "replace-1"
}
output "gone" {
  value = "gone-value"
}
` + outputsTF}
	changed := map[string]string{"main.tf": `
resource "terraform_data" "kept" {
  input = "kept-value"
}
resource "terraform_data" "changed" {
  input = "input-after"
}
resource "terraform_data" "replaced" {
  triggers_replace = "replace-2"
}
` + outputsTF}
	values := []string{"kept-value", "input-before", "input-after", "removed-value", "replace-1", "replace-2", "plain-value", "s3cret-value", "nested-value", "gone-value"}

	// Plan and apply the initial version.
	sess := foundationSession(t, nil, initial)
	start := foundationMetadata(proto.WorkspaceTransition_START)
	plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: start})
	require.Empty(t, plan.GetError())
	require.Empty(t, plan.GetPlan(), "foundation builds must not send the raw plan")
	requirePlanSummary(t, plan.GetFoundationPlanSummary(), map[string][]string{
		"terraform_data.changed":  {"create"},
		"terraform_data.kept":     {"create"},
		"terraform_data.removed":  {"create"},
		"terraform_data.replaced": {"create"},
	}, map[string]wantOutputChange{
		"computed": {actions: []string{"create"}, afterUnknown: true},
		"gone":     {actions: []string{"create"}},
		"nested":   {actions: []string{"create"}},
		"plain":    {actions: []string{"create"}},
		"secret":   {actions: []string{"create"}, sensitive: true},
	})
	requireNoValues(t, plan.GetFoundationPlanSummary(), values...)

	apply, _ := foundationApply(t, sess, start)
	require.Empty(t, apply.GetError())
	require.NotEmpty(t, apply.GetState())
	require.True(t, apply.GetStateIsAuthoritative())
	outputs := foundationOutputsByName(apply.GetFoundationOutputs())
	require.Len(t, outputs, 5)
	requireOutput(t, outputs, "plain", `"plain-value"`, `"string"`, false)
	requireOutput(t, outputs, "secret", `"s3cret-value"`, `"string"`, true)
	requireOutput(t, outputs, "computed", `"input-before"`, `"string"`, false)
	requireOutput(t, outputs, "gone", `"gone-value"`, `"string"`, false)
	requireOutput(t, outputs, "nested",
		`{"list": [1, 2], "map": {"a": "nested-value"}}`,
		`["object", {"list": ["tuple", ["number", "number"]], "map": ["object", {"a": "string"}]}]`,
		false)
	state := apply.GetState()

	// Plan a version that updates, deletes and replaces resources.
	sess = foundationSession(t, nil, changed)
	plan, _ = foundationPlan(t, sess, &proto.PlanRequest{Metadata: start, State: state})
	require.Empty(t, plan.GetError())
	require.Empty(t, plan.GetPlan())
	requirePlanSummary(t, plan.GetFoundationPlanSummary(), map[string][]string{
		"terraform_data.changed":  {"update"},
		"terraform_data.removed":  {"delete"},
		"terraform_data.replaced": {"delete", "create"},
	}, map[string]wantOutputChange{
		"computed": {actions: []string{"update"}, afterUnknown: true},
		"gone":     {actions: []string{"delete"}},
		"nested":   {actions: []string{"no-op"}},
		"plain":    {actions: []string{"no-op"}},
		"secret":   {actions: []string{"no-op"}, sensitive: true},
	})
	requireNoValues(t, plan.GetFoundationPlanSummary(), values...)

	// Destroy uses the existing destroy path, and clears the outputs.
	sess = foundationSession(t, nil, initial)
	destroy := foundationMetadata(proto.WorkspaceTransition_DESTROY)
	plan, _ = foundationPlan(t, sess, &proto.PlanRequest{Metadata: destroy, State: state})
	require.Empty(t, plan.GetError())
	require.Empty(t, plan.GetPlan())
	requirePlanSummary(t, plan.GetFoundationPlanSummary(), map[string][]string{
		"terraform_data.changed":  {"delete"},
		"terraform_data.kept":     {"delete"},
		"terraform_data.removed":  {"delete"},
		"terraform_data.replaced": {"delete"},
	}, map[string]wantOutputChange{
		"computed": {actions: []string{"delete"}},
		"gone":     {actions: []string{"delete"}},
		"nested":   {actions: []string{"delete"}},
		"plain":    {actions: []string{"delete"}},
		"secret":   {actions: []string{"delete"}, sensitive: true},
	})
	apply, _ = foundationApply(t, sess, destroy)
	require.Empty(t, apply.GetError())
	require.True(t, apply.GetStateIsAuthoritative())
	require.Empty(t, apply.GetFoundationOutputs())
}

func TestFoundationBuild_DestroyWithoutState(t *testing.T) {
	t.Parallel()

	sess := foundationSession(t, nil, map[string]string{"main.tf": `resource "terraform_data" "a" {}`})
	destroy := foundationMetadata(proto.WorkspaceTransition_DESTROY)
	plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: destroy})
	require.Empty(t, plan.GetError())
	requirePlanSummary(t, plan.GetFoundationPlanSummary(), map[string][]string{}, map[string]wantOutputChange{})
	apply, _ := foundationApply(t, sess, destroy)
	require.Empty(t, apply.GetError())
	require.Empty(t, apply.GetState())
	require.True(t, apply.GetStateIsAuthoritative())
}

func TestFoundationBuild_BreakingOutputChanges(t *testing.T) {
	t.Parallel()

	initial := map[string]string{"main.tf": `
resource "terraform_data" "source" {
  input = "source-before"
}
output "typed" {
  value = "5"
}
output "list_to_set" {
  value = tolist(["element"])
}
output "flip_on" {
  value = "flip-on-value"
}
output "flip_off" {
  value     = "flip-off-value"
  sensitive = true
}
output "becomes_unknown" {
  value = terraform_data.source.output
}
output "unchanged" {
  value = "unchanged-value"
}
output "deleted" {
  value = "deleted-value"
}
`}
	changed := map[string]string{"main.tf": `
resource "terraform_data" "source" {
  input = "source-after"
}
output "typed" {
  value = 5
}
output "list_to_set" {
  value = toset(["element"])
}
output "flip_on" {
  value     = "flip-on-value"
  sensitive = true
}
output "flip_off" {
  value = "flip-off-value"
}
output "becomes_unknown" {
  value = terraform_data.source.output
}
output "unchanged" {
  value = "unchanged-value"
}
output "new" {
  value = "new-value"
}
`}

	// Without a state, every output is new.
	sess := foundationSession(t, nil, initial)
	start := foundationMetadata(proto.WorkspaceTransition_START)
	plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: start})
	require.Empty(t, plan.GetError())
	requirePlanSummary(t, plan.GetFoundationPlanSummary(), map[string][]string{
		"terraform_data.source": {"create"},
	}, map[string]wantOutputChange{
		"becomes_unknown": {actions: []string{"create"}, afterUnknown: true},
		"deleted":         {actions: []string{"create"}},
		"flip_off":        {actions: []string{"create"}, sensitive: true},
		"flip_on":         {actions: []string{"create"}},
		"list_to_set":     {actions: []string{"create"}},
		"typed":           {actions: []string{"create"}},
		"unchanged":       {actions: []string{"create"}},
	})
	apply, _ := foundationApply(t, sess, start)
	require.Empty(t, apply.GetError())

	// The plan compares the outputs with the state it starts from.
	sess = foundationSession(t, nil, changed)
	plan, _ = foundationPlan(t, sess, &proto.PlanRequest{Metadata: start, State: apply.GetState()})
	require.Empty(t, plan.GetError())
	requirePlanSummary(t, plan.GetFoundationPlanSummary(), map[string][]string{
		"terraform_data.source": {"update"},
	}, map[string]wantOutputChange{
		"becomes_unknown": {actions: []string{"update"}, afterUnknown: true},
		"deleted":         {actions: []string{"delete"}},
		"flip_off":        {actions: []string{"update"}, sensitive: true, sensitivityChanged: true},
		"flip_on":         {actions: []string{"update"}, sensitive: true, sensitivityChanged: true},
		"list_to_set":     {actions: []string{"update"}, typeChanged: true},
		"new":             {actions: []string{"create"}},
		"typed":           {actions: []string{"update"}, typeChanged: true},
		"unchanged":       {actions: []string{"no-op"}},
	})
}

func TestFoundationBuild_OutputsSizeLimit(t *testing.T) {
	t.Parallel()

	// 1024 chunks of 64 bytes take the whole limit before encoding.
	const large = `join("", [for i in range(1024) : "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"])`

	t.Run("Known", func(t *testing.T) {
		t.Parallel()

		sess := foundationSession(t, nil, map[string]string{"main.tf": `
output "large" {
  value = ` + large + `
}
`})
		plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: foundationMetadata(proto.WorkspaceTransition_START)})
		require.Contains(t, plan.GetError(), "exceeds the limit of 65536 bytes (64 KiB)")
		require.Contains(t, plan.GetError(), "without counting outputs whose values are not known until apply")
		require.Nil(t, plan.GetFoundationPlanSummary())
	})

	t.Run("Unknown", func(t *testing.T) {
		t.Parallel()

		// The value is not known until apply, so the plan cannot count it.
		sess := foundationSession(t, nil, map[string]string{"main.tf": `
resource "terraform_data" "large" {
  input = ` + large + `
}
output "large" {
  value = terraform_data.large.output
}
`})
		plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: foundationMetadata(proto.WorkspaceTransition_START)})
		require.Empty(t, plan.GetError())
		requirePlanSummary(t, plan.GetFoundationPlanSummary(), map[string][]string{
			"terraform_data.large": {"create"},
		}, map[string]wantOutputChange{
			"large": {actions: []string{"create"}, afterUnknown: true},
		})
	})
}

func TestFoundationBuild_ApplyFailure(t *testing.T) {
	t.Parallel()

	sess := foundationSession(t, nil, map[string]string{"main.tf": `
resource "terraform_data" "created" {
  input = "created"
}
resource "terraform_data" "failed" {
  depends_on = [terraform_data.created]
  provisioner "local-exec" {
    command = "exit 1"
  }
}
output "value" {
  value = terraform_data.created.output
}
`})
	start := foundationMetadata(proto.WorkspaceTransition_START)
	plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: start})
	require.Empty(t, plan.GetError())

	// Terraform exits with status 1 and writes the state, which keeps the
	// resource it created.
	apply, _ := foundationApply(t, sess, start)
	require.Contains(t, apply.GetError(), "exit status 1")
	require.Contains(t, string(apply.GetState()), "terraform_data")
	require.Contains(t, string(apply.GetState()), `"created"`)
	require.True(t, apply.GetStateIsAuthoritative())
	require.Empty(t, apply.GetFoundationOutputs())
}

func TestFoundationBuild_ApplyCanceled(t *testing.T) {
	t.Parallel()

	files := map[string]string{"main.tf": `
resource "terraform_data" "created" {
  input = "created"
}
resource "terraform_data" "slow" {
  depends_on = [terraform_data.created]
  provisioner "local-exec" {
    command = "sleep 10"
  }
}
`}

	// cancelApply plans, then cancels the apply once the slow provisioner
	// runs, and returns the result of the apply.
	cancelApply := func(t *testing.T, sess proto.DRPCProvisioner_SessionClient) *proto.ApplyComplete {
		start := foundationMetadata(proto.WorkspaceTransition_START)
		plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: start})
		require.Empty(t, plan.GetError())

		require.NoError(t, sess.Send(&proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{
			Metadata: start,
		}}}))
		canceled := false
		for {
			msg, err := sess.Recv()
			require.NoError(t, err)
			if log := msg.GetLog(); log != nil {
				t.Logf("log: [%s] %s", log.GetLevel(), log.GetOutput())
				if !canceled && strings.Contains(log.GetOutput(), "terraform_data.slow: Provisioning with 'local-exec'") {
					require.NoError(t, sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{}}}))
					canceled = true
				}
				continue
			}
			apply := msg.GetApply()
			require.NotNil(t, apply)
			require.True(t, canceled, "apply finished before it was canceled")
			return apply
		}
	}

	t.Run("Graceful", func(t *testing.T) {
		t.Parallel()

		// Terraform stops the provisioner, writes its state and exits with
		// status 1, so the state is authoritative.
		apply := cancelApply(t, foundationSession(t, nil, files))
		require.Contains(t, apply.GetError(), "exit status 1")
		require.Contains(t, string(apply.GetState()), `"created"`)
		require.True(t, apply.GetStateIsAuthoritative())
	})
}

// heldStateServer serves a Terraform state to the http backend of a
// terraform_remote_state data source, but holds every request until release
// is called. Terraform waits for a data source read in progress before it
// exits on an interrupt, so the server decides how long Terraform takes to
// exit.
type heldStateServer struct {
	url string
	// requested is closed when Terraform starts to read the state.
	requested chan struct{}
	// dropped is closed when Terraform closes a connection before its state
	// is served, which happens when Terraform is killed.
	dropped chan struct{}
	release func()
}

func newHeldStateServer(t *testing.T) *heldStateServer {
	t.Helper()
	var requestedOnce, droppedOnce, releaseOnce sync.Once
	released := make(chan struct{})
	s := &heldStateServer{
		requested: make(chan struct{}),
		dropped:   make(chan struct{}),
		release:   func() { releaseOnce.Do(func() { close(released) }) },
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedOnce.Do(func() { close(s.requested) })
		select {
		case <-released:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":4,"terraform_version":"1.0.0","serial":1,"lineage":"held","outputs":{},"resources":[]}`))
		case <-r.Context().Done():
			droppedOnce.Do(func() { close(s.dropped) })
		}
	}))
	// Close waits for requests in progress, so callers must release them
	// first.
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *heldStateServer) isDropped() bool {
	select {
	case <-s.dropped:
		return true
	default:
		return false
	}
}

// TestFoundationBuild_CanceledNotKilled cancels a Plan and an Apply while
// Terraform reads a data source that does not answer until the test lets it,
// so that Terraform takes longer than the exit timeout to exit.
func TestFoundationBuild_CanceledNotKilled(t *testing.T) {
	t.Parallel()

	const exitTimeout = time.Millisecond

	// cancelHeld sends req and cancels it once Terraform reads the held state.
	// When waitForExit is set, it requires Terraform to keep running well past
	// the exit timeout after the interrupt, and then releases the state. It
	// returns the response that completes req.
	cancelHeld := func(t *testing.T, sess proto.DRPCProvisioner_SessionClient, server *heldStateServer, req *proto.Request, waitForExit bool) *proto.Response {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		require.NoError(t, sess.Send(req))
		testutil.TryReceive(ctx, t, server.requested)
		require.NoError(t, sess.Send(&proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{}}}))
		interrupted := false
		for {
			msg, err := sess.Recv()
			require.NoError(t, err)
			log := msg.GetLog()
			if log == nil {
				if waitForExit {
					require.True(t, interrupted, "request finished before Terraform was interrupted")
				}
				return msg
			}
			t.Logf("log: [%s] %s", log.GetLevel(), log.GetOutput())
			if waitForExit && !interrupted && strings.Contains(log.GetOutput(), "Interrupt received") {
				interrupted = true
				require.Never(t, server.isDropped, testutil.IntervalMedium, testutil.IntervalFast, "Terraform was killed")
				server.release()
			}
		}
	}

	// heldSession starts a session for template, formatted with the address
	// of a new held state server.
	heldSession := func(t *testing.T, template string) (proto.DRPCProvisioner_SessionClient, *heldStateServer) {
		t.Helper()
		server := newHeldStateServer(t)
		sess := foundationSession(t, &provisionerServeOptions{exitTimeout: exitTimeout}, map[string]string{
			"main.tf": fmt.Sprintf(template, server.url),
		})
		// The provisioner waits for a foundation build to exit before it
		// shuts down, so the state must be released first. Cleanups run in
		// reverse order.
		t.Cleanup(server.release)
		return sess, server
	}

	// requireKilled requires Terraform to have been killed while it read the
	// held state, or to have read it to the end.
	requireKilled := func(t *testing.T, server *heldStateServer, killed bool) {
		t.Helper()
		if killed {
			// The connection closes when Terraform exits, which can be
			// noticed after the response is sent.
			testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, server.dropped)
			return
		}
		require.False(t, server.isDropped(), "Terraform was killed")
	}

	t.Run("Plan", func(t *testing.T) {
		t.Parallel()

		// Without dependencies, the data source is read during the plan.
		template := `
data "terraform_remote_state" "held" {
  backend = "http"
  config = {
    address = %q
  }
}
`
		plan := func(t *testing.T, metadata *proto.Metadata, waitForExit bool) *proto.PlanComplete {
			sess, server := heldSession(t, template)
			resp := cancelHeld(t, sess, server, &proto.Request{Type: &proto.Request_Plan{Plan: &proto.PlanRequest{
				Metadata: metadata,
			}}}, waitForExit)
			require.NotNil(t, resp.GetPlan())
			requireKilled(t, server, !waitForExit)
			return resp.GetPlan()
		}

		t.Run("Foundation", func(t *testing.T) {
			t.Parallel()

			plan := plan(t, foundationMetadata(proto.WorkspaceTransition_START), true)
			require.Contains(t, plan.GetError(), "exit status 1")
			require.NotContains(t, plan.GetError(), "did not exit within the exit timeout")
		})

		t.Run("Workspace", func(t *testing.T) {
			t.Parallel()

			plan := plan(t, workspaceMetadata(proto.WorkspaceTransition_START), false)
			require.Contains(t, plan.GetError(), "did not exit within the exit timeout")
		})
	})

	t.Run("Apply", func(t *testing.T) {
		t.Parallel()

		// The data source depends on a resource the plan creates, so it is
		// read during the apply. The interrupt then stops Terraform before it
		// creates the resource that depends on the data source.
		template := `
resource "terraform_data" "created" {
  input = "created"
}
data "terraform_remote_state" "held" {
  depends_on = [terraform_data.created]
  backend    = "http"
  config = {
    address = %q
  }
}
resource "terraform_data" "skipped" {
  depends_on = [data.terraform_remote_state.held]
}
`
		apply := func(t *testing.T, metadata *proto.Metadata, waitForExit bool) *proto.ApplyComplete {
			sess, server := heldSession(t, template)
			plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: metadata})
			require.Empty(t, plan.GetError())

			resp := cancelHeld(t, sess, server, &proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{
				Metadata: metadata,
			}}}, waitForExit)
			require.NotNil(t, resp.GetApply())
			requireKilled(t, server, !waitForExit)
			return resp.GetApply()
		}

		t.Run("Foundation", func(t *testing.T) {
			t.Parallel()

			// Terraform finishes reading the data source, writes its state
			// and exits with status 1, so the state is authoritative.
			apply := apply(t, foundationMetadata(proto.WorkspaceTransition_START), true)
			require.Contains(t, apply.GetError(), "exit status 1")
			require.NotContains(t, apply.GetError(), "did not exit within the exit timeout")
			require.Contains(t, string(apply.GetState()), `"created"`)
			require.NotContains(t, string(apply.GetState()), `"skipped"`)
			require.True(t, apply.GetStateIsAuthoritative())
		})

		t.Run("Workspace", func(t *testing.T) {
			t.Parallel()

			// The exit timeout ends before Terraform exits, so it is stopped
			// by force and its state cannot be trusted.
			apply := apply(t, workspaceMetadata(proto.WorkspaceTransition_START), false)
			require.Contains(t, apply.GetError(), "did not exit within the exit timeout")
			require.False(t, apply.GetStateIsAuthoritative())
		})
	})
}

func TestFoundationConsumer(t *testing.T) {
	t.Parallel()

	// Apply a foundation to get outputs as Terraform reports them.
	sess := foundationSession(t, nil, map[string]string{"main.tf": `
output "registry" {
  value = "https://registry.example.com"
}
output "database_url" {
  value     = "postgres://user:s3cret@db"
  sensitive = true
}
output "cidrs" {
  value = tomap({ a = "10.0.0.0/8", b = "192.168.0.0/16" })
}
output "pools" {
  value = [{ name = "gpu", sizes = toset([1, 2]) }]
}
`})
	start := foundationMetadata(proto.WorkspaceTransition_START)
	plan, _ := foundationPlan(t, sess, &proto.PlanRequest{Metadata: start})
	require.Empty(t, plan.GetError())
	apply, _ := foundationApply(t, sess, start)
	require.Empty(t, apply.GetError())
	outputs := apply.GetFoundationOutputs()
	require.Len(t, outputs, 4)

	// A workspace build that reads them gets them in its environment, and no
	// foundation results of its own.
	metadata := consumerMetadata(outputs)
	sess = foundationSession(t, nil, map[string]string{"main.tf": `
resource "terraform_data" "env" {
  provisioner "local-exec" {
    command = "env | grep '^CODER_FOUNDATION_'"
  }
}
`})
	plan, _ = foundationPlan(t, sess, &proto.PlanRequest{Metadata: metadata})
	require.Empty(t, plan.GetError())
	require.Nil(t, plan.GetFoundationPlanSummary())
	require.NotEmpty(t, plan.GetPlan(), "workspace builds keep the raw plan")

	apply, logs := foundationApply(t, sess, metadata)
	require.Empty(t, apply.GetError())
	require.True(t, apply.GetStateIsAuthoritative())
	require.Empty(t, apply.GetFoundationOutputs())

	env := map[string]string{}
	for _, log := range logs {
		_, variable, ok := strings.Cut(log.GetOutput(), "(local-exec): ")
		if !ok || !strings.HasPrefix(variable, "CODER_FOUNDATION_") {
			continue
		}
		name, value, ok := strings.Cut(variable, "=")
		require.True(t, ok)
		env[name] = value
	}
	require.Equal(t, metadata.GetFoundationId(), env["CODER_FOUNDATION_ID"])
	require.Equal(t, metadata.GetFoundationName(), env["CODER_FOUNDATION_NAME"])
	require.Equal(t, metadata.GetFoundationSnapshotId(), env["CODER_FOUNDATION_SNAPSHOT_ID"])
	require.JSONEq(t, `["0d8f5a62-27b8-4a8e-a6f6-08a1c5a1f6b5"]`, env["CODER_FOUNDATION_TEMPLATE_IDS"])

	// Each entry passes through the output Terraform reported unchanged.
	var entries map[string]struct {
		Value     json.RawMessage `json:"value"`
		Type      json.RawMessage `json:"type"`
		Sensitive bool            `json:"sensitive"`
	}
	require.NoError(t, json.Unmarshal([]byte(env["CODER_FOUNDATION_OUTPUTS"]), &entries))
	require.Len(t, entries, len(outputs))
	for _, output := range outputs {
		entry, ok := entries[output.GetName()]
		require.True(t, ok, "missing output %q", output.GetName())
		require.JSONEq(t, string(output.GetValue()), string(entry.Value))
		require.JSONEq(t, string(output.GetType()), string(entry.Type))
		require.Equal(t, output.GetSensitive(), entry.Sensitive)
	}
	byName := foundationOutputsByName(outputs)
	requireOutput(t, byName, "database_url", `"postgres://user:s3cret@db"`, `"string"`, true)
	requireOutput(t, byName, "cidrs", `{"a": "10.0.0.0/8", "b": "192.168.0.0/16"}`, `["map", "string"]`, false)
	requireOutput(t, byName, "pools", `[{"name": "gpu", "sizes": [1, 2]}]`, `["tuple", [["object", {"name": "string", "sizes": ["set", "number"]}]]]`, false)
}

func TestFoundationPlanFailure(t *testing.T) {
	t.Parallel()

	files := map[string]string{"main.tf": `
variable "required" {}
`}
	outputs := []*proto.FoundationOutput{{
		Name:      "database_url",
		Value:     []byte(`"postgres://user:s3cret@db"`),
		Type:      []byte(`"string"`),
		Sensitive: true,
	}}

	t.Run("Consumer", func(t *testing.T) {
		t.Parallel()

		metadata := consumerMetadata(outputs)
		plan, logs := foundationPlan(t, foundationSession(t, nil, files), &proto.PlanRequest{Metadata: metadata})
		require.Contains(t, plan.GetError(), "terraform plan:")
		require.NotEmpty(t, logs)

		// The foundation diagnostic follows Terraform's diagnostics.
		diagnostic := -1
		terraformDiagnostic := -1
		for i, log := range logs {
			if strings.Contains(log.GetOutput(), "No value for required variable") {
				terraformDiagnostic = i
			}
			if strings.Contains(log.GetOutput(), `foundation "network"`) {
				diagnostic = i
			}
			require.NotContains(t, log.GetOutput(), "s3cret")
		}
		require.NotEqual(t, -1, terraformDiagnostic)
		require.Equal(t, len(logs)-1, diagnostic)
		last := logs[len(logs)-1]
		require.Equal(t, proto.LogLevel_ERROR, last.GetLevel())
		require.Contains(t, last.GetOutput(), "snapshot "+metadata.GetFoundationSnapshotId())
		require.Contains(t, last.GetOutput(), "apply the foundation")
		require.Contains(t, last.GetOutput(), "update the template")
	})

	t.Run("FoundationBuild", func(t *testing.T) {
		t.Parallel()

		plan, logs := foundationPlan(t, foundationSession(t, nil, files), &proto.PlanRequest{
			Metadata: foundationMetadata(proto.WorkspaceTransition_START),
		})
		require.Contains(t, plan.GetError(), "terraform plan:")
		for _, log := range logs {
			require.NotContains(t, log.GetOutput(), "apply the foundation")
		}
	})

	t.Run("NoFoundation", func(t *testing.T) {
		t.Parallel()

		plan, logs := foundationPlan(t, foundationSession(t, nil, files), &proto.PlanRequest{
			Metadata: &proto.Metadata{WorkspaceTransition: proto.WorkspaceTransition_START},
		})
		require.Contains(t, plan.GetError(), "terraform plan:")
		for _, log := range logs {
			require.NotContains(t, log.GetOutput(), "apply the foundation")
		}
	})
}

func TestFoundationConsumer_PlanRedactsSensitiveValues(t *testing.T) {
	t.Parallel()

	// The coder_foundation data source marks its sensitive outputs, and
	// Terraform propagates the mark to every value derived from them.
	// sensitive() produces the same marks without the provider.
	files := map[string]string{"main.tf": `
locals {
  token = sensitive("s3cret-derived")
}
resource "terraform_data" "env" {
  input = {
    public = "public-value"
    token  = local.token
  }
}
output "token" {
  value     = local.token
  sensitive = true
}
output "public" {
  value = "public-output"
}
`}
	importMetadata := func(outputs ...*proto.FoundationOutput) *proto.Metadata {
		return &proto.Metadata{
			CoderUrl:              "https://coder.example.com",
			WorkspaceOwnerGroups:  []string{"Everyone"},
			TemplateId:            "0d8f5a62-27b8-4a8e-a6f6-08a1c5a1f6b5",
			TemplateVersionId:     "c6d7e8f9-0a1b-4c2d-8e3f-4a5b6c7d8e9f",
			FoundationId:          "9f0c8a8e-5c4f-4d7e-8f43-0b0f3c8f8d61",
			FoundationName:        "network",
			FoundationTemplateIds: []string{"0d8f5a62-27b8-4a8e-a6f6-08a1c5a1f6b5"},
			FoundationSnapshotId:  "7a6b5c4d-3e2f-4a1b-9c8d-7e6f5a4b3c2d",
			FoundationOutputs:     outputs,
		}
	}
	public := &proto.FoundationOutput{Name: "region", Value: []byte(`"us-east-1"`), Type: []byte(`"string"`)}
	sensitive := &proto.FoundationOutput{Name: "token", Value: []byte(`"s3cret-foundation"`), Type: []byte(`"string"`), Sensitive: true}

	t.Run("SensitiveOutputs", func(t *testing.T) {
		t.Parallel()

		plan, _ := foundationPlan(t, foundationSession(t, nil, files), &proto.PlanRequest{
			Metadata: importMetadata(public, sensitive),
		})
		require.Empty(t, plan.GetError())
		require.NotEmpty(t, plan.GetPlan())
		require.NotContains(t, string(plan.GetPlan()), "s3cret")
		require.Contains(t, string(plan.GetPlan()), "public-value")
		require.Contains(t, string(plan.GetPlan()), "public-output")

		var parsed tfjson.Plan
		require.NoError(t, json.Unmarshal(plan.GetPlan(), &parsed))
		require.Nil(t, parsed.OutputChanges["token"].After)
		require.Equal(t, "public-output", parsed.OutputChanges["public"].After)
	})

	t.Run("PublicOutputsOnly", func(t *testing.T) {
		t.Parallel()

		// Without sensitive foundation outputs, the plan is sent as before.
		plan, _ := foundationPlan(t, foundationSession(t, nil, files), &proto.PlanRequest{
			Metadata: importMetadata(public),
		})
		require.Empty(t, plan.GetError())
		require.Contains(t, string(plan.GetPlan()), "s3cret-derived")
	})
}
