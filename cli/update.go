package cli

import (
	"fmt"
	"io"
	"net/http"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

func (r *RootCmd) update() *serpent.Command {
	var (
		parameterFlags      workspaceParameterFlags
		bflags              buildFlags
		templateVersion     string
		stopTemplateVersion string
	)
	cmd := &serpent.Command{
		Annotations: serpent.Annotations(workspaceCommand).Mark(annotationClientSessionID, "").Mark(annotationFlightRecorder, ""),
		Use:         "update <workspace>",
		Short:       "Will update and start a given workspace if it is out of date. If the workspace is already running, it will be stopped first.",
		Long:        "Use --always-prompt to change the parameter values of the workspace.",
		Middleware: serpent.Chain(
			serpent.RequireNArgs(1),
		),
		Options: serpent.OptionSet{
			cliui.SkipPromptOption(),
		},
		Handler: func(inv *serpent.Invocation) error {
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}
			// The invocation logger records debug detail and emits it to stderr
			// only if the command fails (see flightRecorderMiddleware).
			client.SetLogger(inv.Logger)

			workspace, err := client.ResolveWorkspace(inv.Context(), inv.Args[0])
			if err != nil {
				return err
			}
			versionID, err := resolveTemplateVersionID(inv.Context(), client, workspace.TemplateID, workspace.TemplateName, templateVersion)
			if err != nil {
				return err
			}
			stopVersionID, err := resolveTemplateVersionID(inv.Context(), client, workspace.TemplateID, workspace.TemplateName, stopTemplateVersion)
			if err != nil {
				return err
			}
			hasStartWork := templateVersion != "" || workspace.Outdated || parameterFlags.promptRichParameters || parameterFlags.promptEphemeralParameters || len(parameterFlags.ephemeralParameters) > 0
			// The stop version only applies when update stops the workspace first.
			willStop := workspace.LatestBuild.Transition == codersdk.WorkspaceTransitionStart
			if stopTemplateVersion != "" && !willStop {
				latest := workspace.LatestBuild
				if latest.Transition != codersdk.WorkspaceTransitionStop || latest.Status != codersdk.WorkspaceStatusStopped {
					return xerrors.Errorf("--stop-template-version only applies when update stops a started workspace; the latest build is a %s (%s). Use 'coder stop --template-version %s' to stop with that version", latest.Transition, latest.Status, stopTemplateVersion)
				}
				if !hasStartWork {
					return xerrors.New("workspace is already stopped and up-to-date; --stop-template-version has nothing to stop")
				}
				cliui.Warn(inv.Stderr, "Workspace is already stopped, ignoring --stop-template-version.")
				stopTemplateVersion = ""
			}
			if stopTemplateVersion == "" && !hasStartWork {
				_, _ = fmt.Fprintf(inv.Stdout, "Workspace is up-to-date.\n")
				return nil
			}

			stoppedForUpdate := false
			// #17840: If the workspace is already running, we will stop it before
			// updating. Simply performing a new start transition may not work if the
			// template specifies ignore_changes.
			if willStop {
				if workspace.LatestBuild.Status == codersdk.WorkspaceStatusRunning {
					targetVersion := "the active template version"
					if templateVersion != "" {
						targetVersion = fmt.Sprintf("template version %q", templateVersion)
					}
					_, err = cliui.Prompt(inv, cliui.PromptOptions{
						Text:      fmt.Sprintf("Updating your workspace will start the workspace on %s. This can delete non-persistent data. Continue?", targetVersion),
						IsConfirm: true,
					})
					if err != nil {
						return err
					}
				}

				build, err := stopWorkspace(inv, client, workspace, bflags, stopVersionID)
				if err != nil {
					return xerrors.Errorf("stop workspace: %w", err)
				}
				// Wait for the stop to complete.
				if err := cliui.WorkspaceBuild(inv.Context(), inv.Stdout, client, build.ID); err != nil {
					return xerrors.Errorf("wait for stop: %w", err)
				}
				stoppedForUpdate = true
			}

			startFailed := func(err error) error {
				if stoppedForUpdate {
					return xerrors.Errorf("start workspace after stopping (workspace is stopped; run 'coder start' to retry): %w", err)
				}
				return xerrors.Errorf("start workspace: %w", err)
			}
			if err := activateDormantWorkspace(inv, client, workspace); err != nil {
				return startFailed(err)
			}
			// The request is built once, so a retry after a conflict does not
			// ask for parameter values again.
			startReq, err := buildWorkspaceStartRequest(inv, client, workspace, parameterFlags, bflags, WorkspaceUpdate, versionID)
			if err != nil {
				return startFailed(err)
			}
			build, err := createWorkspaceStartBuild(inv, client, workspace, startReq)
			if stoppedForUpdate && isConflictError(err) {
				if err := stopAfterConcurrentStart(inv, client, workspace.ID, stopVersionID, bflags); err != nil {
					return err
				}
				build, err = createWorkspaceStartBuild(inv, client, workspace, startReq)
				if isConflictError(err) {
					return xerrors.Errorf("another build began while the workspace was stopped for the update, so the update did not finish; run 'coder update' again: %w", err)
				}
			}
			if err != nil {
				return startFailed(err)
			}

			logs, closer, err := client.WorkspaceBuildLogsAfter(inv.Context(), build.ID, 0)
			if err != nil {
				return err
			}
			defer closer.Close()
			for {
				log, ok := <-logs
				if !ok {
					break
				}
				_, _ = fmt.Fprintf(inv.Stdout, "Output: %s\n", log.Output)
			}
			if err := cliui.WorkspaceBuild(inv.Context(), io.Discard, client, build.ID); err != nil {
				if stoppedForUpdate {
					return xerrors.Errorf("wait for start after stopping (workspace did not restart successfully; run 'coder start' to retry): %w", err)
				}
				return xerrors.Errorf("wait for start workspace: %w", err)
			}
			return nil
		},
	}

	cmd.Options = append(cmd.Options, serpent.Option{
		Flag:        "template-version",
		Description: "Start with a version of the workspace template, by name or ID. Defaults to the active version.",
		Value:       serpent.StringOf(&templateVersion),
	}, serpent.Option{
		Flag:        "stop-template-version",
		Description: "Stop with a version of the workspace template, by name or ID. Only applies when the workspace is started. Defaults to the workspace's current version.",
		Value:       serpent.StringOf(&stopTemplateVersion),
	})
	cmd.Options = append(cmd.Options, parameterFlags.allOptions()...)
	cmd.Options = append(cmd.Options, bflags.cliOptions()...)
	return cmd
}

