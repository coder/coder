package chattool

import (
	"context"
	"sort"
	"strings"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/quartz"
)

const (
	ReadTemplateFilesToolName = "read_template_files"
	EditTemplateFilesToolName = "edit_template_files"
	CheckTemplateToolName     = "check_template"

	// MaxFailedTemplateChecks is how many checks may fail for one prompt
	// before the turn stops.
	MaxFailedTemplateChecks = 3

	templateCheckPollInterval = 250 * time.Millisecond
)

// TemplateCheckResult is the result of the check tool. The chat reads it
// back from history to count failed checks, so the status values are part
// of the contract between the tool and the chat.
type TemplateCheckResult struct {
	Status codersdk.TemplateDraftCheckStatus `json:"status"`
	Error  string                            `json:"error,omitempty"`
	// ErrorLogs holds the error lines of the import log. They say what is
	// wrong with the files, which the job's error often does not.
	ErrorLogs []string `json:"error_logs,omitempty"`
	// FailedChecks is how many checks have failed for this prompt, this
	// one included.
	FailedChecks int `json:"failed_checks"`
	// Stopped is true when this failure reached the limit. The draft was
	// put back at the last accepted files and the turn ends.
	Stopped bool   `json:"stopped"`
	Message string `json:"message,omitempty"`
}

// TemplateEditResult is the result of the edit tool. The chat reads the
// proposal ID back from history to find out what the user decided about the
// proposal, so it is part of the contract between the tool and the chat.
type TemplateEditResult struct {
	ChangedFiles []string `json:"changed_files"`
	Proposal     string   `json:"proposal"`
	// ProposalID names the files of the proposal as they are after this
	// edit.
	ProposalID uuid.UUID `json:"proposal_id"`
	// AcceptedID names the accepted files the proposal was made on. A
	// later turn compares both IDs with the draft to tell an accepted
	// proposal from a rejected one.
	AcceptedID uuid.UUID `json:"accepted_id"`
}

// TemplateDraftToolsOptions configures the tools of a template writing
// chat.
type TemplateDraftToolsOptions struct {
	Drafts *aitemplate.Drafts
	ChatID uuid.UUID
	// Owner is the chat owner. Every tool call runs with the owner's
	// permissions.
	Owner rbac.Subject
	// FailedChecks is how many checks have already failed for the current
	// prompt.
	FailedChecks int
	Clock        quartz.Clock
}

// TemplateDraftTools returns the only tools a template writing chat has.
func TemplateDraftTools(opts TemplateDraftToolsOptions) []fantasy.AgentTool {
	if opts.Clock == nil {
		opts.Clock = quartz.NewReal()
	}
	return []fantasy.AgentTool{
		readTemplateFilesTool(opts),
		editTemplateFilesTool(opts),
		checkTemplateTool(opts),
	}
}

func (o TemplateDraftToolsOptions) ownerID() (uuid.UUID, error) {
	id, err := uuid.Parse(o.Owner.ID)
	if err != nil {
		return uuid.Nil, xerrors.Errorf("parse chat owner ID: %w", err)
	}
	return id, nil
}

// metrics returns nil when the tools were built without a draft store, which
// records nothing.
func (o TemplateDraftToolsOptions) metrics() *aitemplate.Metrics {
	if o.Drafts == nil {
		return nil
	}
	return o.Drafts.Metrics
}

// refused answers a tool call that the draft store did not allow or could
// not finish, and counts it.
func (o TemplateDraftToolsOptions) refused(tool string, err error) fantasy.ToolResponse {
	o.metrics().ToolRefused(tool, aitemplate.RefusalReason(err))
	return fantasy.NewTextErrorResponse(err.Error())
}

const (
	templateProposalWaiting = "waiting for the user to accept or reject"
	templateNoProposal      = "none waits, the files are what the user has accepted"
)

type readTemplateFilesArgs struct{}

