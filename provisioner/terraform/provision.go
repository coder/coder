package terraform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	tfjson "github.com/hashicorp/terraform-json"
	"github.com/spf13/afero"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisioner/terraform/scriptorder"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/terraform-provider-coder/v2/provider"
)

const staleTerraformPluginRetention = 30 * 24 * time.Hour

// setupContexts returns a graceful context, which ends when the request is
// canceled or its stream closes, and a kill context, which ends when kill is
// called. Running commands are interrupted when the graceful context ends and
// stopped by force when the kill context ends. Callers call kill once their
// commands have finished.
//
// Unless waitForExit is set, kill is also called when the exit timeout passes
// after the graceful context ends. Foundation builds set waitForExit, so that
// Terraform is interrupted once and then waited for however long it takes to
// exit: killing it loses track of what it applied, and the foundation then
// needs reconciliation.
//
//nolint:revive // waitForExit depends on the build type, which only the caller knows.
func (s *server) setupContexts(parent context.Context, canceledOrComplete <-chan struct{}, waitForExit bool) (
	ctx context.Context, cancel func(), killCtx context.Context, kill func(),
) {
	// Create a context for graceful cancellation bound to the session
	// context. This ensures that we will perform graceful cancellation
	// even on connection loss.
	ctx, cancel = context.WithCancel(parent)

	// Create a separate context for forceful cancellation not tied to
	// the stream so that we can control when to terminate the process.
	killCtx, kill = context.WithCancel(context.Background())

	// Ensure processes are eventually cleaned up on graceful
	// cancellation or disconnect.
	go func() {
		<-ctx.Done()
		s.logger.Debug(ctx, "graceful context done")
		if waitForExit {
			s.logger.Debug(ctx, "waiting for commands to exit without an exit timeout")
			return
		}

		// TODO(mafredri): We should track this provision request as
		// part of graceful server shutdown procedure. Waiting on a
		// process here should delay provisioner/coder shutdown.
		t := time.NewTimer(s.exitTimeout)
		defer t.Stop()
		select {
		case <-t.C:
			s.logger.Debug(ctx, "exit timeout hit")
			kill()
		case <-killCtx.Done():
			s.logger.Debug(ctx, "kill context done")
		}
	}()

	// Process cancel
	go func() {
		<-canceledOrComplete
		s.logger.Debug(ctx, "canceledOrComplete closed")
		cancel()
	}()
	return ctx, cancel, killCtx, kill
}