// stopAfterConcurrentStart handles a start that another client, such as
// `coder ssh`, queued while update had the workspace stopped. It waits for
// that build and stops the workspace again so update can retry its start.
func stopAfterConcurrentStart(inv *serpent.Invocation, client *codersdk.Client, workspaceID, stopVersionID uuid.UUID, bflags buildFlags) error {
	ctx := inv.Context()
	workspace, err := client.Workspace(ctx, workspaceID)
	if err != nil {
		return xerrors.Errorf("get workspace: %w", err)
	}
	concurrent := workspace.LatestBuild
	if concurrent.Transition != codersdk.WorkspaceTransitionStart {
		return xerrors.Errorf("a %s build began while the workspace was stopped for the update, so the update did not finish; run 'coder update' again", concurrent.Transition)
	}

	cliui.Warn(inv.Stderr, "Another start build began while the workspace was stopped for the update. Waiting for it, then stopping the workspace again.")
	if err := cliui.WorkspaceBuild(ctx, inv.Stdout, client, concurrent.ID); err != nil {
		if ctx.Err() != nil {
			return xerrors.Errorf("wait for the other start build: %w", err)
		}
		return xerrors.Errorf("the other start build did not succeed, so the update did not finish; run 'coder update' again: %w", err)
	}
	workspace, err = client.Workspace(ctx, workspaceID)
	if err != nil {
		return xerrors.Errorf("get workspace: %w", err)
	}
	build, err := stopWorkspace(inv, client, workspace, bflags, stopVersionID)
	if err != nil {
		return xerrors.Errorf("stop workspace: %w", err)
	}
	if err := cliui.WorkspaceBuild(ctx, inv.Stdout, client, build.ID); err != nil {
		return xerrors.Errorf("wait for stop: %w", err)
	}
	return nil
}

func isConflictError(err error) bool {
	sdkErr, ok := codersdk.AsError(err)
	return ok && sdkErr.StatusCode() == http.StatusConflict
}
