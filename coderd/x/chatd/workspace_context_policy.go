package chatd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"slices"

	"golang.org/x/xerrors"
	"google.golang.org/protobuf/encoding/protojson"

	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/agentsdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
)

// WorkspaceContextApprovalError reports why workspace instructions or skills
// could not be used. Its messages contain only Coder's recovery guidance.
type WorkspaceContextApprovalError struct {
	message string
	kind    codersdk.ChatErrorKind
}

func (e *WorkspaceContextApprovalError) Error() string { return e.message }

// Kind returns the hook classification, or an empty kind for a local pin error.
func (e *WorkspaceContextApprovalError) Kind() codersdk.ChatErrorKind { return e.kind }

func (p *Server) workspaceContextResources(ctx context.Context, chat database.Chat, purpose agenthooks.WorkspaceContextPurpose) (database.Chat, []database.ChatContextResource, error) {
	if !p.workspaceContextApproval {
		resources, err := p.db.ListChatContextResourcesByChatID(ctx, chat.ID)
		if err != nil {
			return database.Chat{}, nil, xerrors.Errorf("list chat context resources: %w", err)
		}
		return chat, resources, nil
	}

	// A refresh or rebind may complete while the consumer is deciding. Retry
	// with a new capture once, then ask the user to retry if it is still moving.
	for range 2 {
		var current database.Chat
		var rows []database.ChatContextResource
		err := p.db.InTx(func(tx database.Store) error {
			var err error
			current, err = tx.GetChatByID(ctx, chat.ID)
			if err != nil {
				return err
			}
			if current.WorkspaceID != chat.WorkspaceID || !current.AgentID.Valid ||
				len(current.ContextAggregateHash) == 0 || current.ContextError != "" {
				return &WorkspaceContextApprovalError{message: "Workspace context approval requires a complete workspace snapshot. Check that the workspace agent is connected, refresh workspace context, then try again."}
			}
			rows, err = tx.ListChatContextResourcesByChatID(ctx, chat.ID)
			return err
		}, &database.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return database.Chat{}, nil, xerrors.Errorf("read workspace context for approval: %w", err)
		}

		manifest, err := workspaceContextManifest(rows)
		if err != nil {
			return database.Chat{}, nil, err
		}
		capacity := dispatch.CapacityClassGeneration
		if purpose == agenthooks.WorkspaceContextSkillInvocation {
			capacity = dispatch.CapacityClassAdmission
		}
		_, verdictErr := p.hooks.Trigger(ctx, chathooks.ChatFor(current, nil), chathooks.Message{
			WorkspaceContext: agenthooks.PreWorkspaceContextData{
				ManifestVersion: agenthooks.WorkspaceContextManifestVersion,
				OrganizationID:  current.OrganizationID,
				AgentID:         current.AgentID.UUID,
				Purpose:         purpose,
				Resources:       manifest,
			},
		}, agenthooks.EventPreWorkspaceContext, capacity)
		if err := ctx.Err(); err != nil {
			return database.Chat{}, nil, err
		}
		now, err := p.db.GetChatByID(ctx, chat.ID)
		if err != nil {
			return database.Chat{}, nil, xerrors.Errorf("recheck workspace binding after approval: %w", err)
		}
		if current.WorkspaceID != now.WorkspaceID || current.AgentID != now.AgentID ||
			current.BuildID != now.BuildID || current.ContextError != now.ContextError ||
			!bytes.Equal(current.ContextAggregateHash, now.ContextAggregateHash) {
			continue
		}
		if verdictErr != nil {
			if chathooks.WorkspaceContextDenied(verdictErr) {
				return database.Chat{}, nil, &WorkspaceContextApprovalError{
					message: "Workspace context approval was denied. Ask your administrator to review the pinned instructions and skills.",
					kind:    codersdk.ChatErrorKindHookDenied,
				}
			}
			return database.Chat{}, nil, &WorkspaceContextApprovalError{
				message: "Workspace context approval could not be checked. Ask your administrator to check the policy service, then try again.",
				kind:    codersdk.ChatErrorKindHookDispatchFailed,
			}
		}
		// Use the exact rows included in the request. The agent's aggregate
		// hash helps detect a concurrent refresh but never authorizes new rows.
		return current, rows, nil
	}
	return database.Chat{}, nil, &WorkspaceContextApprovalError{message: "Workspace context changed during approval. Refresh workspace context and try again."}
}