func (s *server) Init(
	sess *provisionersdk.Session, request *provisionersdk.InitRequest, canceledOrComplete <-chan struct{},
) *proto.InitComplete {
	ctx, span := s.startTrace(sess.Context(), tracing.FuncName())
	defer span.End()
	ctx, cancel, killCtx, kill := s.setupContexts(ctx, canceledOrComplete, false)
	defer cancel()
	defer kill()

	e := s.executor(sess.Files, database.ProvisionerJobTimingStageInit)
	if err := e.checkMinVersion(ctx); err != nil {
		return provisionersdk.InitErrorf("%s", err.Error())
	}
	logTerraformEnvVars(sess)

	// TODO: These logs should probably be streamed back to the provisioner runner.
	err := sess.Files.ExtractArchive(ctx, s.logger, afero.NewOsFs(), request.GetTemplateSourceArchive(), request.ModuleArchive)
	if err != nil {
		return provisionersdk.InitErrorf("extract template archive: %s", err)
	}

	err = CleanStaleTerraformPlugins(sess.Context(), s.cachePath, afero.NewOsFs(), time.Now(), s.logger)
	if err != nil {
		return provisionersdk.InitErrorf("unable to clean stale Terraform plugins: %s", err)
	}

	s.logger.Debug(ctx, "running terraform initialization")
	endStage := e.timings.startStage(database.ProvisionerJobTimingStageInit)
	err = e.init(ctx, killCtx, sess)
	endStage(err)
	if err != nil {
		s.logger.Debug(ctx, "init failed", slog.Error(err))

		// Special handling for "text file busy" c.f. https://github.com/coder/coder/issues/14726
		// We believe this might be due to some race condition that prevents the
		// terraform-provider-coder process from exiting.  When terraform tries to install the
		// provider during this init, it copies over the local cache. Normally this isn't an issue,
		// but if the terraform-provider-coder process is still running from a previous build, Linux
		// returns "text file busy" error when attempting to open the file.
		//
		// Capturing the stack trace from the process should help us figure out why it has not
		// exited.  We'll drop these diagnostics in a CRITICAL log so that operators are likely to
		// notice, and also because it indicates this provisioner could be permanently broken and
		// require a restart.
		var errTFB *textFileBusyError
		if xerrors.As(err, &errTFB) {
			stacktrace := tryGettingCoderProviderStacktrace(sess)
			s.logger.Critical(ctx, "init: text file busy",
				slog.Error(errTFB),
				slog.F("stderr", errTFB.stderr),
				slog.F("provider_coder_stacktrace", stacktrace),
			)
		}
		return provisionersdk.InitErrorf("initialize terraform: %s", err)
	}

	modules, err := getModules(sess.Files)
	if err != nil {
		// We allow getModules to fail, as the result is used only
		// for telemetry purposes now.
		s.logger.Error(ctx, "failed to get modules from disk", slog.Error(err))
	}

	var moduleFiles []byte
	// Skipping modules archiving is useful if the caller does not need it, eg during
	// a workspace build. This removes some added costs of sending the modules
	// payload back to coderd if coderd is just going to ignore it.
	if !request.OmitModuleFiles {
		var skipped []string
		moduleFiles, skipped, err = GetModulesArchive(os.DirFS(e.files.WorkDirectory()))
		if err != nil {
			// Making this a fatal error would block the template from functioning. This
			// error means the template has some reduced functionality, which will be raised
			// on the workspace create page. This is not ideal, but it is better to have
			// limited functionality, then none.
			e.logger.Error(ctx, "failed to archive modules: %v", slog.Error(err))
		}

		if len(skipped) > 0 {
			// TODO: This information needs to be raised on the template page somehow.
			// Essentially some of the modules were not archived because they were too large.
			e.logger.Warn(ctx, "some (or all) terraform modules were not archived, template will have reduced function",
				slog.F("skipped_modules", strings.Join(skipped, ", ")),
			)
		}
	}

	s.logger.Debug(ctx, "ran initialization")

	return &proto.InitComplete{
		Timings:         e.timings.aggregate(),
		Modules:         modules,
		ModuleFiles:     moduleFiles,
		ModuleFilesHash: nil,
	}
}

