package terraform

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	tfjson "github.com/hashicorp/terraform-json"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/provisionersdk/tfpath"
)

const (
	// maxFoundationPlanDiffBytes is the size of the longest rendering of a
	// plan that a foundation build returns.
	maxFoundationPlanDiffBytes = 1 << 20
	// foundationPlanDiffCut ends a rendering that was cut.
	foundationPlanDiffCut = "\n(The plan is longer than 1 MiB and is cut here.)\n"
	// maxFoundationShowErrorBytes is how much of what a failed `terraform
	// show` wrote the error of a foundation build holds.
	maxFoundationShowErrorBytes = 4 << 10
	// foundationWorkspace is the Terraform workspace of every foundation
	// session. Its state is the state file of the session.
	foundationWorkspace = "default"
)

// foundationError returns the text of an error of a step of a foundation
// session. A path in it is relative to the directory of the session.
func foundationError(files tfpath.Layout, err error) string {
	dir := files.WorkDirectory()
	return strings.NewReplacer(dir+string(filepath.Separator), "", dir, ".").Replace(err.Error())
}

// writeFoundationState makes the state file of a foundation build hold the
// state the daemon sent. With no state there is no state file. A state file
// that the version's files brought is removed in both cases.
func writeFoundationState(files tfpath.Layout, state []byte) error {
	statefilePath := files.StateFilePath()
	err := os.Remove(statefilePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return xerrors.Errorf("remove statefile %q: %w", statefilePath, err)
	}
	if len(state) == 0 {
		return nil
	}
	err = os.WriteFile(statefilePath, state, 0o600)
	if err != nil {
		return xerrors.Errorf("write statefile %q: %w", statefilePath, err)
	}
	return nil
}

// foundationStateBlocks are the blocks of a terraform block that say where
// Terraform keeps the state.
var foundationStateBlocks = []hcl.BlockHeaderSchema{
	{Type: "backend", LabelNames: []string{"type"}},
	{Type: "cloud"},
	{Type: "state_store", LabelNames: []string{"type"}},
}

// checkFoundationStateBlocks fails when a Terraform file in the directory
// has one of foundationStateBlocks. The state of a foundation build is the
// state file of its session, which coderd stores.
func checkFoundationStateBlocks(ctx context.Context, logger slog.Logger, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return xerrors.Errorf("read directory %q: %w", dir, err)
	}
	parser := hclparse.NewParser()
	for _, entry := range entries {
		name := entry.Name()
		// Terraform does not load a file whose name starts with a dot.
		if entry.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		var (
			file  *hcl.File
			diags hcl.Diagnostics
		)
		switch {
		case strings.HasSuffix(name, ".tf"):
			file, diags = parser.ParseHCLFile(filepath.Join(dir, name))
		case strings.HasSuffix(name, ".tf.json"):
			file, diags = parser.ParseJSONFile(filepath.Join(dir, name))
		default:
			continue
		}
		if file != nil {
			found, blockDiags := foundationStateBlock(file.Body)
			if found != nil {
				return xerrors.Errorf("%s, line %d: a foundation cannot have a %q block, Coder stores its state",
					name, found.DefRange.Start.Line, found.Type)
			}
			diags = append(diags, blockDiags...)
		}
		if diags.HasErrors() {
			// What is wrong with the file is Terraform's to report.
			logger.Debug(ctx, "terraform file not read in full", slog.F("file", name), slog.Error(diags))
		}
	}
	return nil
}

// foundationStateBlock returns the first of foundationStateBlocks in the
// body of a Terraform file, or nil.
func foundationStateBlock(body hcl.Body) (*hcl.Block, hcl.Diagnostics) {
	content, _, diags := body.PartialContent(&hcl.BodySchema{
		Blocks: []hcl.BlockHeaderSchema{{Type: "terraform"}},
	})
	if content == nil {
		return nil, diags
	}
	for _, block := range content.Blocks {
		inner, _, innerDiags := block.Body.PartialContent(&hcl.BodySchema{Blocks: foundationStateBlocks})
		diags = append(diags, innerDiags...)
		if inner != nil && len(inner.Blocks) > 0 {
			return inner.Blocks[0], diags
		}
	}
	return nil, diags
}