func readTemplateFilesTool(opts TemplateDraftToolsOptions) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		ReadTemplateFilesToolName,
		"Read every file of the template draft you are editing. The result "+
			"includes your own edits that wait for the user to accept, and says "+
			"whether a proposal waits.",
		func(ctx context.Context, _ readTemplateFilesArgs, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			ctx = dbauthz.As(ctx, opts.Owner)
			draft, err := opts.Drafts.Get(ctx, opts.ChatID)
			if err != nil {
				return opts.refused(ReadTemplateFilesToolName, xerrors.Errorf("read template files: %w", err)), nil
			}
			files, err := opts.Drafts.Files(ctx, opts.ChatID, aitemplate.FileStateCurrent)
			if err != nil {
				return opts.refused(ReadTemplateFilesToolName, xerrors.Errorf("read template files: %w", err)), nil
			}
			if err := opts.Drafts.MarkFilesRead(ctx, opts.ChatID); err != nil {
				return opts.refused(ReadTemplateFilesToolName, xerrors.Errorf("read template files: %w", err)), nil
			}
			// The model is not part of an accept or a reject, so the
			// files alone do not tell it whether its change still waits.
			proposal := templateNoProposal
			if draft.ProposalFileID.Valid {
				proposal = templateProposalWaiting
			}
			return toolResponse(map[string]any{"files": files, "proposal": proposal}), nil
		},
	)
}

type templateFileEdit struct {
	Path    string `json:"path" description:"Path of the file, relative to the template directory."`
	OldText string `json:"old_text,omitempty" description:"Text to replace. It must occur exactly once in the file. Leave empty to create the file or replace all of its content."`
	NewText string `json:"new_text,omitempty" description:"Text that takes the place of old_text, or the whole content when old_text is empty."`
	Delete  bool   `json:"delete,omitempty" description:"Set to true to delete the file."`
}

type editTemplateFilesArgs struct {
	Edits   []templateFileEdit `json:"edits" description:"Edits to apply, in order."`
	Summary string             `json:"summary" description:"One short sentence that says what this edit does. The user sees it as one line of the message of the published version."`
}

func editTemplateFilesTool(opts TemplateDraftToolsOptions) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		EditTemplateFilesToolName,
		"Change files in the template draft. The change is a proposal: the "+
			"template is not changed, and the user accepts or rejects it. "+
			"Run "+CheckTemplateToolName+" after editing.",
		func(ctx context.Context, args editTemplateFilesArgs, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			ctx = dbauthz.As(ctx, opts.Owner)
			ownerID, err := opts.ownerID()
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}
			if len(args.Edits) == 0 {
				return fantasy.NewTextErrorResponse("edits is required."), nil
			}
			if strings.TrimSpace(args.Summary) == "" {
				return fantasy.NewTextErrorResponse("summary is required."), nil
			}
			files, err := opts.Drafts.Files(ctx, opts.ChatID, aitemplate.FileStateCurrent)
			if err != nil {
				return opts.refused(EditTemplateFilesToolName, xerrors.Errorf("read template files: %w", err)), nil
			}
			changes, err := templateFileChanges(files, args.Edits)
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}
			draft, err := opts.Drafts.Edit(ctx, opts.ChatID, ownerID, changes, args.Summary)
			if err != nil {
				return opts.refused(EditTemplateFilesToolName, xerrors.Errorf("edit template files: %w", err)), nil
			}
			changed := make([]string, 0, len(changes))
			for _, change := range changes {
				changed = append(changed, change.Path)
			}
			sort.Strings(changed)
			return marshalToolResponse(TemplateEditResult{
				ChangedFiles: changed,
				Proposal:     templateProposalWaiting,
				ProposalID:   draft.ProposalFileID.UUID,
				AcceptedID:   draft.AcceptedFileID,
			}), nil
		},
	)
}

