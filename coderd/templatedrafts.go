package coderd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/codersdk"
)

func (api *API) templateDrafts() *aitemplate.Drafts {
	return &aitemplate.Drafts{
		DB:     api.Database,
		Pubsub: api.Pubsub,
		Logger: api.Logger.Named("aitemplate"),
	}
}

// openTemplateDraftOnCreate makes a new chat a template writing chat. It
// checks that the owner may edit the template, then sets the create options
// so the draft is written in the transaction that creates the chat. ctx must
// carry the chat owner's RBAC actor.
func (api *API) openTemplateDraftOnCreate(ctx context.Context, req codersdk.CreateChatRequest, opts *chatd.CreateOptions) error {
	if !api.Experiments.Enabled(codersdk.ExperimentAITemplateWriting) {
		return httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
			Message: "template_id requires the ai-template-writing experiment.",
		})
	}
	template, err := api.Database.GetTemplateByID(ctx, *req.TemplateID)
	if httpapi.Is404Error(err) {
		return httperror.NewResponseError(http.StatusNotFound, codersdk.Response{
			Message: "Template not found.",
		})
	}
	if err != nil {
		return httperror.NewResponseError(http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching template.",
			Detail:  err.Error(),
		})
	}
	if template.OrganizationID != req.OrganizationID {
		return httperror.NewResponseError(http.StatusBadRequest, codersdk.Response{
			Message: "The template belongs to another organization.",
		})
	}
	if !api.HTTPAuth.AuthorizeContext(ctx, policy.ActionUpdate, template) {
		return httperror.NewResponseError(http.StatusForbidden, codersdk.Response{
			Message: "You do not have permission to edit this template.",
		})
	}

	chatID := uuid.New()
	opts.ID = chatID
	opts.BeforeInsert = func(store database.Store) error {
		_, err := api.templateDrafts().Open(ctx, store, chatID, template)
		return err
	}
	return nil
}

// checkTemplateWritingEnabled refuses a prompt to a template writing chat
// while the experiment is off. A chat that was opened while the experiment
// was on keeps its draft, so the draft routes alone do not stop it: a prompt
// would still reach the model with the template tools. ctx must carry the
// caller's RBAC actor.
func (api *API) checkTemplateWritingEnabled(ctx context.Context, chat database.Chat) error {
	if api.Experiments.Enabled(codersdk.ExperimentAITemplateWriting) {
		return nil
	}
	_, err := api.Database.GetTemplateDraftByChatID(ctx, chat.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return httperror.NewResponseError(http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching template draft.",
			Detail:  err.Error(),
		})
	}
	return httperror.NewResponseError(http.StatusForbidden, codersdk.Response{
		Message: fmt.Sprintf("%s functionality requires enabling the '%s' experiment.",
			codersdk.ExperimentAITemplateWriting.DisplayName(), codersdk.ExperimentAITemplateWriting),
	})
}

func writeTemplateDraftError(ctx context.Context, rw http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
			Message: "This chat has no template draft.",
		})
	case errors.Is(err, aitemplate.ErrCheckNotFound):
		httpapi.Write(ctx, rw, http.StatusNotFound, codersdk.Response{
			Message: "Check not found.",
		})
	case errors.Is(err, aitemplate.ErrProposalWaiting):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "A proposal is already waiting. Accept or reject it first.",
		})
	case errors.Is(err, aitemplate.ErrNoProposal):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "No proposal is waiting on this draft.",
		})
	case errors.Is(err, aitemplate.ErrProposalCheckFailed):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "The last check of this proposal failed. Reject it, or ask for a fix.",
		})
	case errors.Is(err, aitemplate.ErrNoChanges):
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "The proposal changes no file.",
		})
	case errors.Is(err, aitemplate.ErrInvalidPath):
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid file path.",
			Detail:  err.Error(),
		})
	case httpapi.IsUnauthorizedError(err):
		httpapi.Forbidden(rw)
	default:
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error handling template draft.",
			Detail:  err.Error(),
		})
	}
}

// writeTemplateDraft writes the draft with the newest check of its waiting
// proposal, so a client can tell a proposal that failed its check from one
// that passed.
func (api *API) writeTemplateDraft(ctx context.Context, rw http.ResponseWriter, draft database.TemplateDraft) {
	out := codersdk.TemplateDraft{
		ChatID:        draft.ChatID,
		TemplateID:    draft.TemplateID,
		BaseVersionID: draft.BaseVersionID,
		HasProposal:   draft.ProposalFileID.Valid,
		CreatedAt:     draft.CreatedAt,
		UpdatedAt:     draft.UpdatedAt,
	}
	check, err := api.templateDrafts().ProposalCheck(ctx, draft)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	if check != nil {
		converted := convertTemplateDraftCheck(*check)
		out.ProposalCheck = &converted
	}
	httpapi.Write(ctx, rw, http.StatusOK, out)
}

func convertTemplateDraftCheck(check aitemplate.Check) codersdk.TemplateDraftCheck {
	return codersdk.TemplateDraftCheck{
		ID:        check.ID,
		Status:    check.Status,
		Error:     check.Error,
		ErrorLogs: check.ErrorLogs,
	}
}

