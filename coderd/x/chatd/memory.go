package chatd

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
)

// resolveProjectMemory returns the durable-memory store and project name for
// a chat. Only root chats inside a project have memory; chats outside a
// project, subagents, chats whose owner cannot use the project, and transient
// lookup failures all report ok=false.
func (p *Server) resolveProjectMemory(ctx context.Context, chat database.Chat) (store chattool.MemoryStore, projectName string, ok bool) {
	if chat.ParentChatID.Valid || !chat.ProjectID.Valid {
		return nil, "", false
	}
	project, ok := p.usableChatProject(ctx, p.logger.With(slog.F("chat_id", chat.ID), slog.F("owner_id", chat.OwnerID)), chat.ProjectID.UUID, chat)
	if !ok {
		return nil, "", false
	}
	return chattool.NewProjectMemoryStore(p.db, chat.ProjectID.UUID, chat.OrganizationID, chat.OwnerID, p.memoryAuditor(chat)), project.Name, true
}

// memoryAuditor records memory changes made by a chat's tools.
func (p *Server) memoryAuditor(chat database.Chat) chattool.MemoryAuditFunc {
	return toolAuditor[database.ChatProjectMemory](p, chat)
}

// toolAuditor records changes made by a chat's tools. There is no HTTP
// request, so entries are attributed to the chat owner and name the chat
// that made it.
func toolAuditor[T audit.Auditable](p *Server, chat database.Chat) func(ctx context.Context, action database.AuditAction, oldValue, newValue T) {
	return func(ctx context.Context, action database.AuditAction, oldValue, newValue T) {
		if p.chatWorker == nil || p.chatWorker.opts.Auditor == nil {
			return
		}
		auditor := p.chatWorker.opts.Auditor.Load()
		if auditor == nil {
			return
		}
		// Marshaling a map of strings cannot fail.
		raw, _ := json.Marshal(map[string]string{"chat_id": chat.ID.String()})
		status := http.StatusOK
		switch action {
		case database.AuditActionCreate:
			status = http.StatusCreated
		case database.AuditActionDelete:
			status = http.StatusNoContent
		}
		audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[T]{
			Audit:            *auditor,
			Log:              p.logger.With(slog.F("chat_id", chat.ID)),
			UserID:           chat.OwnerID,
			OrganizationID:   chat.OrganizationID,
			Action:           action,
			Old:              oldValue,
			New:              newValue,
			Status:           status,
			AdditionalFields: raw,
		})
	}
}

// memoryIndexMessage returns the model-only message that brings the chat's
// view of the project memory index up to date, or ok=false when none is
// due. The index lives in conversation history rather than in a tool
// description or the system prompt, because providers cache the request as
// one prefix of tools, system prompt, then messages: a changing index there
// would rewrite the whole cache for every chat in the project on each memory
// write. Appended messages leave the cached prefix intact.
//
// A full snapshot is sent when the prompt has none, which covers a chat's
// first turn and compaction, which drops the earlier snapshot. Changes since
// the model last saw the index go out only at turn start, so other chats'
// writes reach the model on its next turn and never mid-turn. Nothing is sent
// while the latest assistant step has tool calls without results, which must
// follow it directly.
//
// A root chat outside a project has an empty index, so a chat that left its
// project, or whose project was deleted, has the memories it saw removed at
// its next turn start. That removal is all that can be due for such a chat,
// so it reads the prompt only at a turn start, which history (the chat's
// user-visible messages) shows without a query.
func (p *Server) memoryIndexMessage(ctx context.Context, chat database.Chat, history []database.ChatMessage) (chatstate.Message, bool, error) {
	return p.memoryIndexMessageWithPromptRows(ctx, chat, history, nil)
}

