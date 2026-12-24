package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"charm.land/fantasy"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
)

// templateSession is what a turn needs when the chat edits a template
// through a draft.
type templateSession struct {
	// active is false for a chat with no template draft, which is every
	// normal chat.
	active bool
	tools  []fantasy.AgentTool
	// failedChecks is how many checks have failed for the current prompt.
	failedChecks int
	// handEdited is true when the user changed files by hand and the agent
	// has not read the files since.
	handEdited bool
}

// ErrTemplateWritingDisabled ends a turn of a template writing chat when the
// deployment has turned template writing off.
var ErrTemplateWritingDisabled = xerrors.New("AI template writing is turned off on this deployment")

// ErrTemplateAccessLost ends a turn of a template writing chat when its
// owner may no longer update the template.
var ErrTemplateAccessLost = xerrors.New("You can no longer edit this template")

const templateHandEditNote = "The user has changed the template files by hand since you last read them. " +
	"Call " + chattool.ReadTemplateFilesToolName + " before you edit, and keep the user's changes."

// loadTemplateSession reports whether the chat edits a template and, when it
// does, builds its tools.
func (p *Server) loadTemplateSession(
	ctx context.Context,
	owner rbac.Subject,
	chat database.Chat,
	promptRows []database.ChatMessage,
) (templateSession, error) {
	drafts := &aitemplate.Drafts{
		DB:      p.db,
		Pubsub:  p.pubsub,
		Logger:  p.logger.Named("aitemplate"),
		Metrics: p.templateWritingMetrics,
	}
	draft, err := drafts.Get(dbauthz.As(ctx, owner), chat.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return templateSession{}, nil
	}
	if dbauthz.IsNotAuthorizedError(err) {
		// The owner's permissions are read again for every step, so this
		// also stops a turn that is already running, before the provider is
		// called again. Trying again cannot help.
		return templateSession{}, errors.Join(errTerminalGeneration, ErrTemplateAccessLost)
	}
	if err != nil {
		return templateSession{}, xerrors.Errorf("load template draft: %w", err)
	}
	if p.templateWritingDisabled {
		// The switch is read on every turn, so a chat that was opened before
		// the deployment turned the feature off stops here, before the
		// provider is called. Trying again cannot help.
		return templateSession{}, errors.Join(errTerminalGeneration, ErrTemplateWritingDisabled)
	}
	failedChecks, err := failedTemplateChecks(promptRows)
	if err != nil {
		return templateSession{}, err
	}
	return templateSession{
		active: true,
		tools: chattool.TemplateDraftTools(chattool.TemplateDraftToolsOptions{
			Drafts:       drafts,
			ChatID:       chat.ID,
			Owner:        owner,
			FailedChecks: failedChecks,
			Clock:        p.clock,
		}),
		failedChecks: failedChecks,
		handEdited:   draft.HandEdited,
	}, nil
}

// stopAfterTools ends the turn after the check that reached the limit. A
// failed check is a normal tool result, so the existing rule that finishes
// a turn after a named tool applies to it.
func (s templateSession) stopAfterTools() map[string]struct{} {
	if s.failedChecks < chattool.MaxFailedTemplateChecks {
		return nil
	}
	return map[string]struct{}{chattool.CheckTemplateToolName: {}}
}

// failedTemplateChecks counts the failed checks in the current turn. The
// count is read from the stored tool results, so it survives a restart and
// a move of the chat to another replica.
func failedTemplateChecks(messages []database.ChatMessage) (int, error) {
	failed := 0
	for _, msg := range messages[currentTurnStartIndex(messages):] {
		if msg.Deleted || msg.Compressed || msg.Role != database.ChatMessageRoleTool {
			continue
		}
		parts, err := chatprompt.ParseContent(msg)
		if err != nil {
			return 0, xerrors.Errorf("parse tool message: %w", err)
		}
		for _, part := range parts {
			if part.Type != codersdk.ChatMessagePartTypeToolResult || part.IsError || part.ToolName != chattool.CheckTemplateToolName {
				continue
			}
			var result chattool.TemplateCheckResult
			if err := json.Unmarshal(part.Result, &result); err != nil {
				continue
			}
			if result.Status == codersdk.TemplateDraftCheckFailed {
				failed++
			}
		}
	}
	return failed, nil
}