// @Summary Get template draft
// @Description Returns the draft of a template writing chat. Use it to see whether a change waits for a decision.
// @ID get-template-draft
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Produce json
// @Success 200 {object} codersdk.TemplateDraft
// @Router /api/v2/chats/{chat}/template-draft [get]
func (api *API) chatTemplateDraft(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	draft, err := api.templateDrafts().Get(ctx, httpmw.ChatParam(r).ID)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	api.writeTemplateDraft(ctx, rw, draft)
}

// @Summary Get template draft files
// @Description Returns the files of a draft, either the accepted files or the files with the waiting proposal applied.
// @ID get-template-draft-files
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Param state query string false "Which files to return" Enums(accepted,current)
// @Produce json
// @Success 200 {object} codersdk.TemplateDraftFiles
// @Router /api/v2/chats/{chat}/template-draft/files [get]
func (api *API) templateDraftFiles(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	state := aitemplate.FileStateCurrent
	switch codersdk.TemplateDraftFileState(r.URL.Query().Get("state")) {
	case "", codersdk.TemplateDraftFileStateCurrent:
	case codersdk.TemplateDraftFileStateAccepted:
		state = aitemplate.FileStateAccepted
	default:
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid state. Use accepted or current.",
		})
		return
	}
	files, err := api.templateDrafts().Files(ctx, httpmw.ChatParam(r).ID, state)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, codersdk.TemplateDraftFiles{Files: files})
}

// @Summary Propose template draft
// @Description Stores a change to the accepted files as the waiting proposal. The accepted files stay as they are until the proposal is accepted.
// @ID propose-template-draft
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Param request body codersdk.ProposeTemplateDraftRequest true "File changes"
// @Accept json
// @Produce json
// @Success 200 {object} codersdk.TemplateDraft
// @Router /api/v2/chats/{chat}/template-draft/proposal [put]
func (api *API) putTemplateDraftProposal(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req codersdk.ProposeTemplateDraftRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	changes := make([]aitemplate.FileChange, 0, len(req.Changes))
	for _, change := range req.Changes {
		changes = append(changes, aitemplate.FileChange{Path: change.Path, Content: change.Content})
	}
	draft, err := api.templateDrafts().Propose(ctx, httpmw.ChatParam(r).ID, httpmw.APIKey(r).UserID, changes)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	api.writeTemplateDraft(ctx, rw, draft)
}

// @Summary Get template draft proposal
// @Description Returns each file the waiting proposal changes, with its content before and after. Use it to show the change for review.
// @ID get-template-draft-proposal
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Produce json
// @Success 200 {object} codersdk.TemplateDraftDiff
// @Router /api/v2/chats/{chat}/template-draft/proposal [get]
func (api *API) templateDraftProposal(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	diffs, err := api.templateDrafts().Diff(ctx, httpmw.ChatParam(r).ID)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	resp := codersdk.TemplateDraftDiff{Files: make([]codersdk.TemplateDraftFileDiff, 0, len(diffs))}
	for _, diff := range diffs {
		resp.Files = append(resp.Files, codersdk.TemplateDraftFileDiff{
			Path:   diff.Path,
			Status: diff.Status,
			Before: diff.Before,
			After:  diff.After,
		})
	}
	httpapi.Write(ctx, rw, http.StatusOK, resp)
}

// @Summary Accept template draft proposal
// @Description Makes the waiting proposal the accepted files of the draft. The template itself does not change.
// @ID accept-template-draft-proposal
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Produce json
// @Success 200 {object} codersdk.TemplateDraft
// @Router /api/v2/chats/{chat}/template-draft/proposal/accept [post]
func (api *API) postTemplateDraftProposalAccept(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	draft, err := api.templateDrafts().Accept(ctx, httpmw.ChatParam(r).ID)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	api.writeTemplateDraft(ctx, rw, draft)
}

// @Summary Reject template draft proposal
// @Description Drops the waiting proposal. The accepted files of the draft stay as they are.
// @ID reject-template-draft-proposal
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Produce json
// @Success 200 {object} codersdk.TemplateDraft
// @Router /api/v2/chats/{chat}/template-draft/proposal/reject [post]
func (api *API) postTemplateDraftProposalReject(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	draft, err := api.templateDrafts().Reject(ctx, httpmw.ChatParam(r).ID)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	api.writeTemplateDraft(ctx, rw, draft)
}

// @Summary Start template draft check
// @Description Runs a template import on the files of the draft in a hidden template version, to find out whether they are valid.
// @ID start-template-draft-check
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Produce json
// @Success 201 {object} codersdk.TemplateDraftCheck
// @Router /api/v2/chats/{chat}/template-draft/checks [post]
func (api *API) postTemplateDraftCheck(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	check, err := api.templateDrafts().StartCheck(ctx, httpmw.ChatParam(r).ID, httpmw.APIKey(r).UserID)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusCreated, convertTemplateDraftCheck(check))
}

// @Summary Get template draft check
// @Description Returns the status of a check, and the provisioner's error when it failed.
// @ID get-template-draft-check
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Param check path string true "Check ID" format(uuid)
// @Produce json
// @Success 200 {object} codersdk.TemplateDraftCheck
// @Router /api/v2/chats/{chat}/template-draft/checks/{check} [get]
func (api *API) templateDraftCheck(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	checkID, err := uuid.Parse(chi.URLParam(r, "check"))
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Invalid check ID.",
		})
		return
	}
	check, err := api.templateDrafts().Check(ctx, httpmw.ChatParam(r).ID, checkID)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	httpapi.Write(ctx, rw, http.StatusOK, convertTemplateDraftCheck(check))
}
