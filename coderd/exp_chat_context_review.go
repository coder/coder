package coderd

import (
	"errors"
	"net/http"

	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/codersdk"
)

// @Summary Review workspace context changes
// @Description Previews changes to workspace instructions and skills between the chat pin and the workspace agent's latest snapshot.
// @ID review-workspace-context-changes
// @Security CoderSessionToken
// @Tags Chats
// @Produce json
// @Param chat path string true "Chat ID" format(uuid)
// @Success 200 {object} codersdk.ChatContextReview
// @Router /api/v2/chats/{chat}/context/review [get]
func (api *API) getChatContextReview(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-store")
	if !api.authorizeChatContextReview(rw, r) {
		return
	}
	review, err := api.chatDaemon.ReviewChatContext(r.Context(), httpmw.ChatParam(r))
	if err != nil {
		writeChatContextReviewError(rw, r, err)
		return
	}
	httpapi.Write(r.Context(), rw, http.StatusOK, review)
}

// @Summary Apply reviewed workspace context changes
// @Description Refreshes the chat only if the comparison token still matches the pinned and candidate workspace instructions and skills.
// @ID apply-reviewed-workspace-context-changes
// @Security CoderSessionToken
// @Tags Chats
// @Accept json
// @Param chat path string true "Chat ID" format(uuid)
// @Param request body codersdk.ApplyChatContextReviewRequest true "Comparison token"
// @Success 204
// @Failure 409 {object} codersdk.Response
// @Router /api/v2/chats/{chat}/context/review [put]
func (api *API) putChatContextReview(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-store")
	if !api.authorizeChatContextReview(rw, r) {
		return
	}

	ctx := r.Context()
	var req codersdk.ApplyChatContextReviewRequest
	if !httpapi.ReadLimit(ctx, rw, r, 4096, &req) {
		return
	}
	if err := api.chatDaemon.ApplyChatContextReview(ctx, httpmw.ChatParam(r), req.Token); err != nil {
		writeChatContextReviewError(rw, r, err)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

//nolint:revive // HTTP helper writes to ResponseWriter.
func (api *API) authorizeChatContextReview(rw http.ResponseWriter, r *http.Request) bool {
	chat := httpmw.ChatParam(r)
	if chat.OwnerID != httpmw.APIKey(r).UserID ||
		!api.Authorize(r, policy.ActionRead, chat.RBACObject()) ||
		!api.Authorize(r, policy.ActionUpdate, chat.RBACObject()) {
		httpapi.ResourceNotFound(rw)
		return false
	}
	workspace, ok := api.authorizeChatWorkspaceExecWithStatus(rw, r, chat,
		http.StatusNotFound, httpapi.ResourceNotFoundResponse.Message,
		http.StatusNotFound, httpapi.ResourceNotFoundResponse.Message,
	)
	if !ok {
		return false
	}
	if workspace.Deleted || workspace.OrganizationID != chat.OrganizationID {
		httpapi.ResourceNotFound(rw)
		return false
	}
	return api.requireChatDaemon(r.Context(), rw)
}

func writeChatContextReviewError(rw http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	switch {
	case httpapi.Is404Error(err):
		httpapi.ResourceNotFound(rw)
	case errors.Is(err, chatd.ErrChatContextReviewChanged):
		httpapi.Write(ctx, rw, http.StatusConflict, codersdk.Response{
			Message: "Chat context changed or is unavailable. Review it again before applying.",
		})
	default:
		httpapi.Write(ctx, rw, http.StatusInternalServerError, codersdk.Response{
			Message: "Unable to review chat context.",
		})
	}
}