// Plan runs `terraform plan`. When the request is canceled or its stream
// closes, Terraform is interrupted and then killed if it is still running
// after the exit timeout. As in Apply, a foundation build is waited for
// instead and never killed: its plan refreshes the foundation's resources and
// reads its data sources through the providers, and a kill would cut those
// calls off and leave the provider plugins running.
func (s *server) Plan(
	sess *provisionersdk.Session, request *proto.PlanRequest, canceledOrComplete <-chan struct{},
) *proto.PlanComplete {
	ctx, span := s.startTrace(sess.Context(), tracing.FuncName())
	defer span.End()
	ctx, cancel, killCtx, kill := s.setupContexts(ctx, canceledOrComplete, isFoundationBuild(request.Metadata))
	defer cancel()
	defer kill()

	e := s.executor(sess.Files, database.ProvisionerJobTimingStagePlan)
	if err := e.checkMinVersion(ctx); err != nil {
		return provisionersdk.PlanErrorf("%s", err.Error())
	}
	logTerraformEnvVars(sess)

	// If we're destroying, exit early if there's no state. This is necessary to
	// avoid any cases where a workspace is "locked out" of terraform due to
	// e.g. bad template param values and cannot be deleted. This is just for
	// contingency, in the future we will try harder to prevent workspaces being
	// broken this hard.
	if request.Metadata.GetWorkspaceTransition() == proto.WorkspaceTransition_DESTROY && len(request.GetState()) == 0 {
		sess.ProvisionLog(proto.LogLevel_INFO, "The terraform state does not exist, there is nothing to do")
		resp := &proto.PlanComplete{}
		if isFoundationBuild(request.Metadata) {
			resp.FoundationPlanSummary = foundationPlanSummary(nil, nil)
		}
		return resp
	}

	statefilePath := sess.Files.StateFilePath()
	if len(request.GetState()) > 0 {
		err := os.WriteFile(statefilePath, request.GetState(), 0o600)
		if err != nil {
			return provisionersdk.PlanErrorf("write statefile %q: %s", statefilePath, err)
		}
	}

	env, err := provisionEnv(sess.Config, request.Metadata, request.PreviousParameterValues, request.RichParameterValues, request.ExternalAuthProviders)
	if err != nil {
		return provisionersdk.PlanErrorf("setup env: %s", err)
	}
	env = otelEnvInject(ctx, env)

	vars, err := planVars(request)
	if err != nil {
		return provisionersdk.PlanErrorf("plan vars: %s", err)
	}

	endStage := e.timings.startStage(database.ProvisionerJobTimingStagePlan)
	resp, planConfig, err := e.plan(ctx, killCtx, env, vars, sess, request)
	endStage(err)
	if err != nil {
		// Terraform's diagnostics have been logged by now. Templates that read
		// foundation outputs fail when an output they expect is missing or has
		// changed, so point at the foundation after them.
		if consumesFoundation(request.Metadata) {
			sess.ProvisionLog(proto.LogLevel_ERROR, foundationPlanFailureMessage(request.Metadata))
		}
		return provisionersdk.PlanErrorf("%s", err.Error())
	}
	// State JSON omits configuration, so retain the plan configuration needed to
	// finalize script ordering during post-apply graph conversion.
	s.cachePlanConfig(sess.Context(), sess, planConfig)

	resp.Timings = e.timings.aggregate()
	return resp
}

func (s *server) cachePlanConfig(
	ctx context.Context, sess *provisionersdk.Session, config *tfjson.Config,
) {
	registerCleanup := false
	s.planConfigsBySessionMu.Lock()
	if _, cleanupRegistered := s.planConfigsBySession[sess]; cleanupRegistered {
		s.planConfigsBySession[sess] = config
	} else if config != nil {
		if s.planConfigsBySession == nil {
			s.planConfigsBySession = make(map[*provisionersdk.Session]*tfjson.Config)
		}
		s.planConfigsBySession[sess] = config
		registerCleanup = true
	}
	s.planConfigsBySessionMu.Unlock()

	if !registerCleanup {
		return
	}
	context.AfterFunc(ctx, func() {
		s.planConfigsBySessionMu.Lock()
		delete(s.planConfigsBySession, sess)
		s.planConfigsBySessionMu.Unlock()
	})
}

func (s *server) loadPlanConfig(
	sess *provisionersdk.Session,
) (*tfjson.Config, bool) {
	s.planConfigsBySessionMu.Lock()
	defer s.planConfigsBySessionMu.Unlock()

	config, ok := s.planConfigsBySession[sess]
	if !ok || config == nil {
		return nil, false
	}
	return config, true
}

