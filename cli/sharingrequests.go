package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/serpent"
)

type workspaceAccessRequestRow struct {
	ID        uuid.UUID                             `table:"id,default_sort"`
	Workspace string                                `table:"workspace"`
	Requester string                                `table:"requester"`
	Status    codersdk.WorkspaceAccessRequestStatus `table:"status"`
	Duration  string                                `table:"duration"`
	Ends      string                                `table:"access ends"`
	Reason    string                                `table:"reason"`
}

func workspaceAccessRequestsToTable(requests []codersdk.WorkspaceAccessRequest) (string, error) {
	rows := make([]workspaceAccessRequestRow, 0, len(requests))
	for _, request := range requests {
		ends := "-"
		switch {
		case request.ShareEndedAt != nil:
			ends = fmt.Sprintf("ended (%s)", request.ShareEndCause)
		case request.ShareExpiresAt != nil:
			ends = request.ShareExpiresAt.Local().Format(time.RFC3339)
		}
		rows = append(rows, workspaceAccessRequestRow{
			ID:        request.ID,
			Workspace: request.WorkspaceName,
			Requester: request.RequesterName,
			Status:    request.Status,
			Duration:  (time.Duration(request.DurationSeconds) * time.Second).String(),
			Ends:      ends,
			Reason:    request.Reason,
		})
	}
	return cliui.DisplayTable(rows, "", nil)
}

func (r *RootCmd) requestWorkspaceAccess() *serpent.Command {
	var (
		reason   string
		duration time.Duration
	)

	cmd := &serpent.Command{
		Use:   "request <workspace> --reason <reason> --duration <duration>",
		Short: "Ask the owner of a workspace for access to it for a limited time.",
		Long: "The workspace owner accepts or declines the request. Nobody gets access " +
			"unless the owner accepts. Needs the workspace-access-requests experiment.",
		Options: serpent.OptionSet{
			{
				Name:        "reason",
				Description: "Why you need access. The workspace owner sees this.",
				Flag:        "reason",
				Value:       serpent.StringOf(&reason),
			}, {
				Name:        "duration",
				Description: "How long the access lasts, counted from the moment the owner accepts.",
				Flag:        "duration",
				Default:     "1h",
				Value:       serpent.DurationOf(&duration),
			},
		},
		Middleware: serpent.Chain(
			serpent.RequireNArgs(1),
		),
		Handler: func(inv *serpent.Invocation) error {
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}

			workspace, err := client.ResolveWorkspace(inv.Context(), inv.Args[0])
			if err != nil {
				return xerrors.Errorf("could not fetch the workspace %s: %w", inv.Args[0], err)
			}

			request, err := codersdk.NewExperimentalClient(client).CreateWorkspaceAccessRequest(inv.Context(), workspace.ID, codersdk.CreateWorkspaceAccessRequest{
				Reason:          reason,
				DurationSeconds: int64(duration.Seconds()),
			})
			if err != nil {
				return err
			}

			out, err := workspaceAccessRequestsToTable([]codersdk.WorkspaceAccessRequest{request})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(inv.Stdout, out)
			return err
		},
	}

	return cmd
}

func (r *RootCmd) listWorkspaceAccessRequests() *serpent.Command {
	cmd := &serpent.Command{
		Use:   "requests",
		Short: "List the access requests you made and the ones for your workspaces.",
		Middleware: serpent.Chain(
			serpent.RequireNArgs(0),
		),
		Handler: func(inv *serpent.Invocation) error {
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}

			requests, err := codersdk.NewExperimentalClient(client).WorkspaceAccessRequests(inv.Context())
			if err != nil {
				return err
			}
			if len(requests) == 0 {
				_, err = fmt.Fprintln(inv.Stdout, "No access requests.")
				return err
			}

			out, err := workspaceAccessRequestsToTable(requests)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(inv.Stdout, out)
			return err
		},
	}

	return cmd
}

// answerRequestFunc is one of the ExperimentalClient methods that answer a
// request.
type answerRequestFunc func(*codersdk.ExperimentalClient, context.Context, uuid.UUID) (codersdk.WorkspaceAccessRequest, error)

func (r *RootCmd) answerWorkspaceAccessRequest(use, short string, answer answerRequestFunc) *serpent.Command {
	cmd := &serpent.Command{
		Use:   use + " <request-id>",
		Short: short,
		Middleware: serpent.Chain(
			serpent.RequireNArgs(1),
		),
		Handler: func(inv *serpent.Invocation) error {
			client, err := r.InitClient(inv)
			if err != nil {
				return err
			}

			id, err := uuid.Parse(inv.Args[0])
			if err != nil {
				return xerrors.Errorf("invalid request ID %q: %w", inv.Args[0], err)
			}

			request, err := answer(codersdk.NewExperimentalClient(client), inv.Context(), id)
			if err != nil {
				return err
			}

			out, err := workspaceAccessRequestsToTable([]codersdk.WorkspaceAccessRequest{request})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(inv.Stdout, out)
			return err
		},
	}

	return cmd
}

func (r *RootCmd) acceptWorkspaceAccessRequest() *serpent.Command {
	return r.answerWorkspaceAccessRequest("accept", "Accept a request for access to one of your workspaces.",
		(*codersdk.ExperimentalClient).AcceptWorkspaceAccessRequest)
}

func (r *RootCmd) declineWorkspaceAccessRequest() *serpent.Command {
	return r.answerWorkspaceAccessRequest("decline", "Decline a request for access to one of your workspaces.",
		(*codersdk.ExperimentalClient).DeclineWorkspaceAccessRequest)
}

func (r *RootCmd) withdrawWorkspaceAccessRequest() *serpent.Command {
	return r.answerWorkspaceAccessRequest("withdraw", "Withdraw an access request you made that is still waiting.",
		(*codersdk.ExperimentalClient).WithdrawWorkspaceAccessRequest)
}
