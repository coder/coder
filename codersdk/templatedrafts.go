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
	// The newest check that ran on the files of the waiting proposal. It is
	// not set when no proposal waits or when its files were not checked. A
	// proposal whose check failed cannot be accepted.
	ProposalCheck *TemplateDraftCheck `json:"proposal_check,omitempty"`
	CreatedAt     time.Time           `json:"created_at" format:"date-time"`
	UpdatedAt     time.Time           `json:"updated_at" format:"date-time"`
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
