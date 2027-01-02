package coderd

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpapi/httperror"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/aitemplate"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
)

const (
	templateWritingDisabledMessage = "AI template writing is turned off on this deployment."
	templateDraftClosedMessage     = "This draft was published and can no longer change."
)

const templateAccessLostMessage = "You can no longer edit this template."

const templateChangedMessage = "The template changed since this draft started."

// isTemplateWritingChat reports whether the chat has a template draft. The
// caller must already be allowed to read the chat. A draft that the caller
// may no longer read still counts, because that refusal is about the
// template and only happens when the draft exists.
func (api *API) isTemplateWritingChat(ctx context.Context, chatID uuid.UUID) (bool, error) {
	_, err := api.Database.GetTemplateDraftByChatID(ctx, chatID)
	switch {
	case err == nil, httpapi.IsUnauthorizedError(err):
		return true, nil
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, err
	}
}

// templateFilesHidden reports whether the chat has a template draft that
// the caller may not read. The chat stays readable to its owner after they
// lose the template, and its tool calls hold the template's files.
func (api *API) templateFilesHidden(ctx context.Context, chatID uuid.UUID) (bool, error) {
	_, err := api.Database.GetTemplateDraftByChatID(ctx, chatID)
	switch {
	case err == nil, errors.Is(err, sql.ErrNoRows):
		return false, nil
	case httpapi.IsUnauthorizedError(err):
		return true, nil
	default:
		return false, err
	}
}

// hideTemplateFiles removes the arguments and results of the template
// tools from the parts. The parts stay, so a client can still show that
// the tools ran.
func hideTemplateFiles(parts []codersdk.ChatMessagePart) {
	for i := range parts {
		switch parts[i].ToolName {
		case chattool.ReadTemplateFilesToolName, chattool.EditTemplateFilesToolName, chattool.CheckTemplateToolName:
			parts[i].Args = nil
			parts[i].ArgsDelta = ""
			parts[i].Result = nil
			parts[i].ResultDelta = ""
		}
	}
}

// hideTemplateFilesInEvents replaces the events that hold template files.
// The chat daemon can hand the same message to more than one stream, so a
// message is copied before it is changed.
func hideTemplateFilesInEvents(events []codersdk.ChatStreamEvent) {
	for i := range events {
		if events[i].Message != nil {
			message := *events[i].Message
			message.Content = slices.Clone(message.Content)
			hideTemplateFiles(message.Content)
			events[i].Message = &message
		}
		if events[i].MessagePart != nil {
			part := *events[i].MessagePart
			parts := []codersdk.ChatMessagePart{part.Part}
			hideTemplateFiles(parts)
			part.Part = parts[0]
			events[i].MessagePart = &part
		}
	}
}

func (api *API) templateDrafts() *aitemplate.Drafts {
	return &aitemplate.Drafts{
		DB:      api.Database,
		Pubsub:  api.Pubsub,
		Logger:  api.Logger.Named("aitemplate"),
		Metrics: api.templateWritingMetrics,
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
	if api.DeploymentValues.AI.Chat.TemplateWritingDisabled.Value() {
		return httperror.NewResponseError(http.StatusForbidden, codersdk.Response{
			Message: templateWritingDisabledMessage,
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

// checkTemplateSessionPrompt refuses a prompt to a template writing chat
// that cannot take one: the experiment is off, the deployment turned
// template writing off, or the draft was published. A chat keeps its draft
// in each of these cases, so the draft routes alone do not stop a prompt.
//
// The prompt is refused here, before it is stored. A prompt that is stored
// and then fails inside the turn stays in the conversation, and the model
// acts on it in the next turn that runs. ctx must carry the caller's RBAC
// actor.
func (api *API) checkTemplateSessionPrompt(ctx context.Context, chat database.Chat) error {
	draft, err := api.Database.GetTemplateDraftByChatID(ctx, chat.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if httpapi.IsUnauthorizedError(err) {
		// The route already read the chat, so what the caller lacks is
		// permission to update the template.
		return httperror.NewResponseError(http.StatusForbidden, codersdk.Response{
			Message: templateAccessLostMessage,
		})
	}
	if err != nil {
		return httperror.NewResponseError(http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching template draft.",
			Detail:  err.Error(),
		})
	}
	if !api.Experiments.Enabled(codersdk.ExperimentAITemplateWriting) {
		return httperror.NewResponseError(http.StatusForbidden, codersdk.Response{
			Message: fmt.Sprintf("%s functionality requires enabling the '%s' experiment.",
				codersdk.ExperimentAITemplateWriting.DisplayName(), codersdk.ExperimentAITemplateWriting),
		})
	}
	if api.DeploymentValues.AI.Chat.TemplateWritingDisabled.Value() {
		return httperror.NewResponseError(http.StatusForbidden, codersdk.Response{
			Message: templateWritingDisabledMessage,
		})
	}
	if draft.ClosedAt.Valid {
		return httperror.NewResponseError(http.StatusConflict, codersdk.Response{
			Message: templateDraftClosedMessage,
		})
	}
	return nil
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
	case errors.Is(err, aitemplate.ErrDraftClosed):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: templateDraftClosedMessage,
		})
	case errors.Is(err, aitemplate.ErrFilesNotChecked):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "The files need a check that passes before they can be published.",
		})
	case errors.Is(err, aitemplate.ErrTemplateChanged):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: templateChangedMessage,
			Detail:  "Another version became active after this draft was opened, and the draft does not hold its changes. Confirm that you accept this to publish anyway.",
		})
	case errors.Is(err, aitemplate.ErrVersionNameTaken):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "This template already has a version with that name.",
			Validations: []codersdk.ValidationError{{
				Field:  "name",
				Detail: "This value is already in use and should be unique.",
			}},
		})
	case errors.Is(err, aitemplate.ErrActivateNeedsCheckedVersion):
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "A newly imported version cannot be made active in the same call. Make it active after its import has finished.",
		})
	case httpapi.IsUnauthorizedError(err):
		// The chat was already read by the route, so what the caller lacks
		// here is permission to update the template.
		httpapi.Write(ctx, rw, http.StatusForbidden, codersdk.Response{
			Message: templateAccessLostMessage,
		})
	default:
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error handling template draft.",
			Detail:  err.Error(),
		})
	}
}

