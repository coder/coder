package codersdk

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// TemplateDraft is the working copy of a template that a template writing
// chat edits. The template itself does not change until a version is
// published from the draft.
type TemplateDraft struct {
	ChatID     uuid.UUID `json:"chat_id" format:"uuid"`
	TemplateID uuid.UUID `json:"template_id" format:"uuid"`
	// The template version the draft was opened from.
	BaseVersionID uuid.UUID `json:"base_version_id" format:"uuid"`
	// True while a change waits for the user to accept or reject it.
	HasProposal bool `json:"has_proposal"`
	// True when no change waits and the newest check of the accepted files
	// passed. Only then can the draft be published.
	FilesChecked bool `json:"files_checked"`
	// The newest check that ran on the accepted files. It is not set when
	// those files were not checked. For a published draft it is the check
	// that was published.
	LastCheck *TemplateDraftCheck `json:"last_check,omitempty"`
	// The newest check that ran on the files of the waiting proposal. It is
	// not set when no proposal waits or when its files were not checked. A
	// proposal whose check failed cannot be accepted.
	ProposalCheck *TemplateDraftCheck `json:"proposal_check,omitempty"`
	// True after the user changed files by hand, until the agent has read
	// the files again.
	HandEdited bool `json:"hand_edited"`
	// True when the template's active version is no longer the version the
	// draft was opened from. The draft does not hold what that version
	// changed, and publishing it needs accept_template_change. Always false
	// for a published draft.
	TemplateChanged bool `json:"template_changed"`
	// A version message built from the summaries of the accepted
	// proposals.
	SuggestedVersionMessage string `json:"suggested_version_message"`
	// Set once the draft is published. A published draft cannot change.
	PublishedVersionID *uuid.UUID `json:"published_version_id,omitempty" format:"uuid"`
	CreatedAt          time.Time  `json:"created_at" format:"date-time"`
	UpdatedAt          time.Time  `json:"updated_at" format:"date-time"`
}

type TemplateDraftFileState string

const (
	// TemplateDraftFileStateAccepted is the files the user has accepted.
	TemplateDraftFileStateAccepted TemplateDraftFileState = "accepted"
	// TemplateDraftFileStateCurrent is the waiting proposal when there is
	// one, and the accepted files otherwise.
	TemplateDraftFileStateCurrent TemplateDraftFileState = "current"
)

// TemplateDraftFiles holds the text files of a draft, by path.
type TemplateDraftFiles struct {
	Files map[string]string `json:"files"`
}

// TemplateDraftFileChange sets the content of one file, or deletes the file
// when Content is null.
type TemplateDraftFileChange struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

type ProposeTemplateDraftRequest struct {
	Changes []TemplateDraftFileChange `json:"changes"`
	// Summary is one sentence that says what the proposal does. It is used
	// for the suggested version message when the proposal is accepted.
	Summary string `json:"summary,omitempty"`
}

type TemplateDraftFileStatus string

const (
	TemplateDraftFileAdded    TemplateDraftFileStatus = "added"
	TemplateDraftFileModified TemplateDraftFileStatus = "modified"
	TemplateDraftFileDeleted  TemplateDraftFileStatus = "deleted"
)

type TemplateDraftFileDiff struct {
	Path   string                  `json:"path"`
	Status TemplateDraftFileStatus `json:"status"`
	Before string                  `json:"before"`
	After  string                  `json:"after"`
}

// TemplateDraftDiff lists the files the waiting proposal changes.
type TemplateDraftDiff struct {
	Files []TemplateDraftFileDiff `json:"files"`
}

type TemplateDraftCheckStatus string

const (
	TemplateDraftCheckRunning TemplateDraftCheckStatus = "running"
	TemplateDraftCheckPassed  TemplateDraftCheckStatus = "passed"
	TemplateDraftCheckFailed  TemplateDraftCheckStatus = "failed"
)

// TemplateDraftCheck is the result of running a template import on the
// files of a draft.
type TemplateDraftCheck struct {
	ID     uuid.UUID                `json:"id" format:"uuid"`
	Status TemplateDraftCheckStatus `json:"status"`
	// The provisioner's error text when the check failed.
	Error string `json:"error,omitempty"`
	// The error lines of the import log when the check failed. They say
	// what is wrong with the files.
	ErrorLogs []string `json:"error_logs,omitempty"`
}

func templateDraftRequest[T any](ctx context.Context, c *Client, method, path string, body any) (T, error) {
	var out T
	res, err := c.Request(ctx, method, path, body)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return out, ReadBodyAsError(res)
	}
	return out, ReadBodyAsJSON(res, &out)
}

// TemplateDraft returns the draft of a template writing chat.
func (c *Client) TemplateDraft(ctx context.Context, chatID uuid.UUID) (TemplateDraft, error) {
	return templateDraftRequest[TemplateDraft](ctx, c, http.MethodGet,
		fmt.Sprintf("/api/v2/chats/%s/template-draft", chatID), nil)
}