// planFoundation plans a foundation build: a destroy plan when the
// transition is DESTROY, a normal plan otherwise. Init wrote the state. The
// plan gets no variable, parameter or external auth value.
func (s *server) planFoundation(
	ctx context.Context, sess *provisionersdk.Session, request *proto.PlanRequest, canceledOrComplete <-chan struct{},
) *proto.PlanComplete {
	ctx, cancel, killCtx, kill := s.setupContexts(ctx, sess, canceledOrComplete)
	defer cancel()
	defer kill()

	e := s.executor(sess.Files, database.ProvisionerJobTimingStagePlan)
	if err := e.checkMinVersion(ctx); err != nil {
		return provisionersdk.PlanErrorf("%s", err.Error())
	}
	logTerraformEnvVars(sess, workspaceEnvVar)
	e.workspace = foundationWorkspace

	env, err := provisionEnv(sess.Config, request.Metadata, nil, nil, nil)
	if err != nil {
		return provisionersdk.PlanErrorf("setup env: %s", err)
	}
	env = otelEnvInject(ctx, env)

	endStage := e.timings.startStage(database.ProvisionerJobTimingStagePlan)
	resp, err := e.planFoundation(ctx, killCtx, env, sess, request.Metadata.GetWorkspaceTransition())
	endStage(err)
	if err != nil {
		resp.Error = foundationError(sess.Files, err)
	}
	resp.Timings = e.timings.aggregate()

	err = checkFoundationResponseSize(&proto.Response{Type: &proto.Response_Plan{Plan: resp}})
	if err != nil {
		return &proto.PlanComplete{
			Error:   "plan " + err.Error(),
			Timings: resp.Timings,
		}
	}
	return resp
}

// planFoundation runs `terraform plan` and returns the plan file with its
// rendering and its summary. When Terraform ends with an error after it
// wrote a plan file, the result holds the rendering and the summary of that
// file, and no plan file. The result is never nil.
func (e *executor) planFoundation(ctx, killCtx context.Context, env []string, logr logSink, transition proto.WorkspaceTransition) (*proto.PlanComplete, error) {
	ctx, span := e.server.startTrace(ctx, tracing.FuncName())
	defer span.End()

	e.mut.Lock()
	defer e.mut.Unlock()

	// A plan file that the version's files brought is not this plan.
	planfilePath := e.files.PlanFilePath()
	err := os.Remove(planfilePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &proto.PlanComplete{}, xerrors.Errorf("remove plan file %q: %w", planfilePath, err)
	}

	args := []string{
		"plan",
		"-no-color",
		"-input=false",
		"-json",
		"-refresh=true",
		"-out=" + planfilePath,
	}
	if transition == proto.WorkspaceTransition_DESTROY {
		args = append(args, "-destroy")
	}

	outWriter, doneOut := e.provisionLogWriter(logr)
	errWriter, doneErr := logWriter(logr, proto.LogLevel_ERROR)
	defer func() {
		_ = outWriter.Close()
		_ = errWriter.Close()
		<-doneOut
		<-doneErr
	}()

	planErr := e.execWriteOutput(ctx, killCtx, args, env, outWriter, errWriter)
	if planErr != nil {
		planErr = xerrors.Errorf("terraform plan: %w", planErr)
		if _, err := os.Stat(planfilePath); err != nil {
			return &proto.PlanComplete{}, planErr
		}
		// Terraform wrote what it planned before it ended with the error.
		review, err := e.foundationPlanReview(ctx, killCtx, planfilePath)
		if err != nil {
			e.logger.Debug(ctx, "no review of the plan that failed", slog.Error(err))
			return &proto.PlanComplete{}, planErr
		}
		return review, planErr
	}

	review, err := e.foundationPlanReview(ctx, killCtx, planfilePath)
	if err != nil {
		return &proto.PlanComplete{}, err
	}
	review.FoundationPlanFile, err = os.ReadFile(planfilePath)
	if err != nil {
		return &proto.PlanComplete{}, xerrors.Errorf("read plan file %q: %w", planfilePath, err)
	}
	return review, nil
}