// writeTemplateDraft answers with the draft, what can be done with it now,
// and the newest check of its waiting proposal, so a client can tell a
// proposal that failed its check from one that passed.
func (api *API) writeTemplateDraft(ctx context.Context, rw http.ResponseWriter, draft database.TemplateDraft) {
	state, err := api.templateDrafts().State(ctx, draft)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	out := codersdk.TemplateDraft{
		ChatID:                  draft.ChatID,
		TemplateID:              draft.TemplateID,
		BaseVersionID:           draft.BaseVersionID,
		HasProposal:             draft.ProposalFileID.Valid,
		FilesChecked:            state.FilesChecked,
		TemplateChanged:         state.TemplateChanged,
		HandEdited:              draft.HandEdited,
		SuggestedVersionMessage: aitemplate.VersionMessage(draft.AcceptedSummaries),
		CreatedAt:               draft.CreatedAt,
		UpdatedAt:               draft.UpdatedAt,
	}
	if state.LastCheck != nil {
		check := convertTemplateDraftCheck(*state.LastCheck)
		out.LastCheck = &check
	}
	if draft.PublishedVersionID.Valid {
		out.PublishedVersionID = &draft.PublishedVersionID.UUID
	}
	proposalCheck, err := api.templateDrafts().ProposalCheck(ctx, draft)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	if proposalCheck != nil {
		converted := convertTemplateDraftCheck(*proposalCheck)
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
	draft, err := api.templateDrafts().Propose(ctx, httpmw.ChatParam(r).ID, httpmw.APIKey(r).UserID, changes, req.Summary)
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
	api.templateWritingMetrics.CheckStarted(aitemplate.CheckSourceUser)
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

// @Summary Edit template draft files
// @Description Changes the accepted files of a draft by hand. The draft is marked as edited by hand so that the agent reads the files again.
// @ID edit-template-draft-files
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Accept json
// @Produce json
// @Param request body codersdk.EditTemplateDraftFilesRequest true "File changes"
// @Success 200 {object} codersdk.TemplateDraft
// @Router /api/v2/chats/{chat}/template-draft/files [patch]
func (api *API) patchTemplateDraftFiles(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req codersdk.EditTemplateDraftFilesRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	changes := make([]aitemplate.FileChange, 0, len(req.Changes))
	for _, change := range req.Changes {
		changes = append(changes, aitemplate.FileChange{Path: change.Path, Content: change.Content})
	}
	draft, err := api.templateDrafts().HandEdit(ctx, httpmw.ChatParam(r).ID, httpmw.APIKey(r).UserID, changes)
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	api.writeTemplateDraft(ctx, rw, draft)
}

// @Summary Publish template draft
// @Description Makes the checked files of a draft a version of the template. It is refused unless the accepted files are the files of the newest check and that check passed.
// @ID publish-template-draft
// @Security CoderSessionToken
// @Tags Chats
// @Param chat path string true "Chat ID" format(uuid)
// @Accept json
// @Produce json
// @Param request body codersdk.PublishTemplateDraftRequest true "Publish options"
// @Success 201 {object} codersdk.TemplateVersion
// @Router /api/v2/chats/{chat}/template-draft/publish [post]
func (api *API) postTemplateDraftPublish(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	chat := httpmw.ChatParam(r)
	aReq, commitAudit := audit.InitRequest[database.TemplateVersion](rw, &audit.RequestParams{
		Audit:          *api.Auditor.Load(),
		Log:            api.Logger,
		Request:        r,
		Action:         database.AuditActionCreate,
		OrganizationID: chat.OrganizationID,
	})
	defer commitAudit()

	var req codersdk.PublishTemplateDraftRequest
	if !httpapi.Read(ctx, rw, r, &req) {
		return
	}
	mode := aitemplate.PublishCheckedVersion
	switch req.Mode {
	case "", codersdk.TemplateDraftPublishCheckedVersion:
	case codersdk.TemplateDraftPublishNewVersion:
		mode = aitemplate.PublishNewVersion
	default:
		httpapi.Write(ctx, rw, http.StatusBadRequest, codersdk.Response{
			Message: "Unknown publish mode.",
			Validations: []codersdk.ValidationError{{
				Field:  "mode",
				Detail: "Must be checked_version or new_version.",
			}},
		})
		return
	}

	version, err := api.templateDrafts().Publish(ctx, chat.ID, httpmw.APIKey(r).UserID, aitemplate.PublishOptions{
		Name:                 req.Name,
		Message:              req.Message,
		MakeActive:           req.MakeActive,
		Mode:                 mode,
		AcceptTemplateChange: req.AcceptTemplateChange,
	})
	if err != nil {
		writeTemplateDraftError(ctx, rw, err)
		return
	}
	// The version was inserted without an audit entry when it was a hidden
	// check, so publishing is where its creation is recorded.
	aReq.New = version
	if req.MakeActive {
		api.publishTemplateUpdate(ctx, version.TemplateID.UUID)
	}

	job, err := api.Database.GetProvisionerJobByID(ctx, version.JobID)
	if err != nil {
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Internal error fetching the version's import job.",
			Detail:  err.Error(),
		})
		return
	}
	httpapi.Write(ctx, rw, http.StatusCreated, convertTemplateVersion(version, convertProvisionerJob(database.GetProvisionerJobsByIDsWithQueuePositionRow{
		ProvisionerJob: job,
	}), nil, nil))
}