func (s *server) Graph(
	sess *provisionersdk.Session, request *proto.GraphRequest, canceledOrComplete <-chan struct{},
) *proto.GraphComplete {
	ctx, span := s.startTrace(sess.Context(), tracing.FuncName())
	defer span.End()
	ctx, cancel, killCtx, kill := s.setupContexts(ctx, canceledOrComplete, false)
	defer cancel()
	defer kill()

	e := s.executor(sess.Files, database.ProvisionerJobTimingStageGraph)
	if err := e.checkMinVersion(ctx); err != nil {
		return provisionersdk.GraphError("%s", err.Error())
	}
	logTerraformEnvVars(sess)

	modules := []*tfjson.StateModule{}
	var planConfig *tfjson.Config
	isStartTransition := request.GetMetadata().GetWorkspaceTransition() ==
		proto.WorkspaceTransition_START
	convertScriptOrder := false
	scriptOrderSource := proto.GraphSource_SOURCE_STATE
	switch request.Source {
	case proto.GraphSource_SOURCE_PLAN:
		scriptOrderSource = proto.GraphSource_SOURCE_PLAN
		e.mut.Lock()
		plan, _, err := e.parsePlan(ctx, killCtx, e.files.PlanFilePath())
		e.mut.Unlock()
		if err != nil {
			return provisionersdk.GraphError("parse plan for graph: %s", err)
		}

		modules = planModules(plan)
		convertScriptOrder = isStartTransition && hasScriptOrderDataSource(modules)
		if convertScriptOrder {
			planConfig = plan.Config
		}
	case proto.GraphSource_SOURCE_STATE:
		e.mut.Lock()
		tfState, err := e.state(ctx, killCtx)
		e.mut.Unlock()
		if err != nil {
			return provisionersdk.GraphError("load tfstate for graph: %s", err)
		}
		if tfState.Values != nil {
			modules = []*tfjson.StateModule{tfState.Values.RootModule}
		}
		convertScriptOrder = isStartTransition && hasScriptOrderDataSource(modules)
		if convertScriptOrder {
			cachedPlanConfig, ok := s.loadPlanConfig(sess)
			if !ok {
				return provisionersdk.GraphError(
					"load plan configuration for script ordering: " +
						"state graph requires a preceding successful plan",
				)
			}
			planConfig = cachedPlanConfig
		}
	default:
		return provisionersdk.GraphError("unknown graph source: %q", request.Source.String())
	}

	endStage := e.timings.startStage(database.ProvisionerJobTimingStageGraph)
	e.mut.Lock()
	rawGraph, err := e.graph(ctx, killCtx)
	e.mut.Unlock()
	endStage(err)
	if err != nil {
		return provisionersdk.GraphError("generate graph: %s", err)
	}

	var state *State
	if convertScriptOrder {
		conversion, err := convertStateWithScriptOrder(
			ctx, modules, planConfig, rawGraph, e.server.logger,
			scriptOrderSource,
		)
		if err != nil {
			return provisionersdk.GraphError("convert state for graph: %s", err)
		}
		logScriptOrderWarnings(
			sess, conversion.warnings, conversion.warningsOmitted,
		)
		state = conversion.state
	} else {
		state, err = ConvertState(ctx, modules, rawGraph, e.server.logger)
		if err != nil {
			return provisionersdk.GraphError("convert state for graph: %s", err)
		}
	}

	response := &proto.GraphComplete{
		Error:                 "",
		Timings:               e.timings.aggregate(),
		Resources:             state.Resources,
		Parameters:            state.Parameters,
		ExternalAuthProviders: state.ExternalAuthProviders,
		Presets:               state.Presets,
		HasExternalAgents:     state.HasExternalAgents,
	}
	if err := checkGraphCompleteSize(response); err != nil {
		if convertScriptOrder {
			return provisionersdk.GraphError(
				"%s; reduce the number of coder_script_order dependencies", err,
			)
		}
		return provisionersdk.GraphError("%s", err)
	}
	return response
}

// checkGraphCompleteSize rejects a Graph response that cannot cross the
// DRPC transport in one message, so the import fails with a readable error
// instead of a dropped connection. The session wraps the result in a
// proto.Response before sending, so the check measures that envelope rather
// than the bare GraphComplete. The caller adds the script order hint when
// that conversion ran, since it is the only unbounded addition to the
// response and the hint would mislead templates without it.
func checkGraphCompleteSize(response *proto.GraphComplete) error {
	size := protobuf.Size(&proto.Response{
		Type: &proto.Response_Graph{Graph: response},
	})
	if size <= drpcsdk.MaxMessageSize {
		return nil
	}
	return xerrors.Errorf(
		"graph result is %d bytes, above the %d byte message limit",
		size, drpcsdk.MaxMessageSize,
	)
}

