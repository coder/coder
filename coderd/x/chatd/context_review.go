package chatd

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/agentsdk"
)

// ErrChatContextReviewChanged means the caller must obtain a fresh review.
var ErrChatContextReviewChanged = xerrors.New("chat context review changed")

// ReviewChatContext reads the pinned and candidate workspace text in one
// snapshot. expected is the binding already authorized by the caller.
func (p *Server) ReviewChatContext(ctx context.Context, expected database.Chat) (codersdk.ChatContextReview, error) {
	var review codersdk.ChatContextReview
	err := p.db.InTx(func(tx database.Store) error {
		var err error
		review, err = readChatContextReview(ctx, tx, expected)
		return err
	}, &database.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return codersdk.ChatContextReview{}, err
	}
	return review, nil
}

// ApplyChatContextReview re-pins the authorized chat only if the comparison
// still matches. Every retry recomputes the comparison inside the transaction
// used by the repin.
func (p *Server) ApplyChatContextReview(ctx context.Context, expected database.Chat, token string) error {
	var updated database.Chat
	err := database.ReadModifyUpdate(p.db, func(tx database.Store) error {
		review, err := readChatContextReview(ctx, tx, expected)
		if err != nil {
			return err
		}
		if review.Token == "" || review.Token != token {
			return ErrChatContextReviewChanged
		}

		//nolint:gocritic // Chatd owns snapshot writes after the user-authorized review matches.
		daemonCtx := dbauthz.AsChatd(ctx)

		// Rewriting the unchanged snapshot serializes this transaction with
		// a concurrent push, even if its dirty-marking query would skip this
		// already-dirty chat. A push based on an older snapshot must retry.
		snapshot, err := tx.GetLatestWorkspaceAgentContextSnapshot(daemonCtx, expected.AgentID.UUID)
		if err != nil {
			return xerrors.Errorf("read workspace context for reviewed refresh: %w", err)
		}
		if _, err := tx.UpsertWorkspaceAgentContextSnapshot(daemonCtx, database.UpsertWorkspaceAgentContextSnapshotParams{
			WorkspaceAgentID: snapshot.WorkspaceAgentID,
			Version:          snapshot.Version,
			AggregateHash:    snapshot.AggregateHash,
			SnapshotError:    snapshot.SnapshotError,
			ReceivedAt:       snapshot.ReceivedAt,
		}); err != nil {
			return xerrors.Errorf("lock workspace context for reviewed refresh: %w", err)
		}

		if err := repinChatContext(daemonCtx, tx, expected.ID, expected.AgentID); err != nil {
			return err
		}
		updated, err = tx.GetChatByID(ctx, expected.ID)
		return err
	})
	if err != nil {
		return err
	}
	p.publishChatPubsubEvents([]database.Chat{updated}, codersdk.ChatWatchEventKindContextDirty)
	return nil
}

func readChatContextReview(ctx context.Context, tx database.Store, expected database.Chat) (codersdk.ChatContextReview, error) {
	current, err := tx.GetChatByID(ctx, expected.ID)
	if err != nil {
		return codersdk.ChatContextReview{}, xerrors.Errorf("read chat for context review: %w", err)
	}
	if current.OrganizationID != expected.OrganizationID || current.OwnerID != expected.OwnerID ||
		current.WorkspaceID != expected.WorkspaceID || current.AgentID != expected.AgentID {
		return codersdk.ChatContextReview{}, ErrChatContextReviewChanged
	}
	review := codersdk.ChatContextReview{Changes: []codersdk.ChatContextReviewChange{}}
	if !current.WorkspaceID.Valid || !current.AgentID.Valid {
		review.UnavailableReason = "The chat has no bound workspace agent."
		return review, nil
	}
	workspace, err := tx.GetWorkspaceByAgentID(ctx, current.AgentID.UUID)
	if err != nil {
		return codersdk.ChatContextReview{}, xerrors.Errorf("read agent workspace for context review: %w", err)
	}
	if workspace.ID != current.WorkspaceID.UUID || workspace.OrganizationID != current.OrganizationID || workspace.Deleted {
		return codersdk.ChatContextReview{}, sql.ErrNoRows
	}
	_, snapshotError, present, err := latestAgentSnapshot(ctx, tx, current.AgentID.UUID)
	if err != nil {
		return codersdk.ChatContextReview{}, err
	}
	if !present {
		review.UnavailableReason = "The workspace agent has not reported a context snapshot."
		return review, nil
	}

	pinned, err := tx.ListChatContextResourcesByChatID(ctx, current.ID)
	if err != nil {
		return codersdk.ChatContextReview{}, xerrors.Errorf("read pinned context for review: %w", err)
	}
	latest, err := tx.ListWorkspaceAgentContextResources(ctx, current.AgentID.UUID)
	if err != nil {
		return codersdk.ChatContextReview{}, xerrors.Errorf("read agent context for review: %w", err)
	}

	// Normalize the database row types to use the same decoding and limits
	// for each side.
	candidate := make([]database.ChatContextResource, 0, len(latest))
	for _, r := range latest {
		candidate = append(candidate, database.ChatContextResource{
			Source: r.Source, SourcePath: r.SourcePath, PluginName: r.PluginName,
			BodyKind: r.BodyKind, Body: r.Body, Status: r.Status, SizeBytes: r.SizeBytes,
		})
	}
	before, beforeComplete := reviewResources(pinned)
	after, afterComplete := reviewResources(candidate)
	if !beforeComplete || !afterComplete || snapshotError != "" {
		review.UnavailableReason = "The workspace context is incomplete or exceeds review limits."
	}

	if before == nil || after == nil {
		return review, nil
	}
	sources := make(map[string]struct{}, len(before)+len(after))
	for source := range before {
		sources[source] = struct{}{}
	}
	for source := range after {
		sources[source] = struct{}{}
	}
	for _, source := range slices.Sorted(maps.Keys(sources)) {
		if !reflect.DeepEqual(before[source], after[source]) {
			review.Changes = append(review.Changes, codersdk.ChatContextReviewChange{
				Before: before[source],
				After:  after[source],
			})
		}
	}
	if review.UnavailableReason == "" {
		review.Token = chatContextReviewToken(current, before, after)
	}
	return review, nil
}

