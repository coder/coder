package chatd_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd"
)

func TestCreateChat_ComputerUseChildPersistsLineage(t *testing.T) {
	t.Parallel()

	env := newChatEnv(t, withPassiveServer())

	parent := env.createChat("hello", func(o *chatd.CreateOptions) {
		o.Title = "parent"
	})

	prompt := "Use the desktop to open Firefox"
	parentID := uuid.NullUUID{UUID: parent.ID, Valid: true}
	child := env.createChat(prompt, func(o *chatd.CreateOptions) {
		o.OwnerID = parent.OwnerID
		o.ParentChatID = parentID
		o.RootChatID = parentID
		o.Title = "computer-use"
		o.ChatMode = database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true}
		o.SystemPrompt = "Computer use instructions\n\n" + prompt
	})

	got := env.getChat(child.ID)
	for name, c := range map[string]database.Chat{"returned": child, "fetched": got} {
		require.True(t, c.ParentChatID.Valid, name)
		assert.Equal(t, parent.ID, c.ParentChatID.UUID, name)
		require.True(t, c.RootChatID.Valid, name)
		assert.Equal(t, parent.ID, c.RootChatID.UUID, name)
		require.True(t, c.Mode.Valid, name)
		assert.Equal(t, database.ChatModeComputerUse, c.Mode.ChatMode, name)
	}

	messages := env.promptMessages(child.ID)
	// The system message raw content is a JSON-encoded string.
	var foundPrompt bool
	for _, msg := range messages {
		if msg.Role == database.ChatMessageRoleSystem && msg.Content.Valid &&
			strings.Contains(string(msg.Content.RawMessage), prompt) {
			foundPrompt = true
			break
		}
	}
	assert.True(t, foundPrompt, "a system message should contain the user prompt")
}