func logScriptOrderWarnings(
	sink logSink,
	warnings []string,
	omitted int,
) {
	for _, warning := range warnings {
		sink.ProvisionLog(proto.LogLevel_WARN, warning)
	}
	if omitted > 0 {
		sink.ProvisionLog(proto.LogLevel_WARN, fmt.Sprintf(
			"%d additional script order warnings were omitted; only the first %d are reported",
			omitted, scriptorder.MaxWarnings,
		))
	}
}

// Apply runs `terraform apply` with the plan of the session. When the
// request is canceled or its stream closes, Terraform is interrupted and then
// killed if it is still running after the exit timeout. A foundation build is
// never killed and is waited for instead, so that Terraform finishes the
// operations in progress and writes state that can be trusted; a killed apply
// would leave the foundation needing reconciliation.
func (s *server) Apply(
	sess *provisionersdk.Session, request *proto.ApplyRequest, canceledOrComplete <-chan struct{},
) *proto.ApplyComplete {
	ctx, span := s.startTrace(sess.Context(), tracing.FuncName())
	defer span.End()
	ctx, cancel, killCtx, kill := s.setupContexts(ctx, canceledOrComplete, isFoundationBuild(request.Metadata))
	defer cancel()
	defer kill()

	e := s.executor(sess.Files, database.ProvisionerJobTimingStageApply)
	if err := e.checkMinVersion(ctx); err != nil {
		return provisionersdk.ApplyErrorf("%s", err.Error())
	}
	logTerraformEnvVars(sess)

	// Earlier in the session, Plan() will have written the state file and the plan file.
	statefilePath := sess.Files.StateFilePath()

	// Exit early if there is no state file. This is necessary to
	// avoid any cases where a workspace is "locked out" of terraform due to
	// e.g. bad template param values and cannot be deleted. This is just for
	// contingency, in the future we will try harder to prevent workspaces being
	// broken this hard.
	if request.Metadata.GetWorkspaceTransition() == proto.WorkspaceTransition_DESTROY {
		if _, err := os.Stat(statefilePath); errors.Is(err, os.ErrNotExist) {
			sess.ProvisionLog(proto.LogLevel_INFO, "The terraform state does not exist, there is nothing to do")
			// Without state there is nothing to destroy, so the empty state
			// is accurate.
			return &proto.ApplyComplete{StateIsAuthoritative: true}
		}
	}

	env, err := provisionEnv(sess.Config, request.Metadata, nil, nil, nil)
	if err != nil {
		return provisionersdk.ApplyErrorf("provision env: %s", err)
	}
	env = otelEnvInject(ctx, env)
	endStage := e.timings.startStage(database.ProvisionerJobTimingStageApply)
	resp, err := e.apply(
		ctx, killCtx, env, sess, request.Metadata,
	)
	endStage(err)
	if resp == nil {
		resp = &proto.ApplyComplete{}
	}
	if err != nil {
		// Terraform can fail an apply and still need to store its state, so
		// the response keeps the state with an explicit error message.
		resp.Error = err.Error()
	}
	resp.Timings = e.timings.aggregate()
	return resp
}

func planVars(plan *proto.PlanRequest) ([]string, error) {
	vars := []string{}
	for _, variable := range plan.VariableValues {
		vars = append(vars, fmt.Sprintf("%s=%s", variable.Name, variable.Value))
	}
	return vars, nil
}

