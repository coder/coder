package dbauthz

import (
	"context"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac"
)

// CacheableChatRBAC returns the chat's RBAC object without ACLs. ID,
// owner, and organization never change for a chat, so the object is safe
// to cache; ACLs are left out because sharing changes at runtime.
func CacheableChatRBAC(chat database.Chat) rbac.Object {
	return database.Chat{
		ID:             chat.ID,
		OwnerID:        chat.OwnerID,
		OrganizationID: chat.OrganizationID,
	}.RBACObject()
}

func isChatRBACObjectValid(rbacObj rbac.Object) bool {
	return rbacObj.ID != "" && rbacObj.ID != uuid.Nil.String() &&
		rbacObj.Owner != "" && rbacObj.Owner != uuid.Nil.String() &&
		rbacObj.OrgID != "" && rbacObj.OrgID != uuid.Nil.String()
}

type chatRBACContextKey struct{}

// WithChatRBAC attaches a chat RBAC object to the context so chat-scoped
// dbauthz methods can authorize without reading the chat. The object must
// carry the chat ID, owner, and organization, and must not carry ACLs.
func WithChatRBAC(ctx context.Context, rbacObj rbac.Object) (context.Context, error) {
	if rbacObj.Type != rbac.ResourceChat.Type {
		return ctx, xerrors.New("RBAC object must be of type Chat")
	}
	if !isChatRBACObjectValid(rbacObj) {
		return ctx, xerrors.Errorf("cannot attach incomplete chat RBAC object to context: %+v", rbacObj)
	}
	if len(rbacObj.ACLGroupList) != 0 || len(rbacObj.ACLUserList) != 0 {
		return ctx, xerrors.New("chat RBAC object must not carry ACLs: they change at runtime and must not be cached")
	}
	return context.WithValue(ctx, chatRBACContextKey{}, rbacObj), nil
}

// ChatRBACFromContext returns the chat RBAC object cached on the context,
// if any.
func ChatRBACFromContext(ctx context.Context) (rbac.Object, bool) {
	obj, ok := ctx.Value(chatRBACContextKey{}).(rbac.Object)
	return obj, ok
}
