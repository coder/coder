package terraform

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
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

// foundationFileEnvironmentVariable names the foundation file for the Coder
// provider.
const foundationFileEnvironmentVariable = "CODER_FOUNDATION_FILE"

// foundationFile is the content of the foundation file. It holds the value
// of each output as it is, sensitive ones included, and the user of the
// provisioner can read it.
type foundationFile struct {
	// ID and Name are those of the foundation that the template is attached
	// to, or in a foundation build of the foundation itself. They are empty
	// for a template that is attached to none.
	ID   string `json:"id"`
	Name string `json:"name"`
	// FoundationBuild is true in a build of the foundation itself.
	FoundationBuild bool `json:"foundation_build"`
	// Outputs are the outputs that the foundation publishes, by name.
	Outputs map[string]foundationFileOutput `json:"outputs"`
}

type foundationFileOutput struct {
	// Type is the Terraform type, JSON encoded.
	Type      json.RawMessage `json:"type"`
	Sensitive bool            `json:"sensitive"`
	Value     json.RawMessage `json:"value"`
}

// writeFoundationFile writes the foundation file of the session and returns
// the environment variable that names it for Terraform. A file of that name
// that the version's files brought is replaced.
func writeFoundationFile(files tfpath.Layout, config *proto.Config, metadata *proto.Metadata, outputs []*proto.FoundationOutput) (string, error) {
	content := foundationFile{
		ID:              metadata.GetFoundationId(),
		Name:            metadata.GetFoundationName(),
		FoundationBuild: config.GetFoundationBuild(),
		Outputs:         make(map[string]foundationFileOutput, len(outputs)),
	}
	for _, output := range outputs {
		if !json.Valid(output.GetType()) || !json.Valid(output.GetValue()) {
			return "", xerrors.Errorf("the type or the value of the foundation output %q is not JSON", output.GetName())
		}
		content.Outputs[output.GetName()] = foundationFileOutput{
			Type:      output.GetType(),
			Sensitive: output.GetSensitive(),
			Value:     output.GetValue(),
		}
	}
	data, err := json.Marshal(content)
	if err != nil {
		return "", xerrors.Errorf("marshal foundation file: %w", err)
	}

	filePath := files.FoundationFilePath()
	err = os.Remove(filePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", xerrors.Errorf("remove foundation file %q: %w", filePath, err)
	}
	err = os.WriteFile(filePath, data, 0o600)
	if err != nil {
		return "", xerrors.Errorf("write foundation file %q: %w", filePath, err)
	}
	return foundationFileEnv(files), nil
}

// foundationFileEnv is the environment variable that names the foundation
// file of the session for Terraform.
func foundationFileEnv(files tfpath.Layout) string {
	return foundationFileEnvironmentVariable + "=" + files.FoundationFilePath()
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
	e.killNow = true
	if err := e.checkMinVersion(ctx); err != nil {
		return provisionersdk.PlanErrorf("%s", err.Error())
	}
	logTerraformEnvVars(sess, workspaceEnvVar)
	e.workspace = foundationWorkspace

	env, err := provisionEnv(sess.Config, request.Metadata, nil, nil, nil)
	if err != nil {
		return provisionersdk.PlanErrorf("setup env: %s", err)
	}
	// A foundation reads no outputs of a foundation.
	foundationEnv, err := writeFoundationFile(sess.Files, sess.Config, request.Metadata, nil)
	if err != nil {
		return provisionersdk.PlanErrorf("%s", foundationError(sess.Files, err))
	}
	env = append(env, foundationEnv)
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

// isFoundationApplyInit reports whether the Init is the one of an Apply or
// a Destroy of a foundation. The daemon asks that Init for no module files,
// because it sends the module files of the Plan.
func isFoundationApplyInit(config *proto.Config, request *proto.InitRequest) bool {
	return config.GetFoundationBuild() && request.GetOmitModuleFiles()
}

// restoreFoundationPlanLockFile makes the lock file of the session the one
// in the module archive of the Plan, whatever it is named for. It returns
// that name and true. With no lock file in the archive the session has
// none, and it returns false: a lock file that the version's files brought
// is removed.
func restoreFoundationPlanLockFile(files tfpath.Layout, moduleArchive []byte) (string, bool, error) {
	// The name of a lock file in the archive is the platform that made it
	// and this suffix.
	const suffix = ".lock.hcl"
	var names []string
	reader := tar.NewReader(bytes.NewReader(moduleArchive))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", false, xerrors.Errorf("read module archive: %w", err)
		}
		name := path.Clean(header.Name)
		if header.Typeflag == tar.TypeReg && path.Dir(name) == importedLockFileDir && strings.HasSuffix(name, suffix) {
			names = append(names, name)
		}
	}
	if len(names) > 1 {
		return "", false, xerrors.Errorf("the module archive of the plan holds %d lock files", len(names))
	}

	err := os.Remove(files.TerraformLockFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", false, xerrors.Errorf("remove lock file: %w", err)
	}
	if len(names) == 0 {
		return "", false, nil
	}
	err = os.Rename(filepath.Join(files.WorkDirectory(), filepath.FromSlash(names[0])), files.TerraformLockFile())
	if err != nil {
		return "", false, xerrors.Errorf("restore the lock file of the plan: %w", err)
	}
	return strings.TrimSuffix(path.Base(names[0]), suffix), true, nil
}