func provisionEnv(
	config *proto.Config, metadata *proto.Metadata,
	previousParams, richParams []*proto.RichParameterValue, externalAuth []*proto.ExternalAuthProvider,
) ([]string, error) {
	env := safeEnviron()
	ownerGroups, err := json.Marshal(metadata.GetWorkspaceOwnerGroups())
	if err != nil {
		return nil, xerrors.Errorf("marshal owner groups: %w", err)
	}

	ownerRbacRoles, err := json.Marshal(metadata.GetWorkspaceOwnerRbacRoles())
	if err != nil {
		return nil, xerrors.Errorf("marshal owner rbac roles: %w", err)
	}

	env = append(env,
		"CODER_AGENT_URL="+metadata.GetCoderUrl(),
		"CODER_WORKSPACE_TRANSITION="+strings.ToLower(metadata.GetWorkspaceTransition().String()),
		"CODER_WORKSPACE_NAME="+metadata.GetWorkspaceName(),
		"CODER_WORKSPACE_OWNER="+metadata.GetWorkspaceOwner(),
		"CODER_WORKSPACE_OWNER_EMAIL="+metadata.GetWorkspaceOwnerEmail(),
		"CODER_WORKSPACE_OWNER_NAME="+metadata.GetWorkspaceOwnerName(),
		"CODER_WORKSPACE_OWNER_OIDC_ACCESS_TOKEN="+metadata.GetWorkspaceOwnerOidcAccessToken(),
		"CODER_WORKSPACE_OWNER_GROUPS="+string(ownerGroups),
		"CODER_WORKSPACE_OWNER_SSH_PUBLIC_KEY="+metadata.GetWorkspaceOwnerSshPublicKey(),
		"CODER_WORKSPACE_OWNER_SSH_PRIVATE_KEY="+metadata.GetWorkspaceOwnerSshPrivateKey(),
		"CODER_WORKSPACE_OWNER_LOGIN_TYPE="+metadata.GetWorkspaceOwnerLoginType(),
		"CODER_WORKSPACE_OWNER_RBAC_ROLES="+string(ownerRbacRoles),
		"CODER_WORKSPACE_ID="+metadata.GetWorkspaceId(),
		"CODER_WORKSPACE_OWNER_ID="+metadata.GetWorkspaceOwnerId(),
		"CODER_WORKSPACE_OWNER_SESSION_TOKEN="+metadata.GetWorkspaceOwnerSessionToken(),
		"CODER_WORKSPACE_TEMPLATE_ID="+metadata.GetTemplateId(),
		"CODER_WORKSPACE_TEMPLATE_NAME="+metadata.GetTemplateName(),
		"CODER_WORKSPACE_TEMPLATE_VERSION="+metadata.GetTemplateVersion(),
		"CODER_WORKSPACE_BUILD_ID="+metadata.GetWorkspaceBuildId(),
		awsSDKUserAgentEnv(safeEnvironValue(env, awsSDKUserAgentEnvKey)),
	)
	// The foundation variables carry sensitive outputs, so like the rest of
	// the environment they must never be logged.
	foundationVars, err := foundationEnv(metadata)
	if err != nil {
		return nil, xerrors.Errorf("foundation env: %w", err)
	}
	env = append(env, foundationVars...)
	if metadata.GetPrebuiltWorkspaceBuildStage().IsPrebuild() {
		env = append(env, provider.IsPrebuildEnvironmentVariable()+"=true")
	}
	tokens := metadata.GetRunningAgentAuthTokens()
	if len(tokens) == 1 {
		env = append(env, provider.RunningAgentTokenEnvironmentVariable("")+"="+tokens[0].Token)
	} else {
		// Not currently supported, but added for forward-compatibility
		for _, t := range tokens {
			// If there are multiple agents, provide all the tokens to terraform so that it can
			// choose the correct one for each agent ID.
			env = append(env, provider.RunningAgentTokenEnvironmentVariable(t.AgentId)+"="+t.Token)
		}
	}
	if metadata.GetPrebuiltWorkspaceBuildStage().IsPrebuiltWorkspaceClaim() {
		env = append(env, provider.IsPrebuildClaimEnvironmentVariable()+"=true")
	}

	for key, value := range provisionersdk.AgentScriptEnv() {
		env = append(env, key+"="+value)
	}
	for _, param := range previousParams {
		env = append(env, provider.ParameterEnvironmentVariablePrevious(param.Name)+"="+param.Value)
	}
	for _, param := range richParams {
		env = append(env, provider.ParameterEnvironmentVariable(param.Name)+"="+param.Value)
	}
	for _, extAuth := range externalAuth {
		env = append(env, gitAuthAccessTokenEnvironmentVariable(extAuth.Id)+"="+extAuth.AccessToken)
		env = append(env, provider.ExternalAuthAccessTokenEnvironmentVariable(extAuth.Id)+"="+extAuth.AccessToken)
	}

	if config.ProvisionerLogLevel != "" {
		// TF_LOG=JSON enables all kind of logging: trace-debug-info-warn-error.
		// The idea behind using TF_LOG=JSON instead of TF_LOG=debug is ensuring the proper log format.
		env = append(env, "TF_LOG=JSON")
	}
	return env, nil
}