// memoryIndexMessageWithPromptRows builds the model-only memory index message.
// When promptRows is non-nil it reuses the caller's prompt projection; a nil
// slice triggers a fresh DB read.
func (p *Server) memoryIndexMessageWithPromptRows(
	ctx context.Context,
	chat database.Chat,
	history []database.ChatMessage,
	promptRows []database.ChatMessage,
) (chatstate.Message, bool, error) {
	if chat.ParentChatID.Valid {
		return chatstate.Message{}, false, nil
	}
	var store chattool.MemoryStore
	if chat.ProjectID.Valid {
		var ok bool
		store, _, ok = p.resolveProjectMemory(ctx, chat)
		if !ok {
			return chatstate.Message{}, false, nil
		}
	} else if currentTurnStepCount(history) > 0 {
		return chatstate.Message{}, false, nil
	}
	if promptRows == nil {
		// Prompt rows include the model-only rows this sends, and exclude rows
		// compaction has replaced.
		var err error
		promptRows, err = p.db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		if err != nil {
			return chatstate.Message{}, false, xerrors.Errorf("load prompt messages: %w", err)
		}
	}
	turnStart := currentTurnStepCount(promptRows) == 0
	if !turnStart {
		if lastActiveMessageRole(promptRows) == database.ChatMessageRoleAssistant {
			return chatstate.Message{}, false, nil
		}
		// A step can commit some tool results while others, such as
		// client-executed dynamic tools, are still pending. Providers reject a
		// message between a tool call and its result, so wait until every call
		// is resolved.
		localCalls, dynamicCalls, _, err := unresolvedToolCallsFromHistory(promptRows, dynamicToolNamesFromChat(chat))
		if err != nil {
			return chatstate.Message{}, false, xerrors.Errorf("find unresolved tool calls: %w", err)
		}
		if len(localCalls) > 0 || len(dynamicCalls) > 0 {
			return chatstate.Message{}, false, nil
		}
	}
	messages := promptRows
	snapshotOnly := !turnStart
	var current []chattool.MemoryIndexEntry
	if store != nil {
		var err error
		current, err = store.List(ctx)
		if err != nil {
			return chatstate.Message{}, false, xerrors.Errorf("list project memories: %w", err)
		}
	}
	seen, hasSnapshot := chattool.ReplayMemoryIndex(memoryIndexTexts(messages))
	var text string
	switch {
	case !hasSnapshot && len(current) == 0:
		return chatstate.Message{}, false, nil
	case !hasSnapshot:
		text = chattool.FormatMemoryIndexSnapshot(current)
	case snapshotOnly:
		return chatstate.Message{}, false, nil
	default:
		changed, removed := chattool.DiffMemoryIndex(seen, current)
		if len(changed) == 0 && len(removed) == 0 {
			return chatstate.Message{}, false, nil
		}
		text = chattool.FormatMemoryIndexUpdate(changed, removed)
	}
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	if err != nil {
		return chatstate.Message{}, false, xerrors.Errorf("marshal memory index: %w", err)
	}
	return chatstate.Message{
		Role:           database.ChatMessageRoleUser,
		Content:        content,
		Visibility:     database.ChatMessageVisibilityModel,
		ModelConfigID:  uuid.NullUUID{UUID: chat.LastModelConfigID, Valid: chat.LastModelConfigID != uuid.Nil},
		ContentVersion: chatprompt.CurrentContentVersion,
	}, true, nil
}

// memoryIndexTexts returns the text of active model-only user rows. Users
// cannot author model-only rows, so index text cannot be forged from chat
// input.
func memoryIndexTexts(messages []database.ChatMessage) []string {
	var texts []string
	for _, msg := range messages {
		if msg.Deleted || msg.Compressed || msg.Role != database.ChatMessageRoleUser || msg.Visibility != database.ChatMessageVisibilityModel {
			continue
		}
		parts, err := chatprompt.ParseContent(msg)
		if err != nil {
			continue
		}
		for _, part := range parts {
			if part.Type == codersdk.ChatMessagePartTypeText {
				texts = append(texts, part.Text)
			}
		}
	}
	return texts
}

func lastActiveMessageRole(messages []database.ChatMessage) database.ChatMessageRole {
	for i := len(messages) - 1; i >= 0; i-- {
		if !messages[i].Deleted && !messages[i].Compressed {
			return messages[i].Role
		}
	}
	return ""
}
