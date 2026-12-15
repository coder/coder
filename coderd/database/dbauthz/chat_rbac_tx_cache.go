package dbauthz

import (
	"sync"

	"github.com/google/uuid"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac"
)

// chatTxCache holds chat RBAC objects for one transaction. Only chats whose
// row cannot disappear before the transaction ends are remembered, so
// skipping GetChatByID cannot hide a concurrent delete.
type chatTxCache struct {
	mu    sync.Mutex
	chats map[uuid.UUID]rbac.Object
}

func newChatTxCache() *chatTxCache {
	return &chatTxCache{chats: make(map[uuid.UUID]rbac.Object)}
}

// remember stores the chat's identity without ACLs, since sharing can
// change while the row is locked.
func (c *chatTxCache) remember(chat database.Chat) {
	if c == nil || chat.ID == uuid.Nil || chat.OwnerID == uuid.Nil || chat.OrganizationID == uuid.Nil {
		return
	}
	obj := database.Chat{
		ID:             chat.ID,
		OwnerID:        chat.OwnerID,
		OrganizationID: chat.OrganizationID,
	}.RBACObject()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.chats[chat.ID] = obj
}

func (c *chatTxCache) lookup(id uuid.UUID) (rbac.Object, bool) {
	if c == nil {
		return rbac.Object{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	obj, ok := c.chats[id]
	return obj, ok
}