// tfEnvSafeToPrint is the set of terraform environment variables that we are quite sure won't contain secrets,
// and therefore it's ok to log their values
var tfEnvSafeToPrint = map[string]bool{
	"TF_LOG":                      true,
	"TF_LOG_PATH":                 true,
	"TF_INPUT":                    true,
	"TF_DATA_DIR":                 true,
	"TF_WORKSPACE":                true,
	"TF_IN_AUTOMATION":            true,
	"TF_REGISTRY_DISCOVERY_RETRY": true,
	"TF_REGISTRY_CLIENT_TIMEOUT":  true,
	"TF_CLI_CONFIG_FILE":          true,
	"TF_IGNORE":                   true,
}

func logTerraformEnvVars(sink logSink) {
	env := safeEnviron()
	for _, e := range env {
		if strings.HasPrefix(e, "TF_") {
			parts := strings.SplitN(e, "=", 2)
			if len(parts) != 2 {
				panic("safeEnviron() returned vars not in key=value form")
			}
			if !tfEnvSafeToPrint[parts[0]] {
				parts[1] = "<value redacted>"
			}
			sink.ProvisionLog(
				proto.LogLevel_WARN,
				fmt.Sprintf("terraform environment variable: %s=%s", parts[0], parts[1]),
			)
		}
	}
}

// tryGettingCoderProviderStacktrace attempts to dial a special pprof endpoint we added to
// terraform-provider-coder in https://github.com/coder/terraform-provider-coder/pull/295 which
// shipped in v1.0.4.  It will return the stacktraces of the provider, which will hopefully allow us
// to figure out why it hasn't exited.
func tryGettingCoderProviderStacktrace(sess *provisionersdk.Session) string {
	path := filepath.Clean(filepath.Join(sess.Files.WorkDirectory(), "../.coder/pprof"))
	sess.Logger.Info(sess.Context(), "attempting to get stack traces", slog.F("path", path))
	c := http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				d := net.Dialer{}
				return d.DialContext(ctx, "unix", path)
			},
		},
	}
	req, err := http.NewRequestWithContext(sess.Context(), http.MethodGet,
		"http://localhost/debug/pprof/goroutine?debug=2", nil)
	if err != nil {
		sess.Logger.Error(sess.Context(), "error creating GET request", slog.Error(err))
		return ""
	}
	resp, err := c.Do(req)
	if err != nil {
		// Only log at Info here, since we only added the pprof endpoint to terraform-provider-coder
		// in v1.0.4
		sess.Logger.Info(sess.Context(), "could not GET stack traces", slog.Error(err))
		return ""
	}
	defer resp.Body.Close()
	stacktraces, err := io.ReadAll(resp.Body)
	if err != nil {
		sess.Logger.Error(sess.Context(), "could not read stack traces", slog.Error(err))
	}
	return string(stacktraces)
}

// gitAuthAccessTokenEnvironmentVariable is copied from
// github.com/coder/terraform-provider-coder/provider.GitAuthAccessTokenEnvironmentVariable@v1.0.4.
// While removed in v2 of the provider, we keep this to support customers using older templates that
// depend on this environment variable. Once we are certain that no customers are still using v1 of
// the provider, we can remove this function.
func gitAuthAccessTokenEnvironmentVariable(id string) string {
	return fmt.Sprintf("CODER_GIT_AUTH_ACCESS_TOKEN_%s", id)
}
