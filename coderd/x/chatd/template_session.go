package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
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
	// decisionNote tells the model what the user decided about its last
	// proposal. It is empty when the proposal still waits or when the chat
	// has made none.
	decisionNote string
}

// ErrTemplateWritingDisabled ends a turn of a template writing chat when the
// deployment has turned template writing off.
var ErrTemplateWritingDisabled = xerrors.New("AI template writing is turned off on this deployment")

// ErrTemplateAccessLost ends a turn of a template writing chat when its
// owner may no longer update the template.
var ErrTemplateAccessLost = xerrors.New("You can no longer edit this template")

// ErrTemplateWritingExperimentOff ends a turn of a template writing chat
// while the experiment is off.
var ErrTemplateWritingExperimentOff = xerrors.New("AI template writing needs the ai-template-writing experiment, which is off on this deployment")

const templateHandEditNote = "The user has changed the template files by hand since you last read them. " +
	"Call " + chattool.ReadTemplateFilesToolName + " before you answer or edit, and keep the user's changes."

const (
	templateProposalAcceptedNote = "The user accepted your last proposal. Its changes are now part of the draft, " +
		"and no proposal waits for a decision."
	templateProposalRejectedNote = "The user rejected your last proposal. The draft is back at the files the user " +
		"last accepted and does not hold that change. Do not describe the change as part of the draft, and do " +
		"not tell the user to accept or publish it. Call " + chattool.ReadTemplateFilesToolName + " before you edit again."
)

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
		// The error carries its own message and kind. Without them the chat
		// would store the text of this wrapped error and call the stop an
		// unexpected failure.
		return templateSession{}, errors.Join(errTerminalGeneration, chaterror.WithClassification(
			ErrTemplateAccessLost,
			chaterror.ClassifiedError{
				Message: "You can no longer edit this template.",
				Kind:    codersdk.ChatErrorKindTemplateAccessLost,
			},
		))
	}
	if err != nil {
		return templateSession{}, xerrors.Errorf("load template draft: %w", err)
	}
	if !p.experiments.Enabled(codersdk.ExperimentAITemplateWriting) {
		// A chat that was opened while the experiment was on keeps its
		// draft. The experiment is read on every turn, so such a chat stops
		// here, before the provider is called. Trying again cannot help.
		return templateSession{}, errors.Join(errTerminalGeneration, ErrTemplateWritingExperimentOff)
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
		decisionNote: templateDecisionNote(promptRows, draft),
	}, nil
}

// templateDecisionNote says what happened to the chat's last proposal since
// the model made it. The model is not part of an accept or a reject, so
// without the note it goes on from its own last message and can describe a
// rejected change as if it were in the draft.
//
// The answer is read from the stored tool results and the draft, so it
// survives a restart and is the same on every turn until the next edit.
func templateDecisionNote(messages []database.ChatMessage, draft database.TemplateDraft) string {
	var proposalID, acceptedID uuid.UUID
	for _, msg := range messages {
		if msg.Deleted || msg.Compressed || msg.Role != database.ChatMessageRoleTool {
			continue
		}
		parts, err := chatprompt.ParseContent(msg)
		if err != nil {
			continue
		}
		for _, part := range parts {
			if part.Type != codersdk.ChatMessagePartTypeToolResult || part.IsError {
				continue
			}
			switch part.ToolName {
			case chattool.EditTemplateFilesToolName:
				var result chattool.TemplateEditResult
				if err := json.Unmarshal(part.Result, &result); err == nil {
					proposalID = result.ProposalID
					acceptedID = result.AcceptedID
				}
			case chattool.CheckTemplateToolName:
				var result chattool.TemplateCheckResult
				if err := json.Unmarshal(part.Result, &result); err == nil && result.Stopped {
					// The check limit dropped the proposal, and the
					// check's own result already told the model.
					proposalID = uuid.Nil
				}
			}
		}
	}
	switch {
	case proposalID == uuid.Nil:
		return ""
	case draft.ProposalFileID.Valid:
		// Either the model's proposal still waits, or the user stored a
		// proposal of their own. Neither is a decision on the model's.
		return ""
	case draft.AcceptedFileID == proposalID:
		return templateProposalAcceptedNote
	case draft.AcceptedFileID == acceptedID:
		return templateProposalRejectedNote
	default:
		// The user has changed the accepted files by hand since. The
		// draft no longer shows what they decided, so say nothing rather
		// than guess. The hand edit note makes the model read the files.
		return ""
	}
}

// templateNotePrefix marks a note as written by the server, so the model
// does not take it for the user's words.
const templateNotePrefix = "Note from Coder, not written by the user: "

// withNotes adds what happened to the draft since the model last worked on
// it to the newest user message.
//
// The notes say "your last proposal" and "since you last read them", so the
// model has to see them after its own last message. A system message cannot
// do that: providers move every system message to the start of the request
// or drop the ones that come later.
func (s templateSession) withNotes(prompt []fantasy.Message) []fantasy.Message {
	var notes []fantasy.MessagePart
	if s.handEdited {
		notes = append(notes, fantasy.TextPart{Text: templateNotePrefix + templateHandEditNote})
	}
	if s.decisionNote != "" {
		notes = append(notes, fantasy.TextPart{Text: templateNotePrefix + s.decisionNote})
	}
	if len(notes) == 0 {
		return prompt
	}
	for i := len(prompt) - 1; i >= 0; i-- {
		if prompt[i].Role != fantasy.MessageRoleUser {
			continue
		}
		out := slices.Clone(prompt)
		out[i].Content = slices.Concat(notes, prompt[i].Content)
		return out
	}
	return prompt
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