// TemplateDraftFiles returns the files of a draft in the given state.
func (c *Client) TemplateDraftFiles(ctx context.Context, chatID uuid.UUID, state TemplateDraftFileState) (TemplateDraftFiles, error) {
	return templateDraftRequest[TemplateDraftFiles](ctx, c, http.MethodGet,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/files?state=%s", chatID, state), nil)
}

// ProposeTemplateDraft stores a change on the draft that waits for the user
// to accept or reject it.
func (c *Client) ProposeTemplateDraft(ctx context.Context, chatID uuid.UUID, req ProposeTemplateDraftRequest) (TemplateDraft, error) {
	return templateDraftRequest[TemplateDraft](ctx, c, http.MethodPut,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/proposal", chatID), req)
}

// TemplateDraftDiff returns the files the waiting proposal changes.
func (c *Client) TemplateDraftDiff(ctx context.Context, chatID uuid.UUID) (TemplateDraftDiff, error) {
	return templateDraftRequest[TemplateDraftDiff](ctx, c, http.MethodGet,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/proposal", chatID), nil)
}

// AcceptTemplateDraftProposal makes the waiting proposal the accepted files.
func (c *Client) AcceptTemplateDraftProposal(ctx context.Context, chatID uuid.UUID) (TemplateDraft, error) {
	return templateDraftRequest[TemplateDraft](ctx, c, http.MethodPost,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/proposal/accept", chatID), nil)
}

// RejectTemplateDraftProposal drops the waiting proposal.
func (c *Client) RejectTemplateDraftProposal(ctx context.Context, chatID uuid.UUID) (TemplateDraft, error) {
	return templateDraftRequest[TemplateDraft](ctx, c, http.MethodPost,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/proposal/reject", chatID), nil)
}

// StartTemplateDraftCheck starts a template import on the draft's current
// files.
func (c *Client) StartTemplateDraftCheck(ctx context.Context, chatID uuid.UUID) (TemplateDraftCheck, error) {
	return templateDraftRequest[TemplateDraftCheck](ctx, c, http.MethodPost,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/checks", chatID), nil)
}

// TemplateDraftCheck returns the state of a check.
func (c *Client) TemplateDraftCheck(ctx context.Context, chatID, checkID uuid.UUID) (TemplateDraftCheck, error) {
	return templateDraftRequest[TemplateDraftCheck](ctx, c, http.MethodGet,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/checks/%s", chatID, checkID), nil)
}

// EditTemplateDraftFilesRequest changes the accepted files of a draft
// directly, without a proposal.
type EditTemplateDraftFilesRequest struct {
	Changes []TemplateDraftFileChange `json:"changes"`
}

type TemplateDraftPublishMode string

const (
	// TemplateDraftPublishCheckedVersion makes the hidden version of the
	// passed check visible. No second import runs.
	TemplateDraftPublishCheckedVersion TemplateDraftPublishMode = "checked_version"
	// TemplateDraftPublishNewVersion creates a new version from the draft's
	// files and starts an import for it. The version cannot be made active
	// in the same call.
	TemplateDraftPublishNewVersion TemplateDraftPublishMode = "new_version"
)

// PublishTemplateDraftRequest publishes the accepted files of a draft as a
// template version.
type PublishTemplateDraftRequest struct {
	// Name of the new version. A name is generated when it is empty.
	Name string `json:"name,omitempty"`
	// Message of the new version. The version has no message when it is
	// empty. The draft's suggested message is not used in its place, so a
	// caller that wants it has to send it.
	Message string `json:"message,omitempty"`
	// MakeActive also makes the new version the template's active version.
	MakeActive bool `json:"make_active,omitempty"`
	// Mode defaults to checked_version.
	Mode TemplateDraftPublishMode `json:"mode,omitempty" enums:"checked_version,new_version"`
	// AcceptTemplateChange publishes the draft although the template's
	// active version changed after the draft was opened. Without it such a
	// publish is refused, because the new version would leave out what the
	// active version changed.
	AcceptTemplateChange bool `json:"accept_template_change,omitempty"`
}

type TemplateWritingNotReadyReason string

const (
	// TemplateWritingDisabled means the deployment turned the feature off.
	TemplateWritingDisabled TemplateWritingNotReadyReason = "disabled"
	// TemplateWritingNoProvider means no AI provider is set up.
	TemplateWritingNoProvider TemplateWritingNotReadyReason = "no_provider"
	// TemplateWritingNoModel means no chat model is set up.
	TemplateWritingNoModel TemplateWritingNotReadyReason = "no_model"
	// TemplateWritingNoAgentsAccess means the user may edit the template
	// but may not use Coder Agents.
	TemplateWritingNoAgentsAccess TemplateWritingNotReadyReason = "no_agents_access"
)

// TemplateWritingReadiness says whether the caller can start a template
// writing chat on a template, and what is missing when they cannot.
type TemplateWritingReadiness struct {
	Ready bool `json:"ready"`
	// Reason is the first thing that is missing. Empty when ready.
	Reason TemplateWritingNotReadyReason `json:"reason,omitempty"`
	// CanFix is true when the caller is able to fix the missing piece.
	CanFix bool `json:"can_fix"`
}

// EditTemplateDraftFiles changes the accepted files of a chat's draft
// directly. The files then need a new check before they can be published.
func (c *Client) EditTemplateDraftFiles(ctx context.Context, chatID uuid.UUID, req EditTemplateDraftFilesRequest) (TemplateDraft, error) {
	return templateDraftRequest[TemplateDraft](ctx, c, http.MethodPatch,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/files", chatID), req)
}

// PublishTemplateDraft publishes the accepted files of a chat's draft as a
// template version and closes the draft.
func (c *Client) PublishTemplateDraft(ctx context.Context, chatID uuid.UUID, req PublishTemplateDraftRequest) (TemplateVersion, error) {
	return templateDraftRequest[TemplateVersion](ctx, c, http.MethodPost,
		fmt.Sprintf("/api/v2/chats/%s/template-draft/publish", chatID), req)
}

// TemplateWritingReadiness reports whether the caller can start a template
// writing chat on the template.
func (c *Client) TemplateWritingReadiness(ctx context.Context, templateID uuid.UUID) (TemplateWritingReadiness, error) {
	return templateDraftRequest[TemplateWritingReadiness](ctx, c, http.MethodGet,
		fmt.Sprintf("/api/v2/templates/%s/template-writing", templateID), nil)
}