func workspaceContextManifest(rows []database.ChatContextResource) ([]agenthooks.WorkspaceContextResource, error) {
	manifest := make([]agenthooks.WorkspaceContextResource, 0, min(len(rows), agentsdk.MaxContextResources))
	invalid := &WorkspaceContextApprovalError{message: "Workspace context approval requires readable, supported instructions and skills. Check the pinned resource statuses, refresh workspace context, then try again."}
	var bodyBytes int
	for _, row := range rows {
		switch row.BodyKind {
		case database.WorkspaceAgentContextBodyKindMcpConfig,
			database.WorkspaceAgentContextBodyKindMcpServer,
			database.WorkspaceAgentContextBodyKindPlugin,
			database.WorkspaceAgentContextBodyKindAcpHarness,
			database.WorkspaceAgentContextBodyKindHook,
			database.WorkspaceAgentContextBodyKindSubagent,
			database.WorkspaceAgentContextBodyKindCommand:
			continue
		case database.WorkspaceAgentContextBodyKindInstructionFile, database.WorkspaceAgentContextBodyKindSkill:
		default:
			return nil, invalid
		}
		bodyBytes += len(row.Body)
		if len(manifest) >= agentsdk.MaxContextResources || bodyBytes > agentsdk.MaxContextAggregateBodyBytes ||
			len(row.Body) > agentsdk.MaxContextResourceBodyBytes || row.Source == "" ||
			len(row.Source) > agentsdk.MaxContextSourceBytes || len(row.PluginName) > agentsdk.MaxContextSourceBytes ||
			row.SizeBytes < 0 {
			return nil, invalid
		}
		record := agenthooks.WorkspaceContextResource{
			Kind:      string(row.BodyKind),
			Source:    row.Source,
			Plugin:    row.PluginName,
			Status:    string(row.Status),
			SizeBytes: row.SizeBytes,
		}
		switch row.Status {
		case database.WorkspaceAgentContextResourceStatusExcluded:
			manifest = append(manifest, record)
			continue
		case database.WorkspaceAgentContextResourceStatusOk:
		default:
			return nil, invalid
		}

		var content []byte
		switch row.BodyKind {
		case database.WorkspaceAgentContextBodyKindInstructionFile:
			var decoded agentproto.InstructionFileBody
			if err := protojson.Unmarshal(row.Body, &decoded); err != nil {
				return nil, invalid
			}
			content = decoded.GetContent()
		case database.WorkspaceAgentContextBodyKindSkill:
			var decoded agentproto.SkillMetaBody
			if err := protojson.Unmarshal(row.Body, &decoded); err != nil || decoded.GetName() == "" {
				return nil, invalid
			}
			content = decoded.GetMeta()
			if _, _, _, err := codersdk.ParseSkillFrontmatter(string(content)); err != nil {
				return nil, invalid
			}
			record.SkillNameSHA256 = workspaceContextSHA256([]byte(decoded.GetName()))
			record.SkillDescriptionSHA256 = workspaceContextSHA256([]byte(decoded.GetDescription()))
		}
		if int64(len(content)) != row.SizeBytes {
			return nil, invalid
		}
		record.ContentSHA256 = workspaceContextSHA256(content)
		manifest = append(manifest, record)
	}
	slices.SortFunc(manifest, func(a, b agenthooks.WorkspaceContextResource) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Source, b.Source))
	})
	return manifest, nil
}

func workspaceContextSHA256(content []byte) string {
	h := sha256.Sum256(content)
	return hex.EncodeToString(h[:])
}