// templateFileChanges turns text edits into whole-file changes. Edits to
// the same file build on each other in the order given.
func templateFileChanges(files map[string]string, edits []templateFileEdit) ([]aitemplate.FileChange, error) {
	contents := map[string]*string{}
	var order []string
	for _, edit := range edits {
		if strings.TrimSpace(edit.Path) == "" {
			return nil, xerrors.New("every edit needs a path.")
		}
		if _, seen := contents[edit.Path]; !seen {
			order = append(order, edit.Path)
			if current, ok := files[edit.Path]; ok {
				contents[edit.Path] = &current
			} else {
				contents[edit.Path] = nil
			}
		}
		switch {
		case edit.Delete:
			contents[edit.Path] = nil
		case edit.OldText == "":
			text := edit.NewText
			contents[edit.Path] = &text
		default:
			current := contents[edit.Path]
			if current == nil {
				return nil, xerrors.Errorf("%s: the file does not exist, so old_text cannot match. Leave old_text empty to create it.", edit.Path)
			}
			if count := strings.Count(*current, edit.OldText); count != 1 {
				return nil, xerrors.Errorf("%s: old_text must occur exactly once, found %d times.", edit.Path, count)
			}
			text := strings.Replace(*current, edit.OldText, edit.NewText, 1)
			contents[edit.Path] = &text
		}
	}
	changes := make([]aitemplate.FileChange, 0, len(order))
	for _, name := range order {
		changes = append(changes, aitemplate.FileChange{Path: name, Content: contents[name]})
	}
	return changes, nil
}

type checkTemplateArgs struct{}

func checkTemplateTool(opts TemplateDraftToolsOptions) fantasy.AgentTool {
	return fantasy.NewAgentTool(
		CheckTemplateToolName,
		"Run a template import on the draft, including your edits, and wait "+
			"for the result. When it fails the result holds the provisioner's "+
			"error and the error lines of the import log. Fix the error and "+
			"check again.",
		func(ctx context.Context, _ checkTemplateArgs, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			ctx = dbauthz.As(ctx, opts.Owner)
			ownerID, err := opts.ownerID()
			if err != nil {
				return fantasy.NewTextErrorResponse(err.Error()), nil
			}
			if opts.FailedChecks >= MaxFailedTemplateChecks {
				opts.metrics().ToolRefused(CheckTemplateToolName, aitemplate.RefusalCheckLimit)
				return fantasy.NewTextErrorResponse("The check limit for this prompt is reached. No check was started."), nil
			}

			check, err := opts.Drafts.StartCheck(ctx, opts.ChatID, ownerID)
			if err != nil {
				return opts.refused(CheckTemplateToolName, xerrors.Errorf("start check: %w", err)), nil
			}
			opts.metrics().CheckStarted(aitemplate.CheckSourceAgent)
			started := opts.Clock.Now()
			check, err = waitForTemplateCheck(ctx, opts, check)
			if err != nil {
				return opts.refused(CheckTemplateToolName, xerrors.Errorf("wait for check: %w", err)), nil
			}

			opts.metrics().CheckWaited(check.Status, opts.Clock.Since(started))

			result := TemplateCheckResult{
				Status:       check.Status,
				Error:        check.Error,
				ErrorLogs:    check.ErrorLogs,
				FailedChecks: opts.FailedChecks,
			}
			if check.Status != codersdk.TemplateDraftCheckFailed {
				return marshalToolResponse(result), nil
			}
			result.FailedChecks++
			if result.FailedChecks >= MaxFailedTemplateChecks {
				// The draft goes back to the last accepted files, so
				// files that never passed a check do not stay in it.
				if _, err := opts.Drafts.Reject(ctx, opts.ChatID); err != nil && !xerrors.Is(err, aitemplate.ErrNoProposal) {
					return opts.refused(CheckTemplateToolName, xerrors.Errorf("put the draft back: %w", err)), nil
				}
				result.Stopped = true
				opts.metrics().PromptStopped()
				result.Message = "Three checks failed for this prompt. The draft was put back at the last accepted files."
			}
			return marshalToolResponse(result), nil
		},
	)
}

func waitForTemplateCheck(ctx context.Context, opts TemplateDraftToolsOptions, check aitemplate.Check) (aitemplate.Check, error) {
	ticker := opts.Clock.NewTicker(templateCheckPollInterval, "chattool", "template-check-poll")
	defer ticker.Stop()
	for {
		current, err := opts.Drafts.Check(ctx, opts.ChatID, check.ID)
		if err != nil {
			return aitemplate.Check{}, err
		}
		if current.Status != codersdk.TemplateDraftCheckRunning {
			return current, nil
		}
		select {
		case <-ctx.Done():
			return aitemplate.Check{}, ctx.Err()
		case <-ticker.C:
		}
	}
}