// foundationPlanReview returns the summary and the rendering of a plan
// file. It must only be called while the lock is held.
func (e *executor) foundationPlanReview(ctx, killCtx context.Context, planfilePath string) (*proto.PlanComplete, error) {
	plan, err := e.parsePlan(ctx, killCtx, planfilePath)
	if err != nil {
		return nil, xerrors.Errorf("show terraform plan file: %s", cutShowOutput(err.Error()))
	}

	rendering := &cappedBuffer{limit: maxFoundationPlanDiffBytes}
	stderr := &cappedBuffer{limit: maxFoundationShowErrorBytes}
	err = e.showPlan(ctx, killCtx, rendering, stderr, planfilePath)
	if err != nil {
		return nil, xerrors.Errorf("render terraform plan file: %s: %w", cutShowOutput(string(stderr.kept)), err)
	}

	return &proto.PlanComplete{
		FoundationPlanSummary: foundationPlanSummary(plan),
		FoundationPlanDiff:    foundationPlanDiff(rendering),
	}, nil
}

// cutShowOutput returns the first maxFoundationShowErrorBytes of what a
// failed `terraform show` wrote.
func cutShowOutput(output string) string {
	if len(output) > maxFoundationShowErrorBytes {
		output = output[:maxFoundationShowErrorBytes]
	}
	return strings.ToValidUTF8(output, "")
}

// foundationPlanSummary lists what a plan changes, with no values: every
// managed resource of the plan, those it leaves as they are included, and
// every output.
func foundationPlanSummary(plan *tfjson.Plan) *proto.FoundationPlanSummary {
	summary := &proto.FoundationPlanSummary{}
	for _, change := range plan.ResourceChanges {
		if change.Mode != tfjson.ManagedResourceMode {
			continue
		}
		summary.ResourceChanges = append(summary.ResourceChanges, &proto.FoundationPlanSummary_ResourceChange{
			Address: change.Address,
			Actions: actionNames(change.Change.Actions),
		})
	}
	for _, name := range slices.Sorted(maps.Keys(plan.OutputChanges)) {
		change := plan.OutputChanges[name]
		summary.OutputChanges = append(summary.OutputChanges, &proto.FoundationPlanSummary_OutputChange{
			Name:         name,
			Actions:      actionNames(change.Actions),
			AfterUnknown: isTrue(change.AfterUnknown),
			Sensitive:    isTrue(change.BeforeSensitive) || isTrue(change.AfterSensitive),
		})
	}
	return summary
}

// foundationPlanDiff returns the rendering of a plan that the buffer holds.
// One that did not fit ends in foundationPlanDiffCut and is no longer than
// the buffer's limit.
func foundationPlanDiff(rendering *cappedBuffer) string {
	if !rendering.cut {
		return string(rendering.kept)
	}
	end := rendering.limit - len(foundationPlanDiffCut)
	// A character is not cut in two.
	for end > 0 && !utf8.RuneStart(rendering.kept[end]) {
		end--
	}
	return string(rendering.kept[:end]) + foundationPlanDiffCut
}

// isTrue reports whether a value of Terraform's JSON plan is the boolean
// true. Terraform writes an object there for a resource, and a boolean for
// an output.
func isTrue(value any) bool {
	boolean, ok := value.(bool)
	return ok && boolean
}

func actionNames(actions tfjson.Actions) []string {
	names := make([]string, 0, len(actions))
	for _, action := range actions {
		names = append(names, string(action))
	}
	return names
}

// checkFoundationResponseSize refuses a response of a foundation build that
// is larger than the connection to the daemon carries.
func checkFoundationResponseSize(response *proto.Response) error {
	size := protobuf.Size(response)
	if size <= drpcsdk.MaxProvisionerMessageSize {
		return nil
	}
	return xerrors.Errorf(
		"result is %d bytes, above the %d byte message limit",
		size, drpcsdk.MaxProvisionerMessageSize,
	)
}

// cappedBuffer keeps the first limit bytes written to it.
type cappedBuffer struct {
	limit int
	kept  []byte
	// cut is true once a write did not fit.
	cut bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.limit - len(b.kept)
	if len(p) > room {
		b.cut = true
		b.kept = append(b.kept, p[:room]...)
		return len(p), nil
	}
	b.kept = append(b.kept, p...)
	return len(p), nil
}

func (*cappedBuffer) Close() error {
	return nil
}