// @Summary Get template writing readiness
// @Description Says whether the caller can start a template writing chat on a template, and names the first thing that is missing when they cannot.
// @ID get-template-writing-readiness
// @Security CoderSessionToken
// @Tags Templates
// @Param template path string true "Template ID" format(uuid)
// @Produce json
// @Success 200 {object} codersdk.TemplateWritingReadiness
// @Router /api/v2/templates/{template}/template-writing [get]
func (api *API) templateWritingReadiness(rw http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	template := httpmw.TemplateParam(r)
	if !api.Authorize(r, policy.ActionUpdate, template) {
		httpapi.Forbidden(rw)
		return
	}

	notReady := func(reason codersdk.TemplateWritingNotReadyReason, canFix bool) {
		api.templateWritingMetrics.ReadinessAnswered(reason)
		httpapi.Write(ctx, rw, http.StatusOK, codersdk.TemplateWritingReadiness{
			Reason: reason,
			CanFix: canFix,
		})
	}
	if api.DeploymentValues.AI.Chat.TemplateWritingDisabled.Value() {
		notReady(codersdk.TemplateWritingDisabled, false)
		return
	}

	// The caller may not be allowed to list providers or models. The answer
	// only says whether any exist.
	systemCtx := dbauthz.AsSystemRestricted(ctx) //nolint:gocritic // Existence check only, nothing is returned.
	providers, err := api.Database.GetAIProviders(systemCtx, database.GetAIProvidersParams{})
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	if len(providers) == 0 {
		notReady(codersdk.TemplateWritingNoProvider, api.Authorize(r, policy.ActionCreate, rbac.ResourceAIProvider))
		return
	}
	models, err := api.Database.GetEnabledChatModelConfigsByOrganization(systemCtx, template.OrganizationID)
	if err != nil {
		httpapi.InternalServerError(rw, err)
		return
	}
	if len(models) == 0 {
		notReady(codersdk.TemplateWritingNoModel,
			api.Authorize(r, policy.ActionUpdate, rbac.ResourceChatModelConfig.InOrg(template.OrganizationID)))
		return
	}
	chatObject := rbac.ResourceChat.WithOwner(httpmw.APIKey(r).UserID.String()).InOrg(template.OrganizationID)
	if !api.Authorize(r, policy.ActionCreate, chatObject) {
		notReady(codersdk.TemplateWritingNoAgentsAccess, false)
		return
	}
	api.templateWritingMetrics.ReadinessAnswered("")
	httpapi.Write(ctx, rw, http.StatusOK, codersdk.TemplateWritingReadiness{Ready: true})
}