func reviewResources(rows []database.ChatContextResource) (map[string]*codersdk.ChatContextReviewResource, bool) {
	resources := make(map[string]*codersdk.ChatContextReviewResource)
	total := 0
	complete := true
	for _, row := range rows {
		if row.BodyKind != database.WorkspaceAgentContextBodyKindInstructionFile &&
			row.BodyKind != database.WorkspaceAgentContextBodyKindSkill {
			continue
		}
		total += len(row.Body)
		if len(resources) >= agentsdk.MaxContextResources ||
			total > agentsdk.MaxContextAggregateBodyBytes ||
			len(row.Body) > agentsdk.MaxContextResourceBodyBytes ||
			len(row.Source) > agentsdk.MaxContextSourceBytes ||
			len(row.SourcePath) > agentsdk.MaxContextSourceBytes ||
			len(row.PluginName) > agentsdk.MaxContextSourceBytes {
			return nil, false
		}
		kind, _ := contextResourceKind(row.BodyKind)
		resource := &codersdk.ChatContextReviewResource{
			Source: row.Source, SourcePath: row.SourcePath, PluginName: row.PluginName,
			Kind: kind, Status: codersdk.ChatContextResourceStatus(row.Status), SizeBytes: row.SizeBytes,
		}
		resources[row.Source] = resource
		if row.Status != database.WorkspaceAgentContextResourceStatusOk {
			complete = false
			continue
		}

		switch row.BodyKind {
		case database.WorkspaceAgentContextBodyKindInstructionFile:
			body, ok := decodeInstructionFileBody(row.Body)
			if ok {
				resource.Content = body.GetContent()
			} else {
				complete = false
			}
		case database.WorkspaceAgentContextBodyKindSkill:
			body, ok := decodeSkillMetaBody(row.Body)
			if ok && body.GetName() != "" && len(body.GetMeta()) > 0 {
				resource.Content = body.GetMeta()
				resource.SkillName = body.GetName()
				resource.SkillDescription = body.GetDescription()
			} else {
				complete = false
			}
		}
		complete = complete && row.Source != "" && int64(len(resource.Content)) == row.SizeBytes
	}
	return resources, complete
}

func chatContextReviewToken(chat database.Chat, before, after map[string]*codersdk.ChatContextReviewResource) string {
	digest := sha256.New()
	frameBytes := func(value []byte) {
		var prefix [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(prefix[:], uint64(len(value)))
		_, _ = digest.Write(prefix[:n])
		_, _ = digest.Write(value)
	}
	const version = "v1"
	for _, header := range []string{version, chat.ID.String(), chat.OrganizationID.String(), chat.WorkspaceID.UUID.String(), chat.AgentID.UUID.String()} {
		frameBytes([]byte(header))
	}
	for _, side := range []map[string]*codersdk.ChatContextReviewResource{before, after} {
		frameBytes([]byte(strconv.Itoa(len(side))))
		for _, source := range slices.Sorted(maps.Keys(side)) {
			r := side[source]
			for _, field := range []string{
				r.Source, r.SourcePath, r.PluginName, string(r.Kind),
				string(r.Status), strconv.FormatInt(r.SizeBytes, 10), r.SkillName, r.SkillDescription,
			} {
				frameBytes([]byte(field))
			}
			frameBytes(r.Content)
		}
	}
	return version + ":" + hex.EncodeToString(digest.Sum(nil))
}