// platformName matches the name of a platform as Terraform writes it:
// <os>_<arch>.
var platformName = regexp.MustCompile(`^[a-z0-9]+_[a-z0-9]+$`)

// isPlatformName reports whether the name has the form of a platform and
// at most 32 bytes.
func isPlatformName(name string) bool {
	return len(name) <= 32 && platformName.MatchString(name)
}

// otherPlatformWarning is the line in the log of an Apply or a Destroy
// whose Plan left a lock file that is not named for the platform of this
// daemon. The line holds the name only when it has the form of a platform.
func otherPlatformWarning(lockFileName, daemonPlatform string) string {
	if !isPlatformName(lockFileName) {
		return "The lock file of the plan's archive is named for no platform. " +
			"This provisioner daemon runs on " + daemonPlatform + "."
	}
	return "The plan was made on " + lockFileName + " and this provisioner daemon runs on " + daemonPlatform + ". " +
		"The build goes through only if the lock file of the version holds the provider checksums of both platforms. " +
		"To add them, run: terraform providers lock -platform=" + lockFileName + " -platform=" + daemonPlatform
}

// writeFoundationPlanFile makes the plan file of the session hold the plan
// file of the request. A plan file that the version's files brought is
// removed first.
func writeFoundationPlanFile(files tfpath.Layout, planFile []byte) error {
	planfilePath := files.PlanFilePath()
	err := os.Remove(planfilePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return xerrors.Errorf("remove plan file %q: %w", planfilePath, err)
	}
	err = os.WriteFile(planfilePath, planFile, 0o600)
	if err != nil {
		return xerrors.Errorf("write plan file %q: %w", planfilePath, err)
	}
	return nil
}

