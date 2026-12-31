// Package agenthooks defines the experimental wire protocol for Coder agent
// lifecycle hooks. The protocol, including SchemaVersion 1, has no
// backward-compatibility guarantee.
//
// Coder persists no hook dispatch state, so delivery is best-effort and may
// duplicate. A failed dispatch is never queued for redelivery; hooks are fail
// closed, so the operation that raised the event fails instead. Consumers must
// therefore tolerate duplicates without assuming every event arrives.
//
// A retried HTTP attempt reuses its Meta.DispatchID, so consumers deduplicate
// transport retries by that ID. A repeated logical event gets a new ID, so
// keep side effects keyed on the event's own identifiers, such as tool_use_id,
// or make them safe to repeat.
package agenthooks

import (
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"
)

// SchemaVersion is the current lifecycle hook request schema version.
const SchemaVersion = 1

// EventType names a lifecycle event carried by a hook request.
type EventType string

const (
	EventSessionStart        EventType = "session_start"
	EventUserPromptSubmit    EventType = "user_prompt_submit"
	EventPreToolUse          EventType = "pre_tool_use"
	EventPreWorkspaceContext EventType = "pre_workspace_context"
	EventPostToolUse         EventType = "post_tool_use"
	EventPreCompact          EventType = "pre_compact"
	EventPostCompact         EventType = "post_compact"
	EventStop                EventType = "stop"
)

// Request is the body coderd posts to the configured lifecycle hook URL.
type Request struct {
	Type EventType       `json:"type"`
	Meta Meta            `json:"meta"`
	Data json.RawMessage `json:"data"`
}

// Meta identifies a hook dispatch and its chat.
type Meta struct {
	DispatchID    uuid.UUID `json:"dispatch_id"`
	SchemaVersion int       `json:"schema_version"`
	ChatRef
}

// ChatRef identifies the chat a lifecycle hook event refers to.
type ChatRef struct {
	ChatID       uuid.UUID  `json:"chat_id"`
	OwnerID      uuid.UUID  `json:"owner_id"`
	WorkspaceID  *uuid.UUID `json:"workspace_id,omitempty"`
	TurnID       *uuid.UUID `json:"turn_id,omitempty"`
	ParentChatID *uuid.UUID `json:"parent_chat_id,omitempty"`
	// Identifies the user-facing root of the chat tree.
	RootChatID *uuid.UUID `json:"root_chat_id,omitempty"`
}

// SessionStartData reports why a chat session started. Source is
// "startup", "resume", or "clear".
type SessionStartData struct {
	Source string `json:"source"`
}

// UserPromptSubmitData includes concatenated text and persisted parts.
// Inspect Parts when structure matters.
type UserPromptSubmitData struct {
	Prompt string          `json:"prompt"`
	Parts  json.RawMessage `json:"parts,omitempty"`
}

// PreToolUseData describes a tool call before execution.
type PreToolUseData struct {
	ToolUseID string          `json:"tool_use_id"`
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
}

// WorkspaceContextPurpose identifies the operation consuming a workspace pin.
type WorkspaceContextPurpose string

const (
	WorkspaceContextGeneration      WorkspaceContextPurpose = "generation"
	WorkspaceContextSkillInvocation WorkspaceContextPurpose = "skill_invocation"
)

// WorkspaceContextManifestVersion identifies the Markdown inventory format.
const WorkspaceContextManifestVersion = 1

// PreWorkspaceContextData describes the pinned Markdown before chatd consumes it.
type PreWorkspaceContextData struct {
	OrganizationID  uuid.UUID                  `json:"organization_id"`
	AgentID         uuid.UUID                  `json:"agent_id"`
	Purpose         WorkspaceContextPurpose    `json:"purpose"`
	ManifestVersion int                        `json:"manifest_version"`
	Resources       []WorkspaceContextResource `json:"resources"`
}

// WorkspaceContextResource describes one instruction or skill, with digests
// computed by coderd. An excluded resource has no content digest. Skill
// metadata digests bind the independently supplied values used by chatd.
type WorkspaceContextResource struct {
	Kind                   string `json:"kind"`
	Source                 string `json:"source"`
	Plugin                 string `json:"plugin"`
	Status                 string `json:"status"`
	SizeBytes              int64  `json:"size_bytes"`
	ContentSHA256          string `json:"content_sha256,omitempty"`
	SkillNameSHA256        string `json:"skill_name_sha256,omitempty"`
	SkillDescriptionSHA256 string `json:"skill_description_sha256,omitempty"`
}

// PostToolUseData describes a completed tool call, carrying either
// ToolResponse or ToolError.
type PostToolUseData struct {
	ToolUseID    string          `json:"tool_use_id"`
	ToolName     string          `json:"tool_name"`
	ToolResponse json.RawMessage `json:"tool_response,omitempty"`
	ToolError    string          `json:"tool_error,omitempty"`
}

// PreCompactData is empty; Meta identifies the chat being compacted.
type PreCompactData struct{}

// PostCompactData is empty; Meta identifies the compacted chat.
type PostCompactData struct{}

// StopData is empty; Meta identifies the chat that stopped.
type StopData struct{}

// Response carries a consumer's decision and optional injected content.
// Permission is honored for user_prompt_submit, pre_tool_use and pre_workspace_context.
// pre_workspace_context requires an explicit decision and forbids overrides
// and injected content.
// user_prompt_submit folds injected content into the submitted message.
// A denied pre_tool_use yields a synthetic tool result carrying only the
// policy text and any Reason; ModelContext persists separately as
// model-only transcript content that never reaches clients.
type Response struct {
	Permission   *Permission `json:"permission,omitempty"`
	ModelContext string      `json:"model_context,omitempty"`
	UserMessage  string      `json:"user_message,omitempty"`
}

// Permission controls whether mutable hook input may proceed.
type Permission struct {
	Decision      PermissionDecision `json:"decision"`
	Reason        string             `json:"reason,omitempty"`
	InputOverride json.RawMessage    `json:"input_override,omitempty"`
}

// PermissionDecision is a consumer's verdict on mutable hook input.
type PermissionDecision string

const (
	PermissionAllow PermissionDecision = "allow"
	PermissionDeny  PermissionDecision = "deny"
)

// Claims describes the JWT minted by coderd for a lifecycle hook dispatch.
type Claims struct {
	Issuer     string    `json:"iss"`
	Subject    string    `json:"sub"`
	Audience   string    `json:"aud"`
	IssuedAt   int64     `json:"iat"`
	NotBefore  int64     `json:"nbf"`
	Expires    int64     `json:"exp"`
	JTI        uuid.UUID `json:"jti"`
	Type       EventType `json:"type"`
	BodySHA256 string    `json:"body_sha256"`
}

// ChatID returns the chat ID encoded in the "coder:chat:<id>" subject.
func (c Claims) ChatID() (uuid.UUID, error) {
	value, ok := strings.CutPrefix(c.Subject, "coder:chat:")
	if !ok {
		return uuid.Nil, xerrors.Errorf("invalid subject %q", c.Subject)
	}
	chatID, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil, xerrors.Errorf("parse chat ID: %w", err)
	}
	return chatID, nil
}