// applyFoundation applies the plan file of the request. Init wrote the
// state and restored the lock file and the modules of the Plan. Nothing is
// planned again.
func (s *server) applyFoundation(
	ctx context.Context, sess *provisionersdk.Session, request *proto.ApplyRequest, canceledOrComplete <-chan struct{},
) *proto.ApplyComplete {
	ctx, cancel, killCtx, kill := s.setupContexts(ctx, sess, canceledOrComplete)
	defer cancel()
	defer kill()

	e := s.executor(sess.Files, database.ProvisionerJobTimingStageApply)
	e.killNow = true
	if err := e.checkMinVersion(ctx); err != nil {
		return provisionersdk.ApplyErrorf("%s", err.Error())
	}
	logTerraformEnvVars(sess, workspaceEnvVar)
	e.workspace = foundationWorkspace

	if len(request.GetFoundationPlanFile()) == 0 {
		return provisionersdk.ApplyErrorf("the request has no plan file")
	}
	err := writeFoundationPlanFile(sess.Files, request.GetFoundationPlanFile())
	if err != nil {
		return provisionersdk.ApplyErrorf("%s", foundationError(sess.Files, err))
	}

	env, err := provisionEnv(sess.Config, request.Metadata, nil, nil, nil)
	if err != nil {
		return provisionersdk.ApplyErrorf("provision env: %s", err)
	}
	// The session of an Apply has no Plan that wrote the file.
	foundationEnv, err := writeFoundationFile(sess.Files, sess.Config, request.Metadata, nil)
	if err != nil {
		return provisionersdk.ApplyErrorf("%s", foundationError(sess.Files, err))
	}
	env = append(env, foundationEnv)
	env = otelEnvInject(ctx, env)

	// From here on Terraform may have changed the state, so every answer
	// holds the state file.
	endStage := e.timings.startStage(database.ProvisionerJobTimingStageApply)
	stateKill := &stateFileKill{
		path:    sess.Files.StateFilePath(),
		limit:   drpcsdk.MaxProvisionerMessageSize,
		timeout: provisionersdk.KillWaitTimeout,
	}
	e.stateKill = stateKill
	resp, err := e.apply(ctx, killCtx, env, sess)
	e.stateKill = nil
	if err == nil {
		resp.FoundationOutputs, err = e.foundationOutputs(ctx, killCtx)
	}
	endStage(err)
	if err != nil {
		var state []byte
		// The error of a state file that the apply could not return says
		// all there is to say of the file.
		if !isStateFileError(err) {
			var readErr error
			state, readErr = readFoundationStateFile(stateKill.path, stateKill.limit)
			switch {
			case readErr != nil && !errors.Is(readErr, fs.ErrNotExist):
				state = nil
				err = errors.Join(err, xerrors.Errorf("read statefile: %w", readErr))
			case readErr == nil && stateKill.entered.Load() && !stateAfterKill(state):
				// The wait of a kill can end with the file cut or
				// partly written: at the timeout, and when Terraform
				// is gone. The bytes that are read after the kill
				// decide.
				state = nil
				err = errors.Join(err, errStateFileIncomplete)
			}
		}
		resp = &proto.ApplyComplete{
			State: state,
			Error: foundationError(sess.Files, err),
		}
	}
	resp.Timings = e.timings.aggregate()

	err = checkFoundationResponseSize(&proto.Response{Type: &proto.Response_Apply{Apply: resp}})
	if err != nil {
		return &proto.ApplyComplete{
			Error:   "apply " + err.Error(),
			Timings: resp.Timings,
		}
	}
	return resp
}

// foundationOutputs returns the outputs in the state, in the order of their
// names.
func (e *executor) foundationOutputs(ctx, killCtx context.Context) ([]*proto.FoundationOutput, error) {
	e.mut.Lock()
	defer e.mut.Unlock()

	var inState map[string]struct {
		Sensitive bool            `json:"sensitive"`
		Type      json.RawMessage `json:"type"`
		Value     json.RawMessage `json:"value"`
	}
	// The apply is done. A cancel that came too late for it does not stop
	// the read of what it produced.
	ctx = context.WithoutCancel(ctx)
	err := e.execParseJSON(ctx, killCtx, []string{"output", "-json", "-no-color"}, e.basicEnv(), &inState)
	if err != nil {
		return nil, xerrors.Errorf("terraform output: %w", err)
	}

	outputs := make([]*proto.FoundationOutput, 0, len(inState))
	for _, name := range slices.Sorted(maps.Keys(inState)) {
		output := inState[name]
		value, err := compactJSON(output.Value)
		if err != nil {
			return nil, xerrors.Errorf("value of output %q: %w", name, err)
		}
		outputType, err := compactJSON(output.Type)
		if err != nil {
			return nil, xerrors.Errorf("type of output %q: %w", name, err)
		}
		outputs = append(outputs, &proto.FoundationOutput{
			Name:      name,
			Value:     value,
			Type:      outputType,
			Sensitive: output.Sensitive,
		})
	}
	return outputs, nil
}

// compactJSON returns the JSON with no insignificant white space.
func compactJSON(indented json.RawMessage) ([]byte, error) {
	var compact bytes.Buffer
	err := json.Compact(&compact, indented)
	if err != nil {
		return nil, err
	}
	return compact.Bytes(), nil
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
