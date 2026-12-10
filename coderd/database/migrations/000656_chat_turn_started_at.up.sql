-- A query on chats_expanded locks the view before chats, so dropping the
-- view first takes the locks in that order too. The view is recreated at
-- the end.
DROP VIEW chats_expanded;

-- When the chat's current round of work started: set on insert and when
-- the chat goes from an idle status to an active one. Chat lists sort by
-- it, so a chat moves up only when it starts a new turn.
ALTER TABLE chats ADD COLUMN turn_started_at timestamp with time zone;

-- The newest user message is the closest record of when the last turn
-- started. Chats without one keep their creation time.
UPDATE chats
SET turn_started_at = COALESCE(
    (
        SELECT MAX(cm.created_at)
        FROM chat_messages cm
        WHERE cm.chat_id = chats.id
            AND cm.role = 'user'
            AND cm.deleted = false
    ),
    chats.created_at
);

ALTER TABLE chats
    ALTER COLUMN turn_started_at SET DEFAULT now(),
    ALTER COLUMN turn_started_at SET NOT NULL;

COMMENT ON COLUMN chats.turn_started_at IS 'When the current turn started: set on insert and when the status goes from waiting, error or paused to running, interrupting or requires_action. Chat lists sort by it.';

-- Serves GetChats: one owner's root chats in sidebar order.
CREATE INDEX idx_chats_owner_root_turn_order ON chats (
    owner_id,
    archived,
    (CASE WHEN pin_order > 0 THEN 1 ELSE 0 END) DESC,
    (-pin_order) DESC,
    turn_started_at DESC,
    id DESC
) WHERE parent_chat_id IS NULL;

-- Recreate chats_expanded, dropped at the top, with turn_started_at.
CREATE VIEW chats_expanded AS
 SELECT c.id,
    c.owner_id,
    c.workspace_id,
    c.title,
    c.status,
    c.worker_id,
    c.started_at,
    c.heartbeat_at,
    c.created_at,
    c.updated_at,
    c.parent_chat_id,
    c.root_chat_id,
    c.last_model_config_id,
    c.last_reasoning_effort,
    c.archived,
    c.last_error,
    c.mode,
    c.mcp_server_ids,
    c.labels,
    c.build_id,
    c.agent_id,
    c.pin_order,
    c.last_read_message_id,
    c.dynamic_tools,
    c.organization_id,
    c.project_id,
    c.plan_mode,
    c.client_type,
    c.last_turn_summary,
    c.summary,
    c.summary_generated_at,
    c.snapshot_version,
    c.history_version,
    c.queue_version,
    c.generation_attempt,
    c.retry_state,
    c.retry_state_version,
    c.runner_id,
    c.requires_action_deadline_at,
    COALESCE(root.user_acl, c.user_acl) AS user_acl,
    COALESCE(root.group_acl, c.group_acl) AS group_acl,
    owner.username AS owner_username,
    owner.name AS owner_name,
    c.context_aggregate_hash,
    c.context_dirty_since,
    c.context_dirty_resources,
    c.context_error,
    c.compaction_requested_at,
    c.title_source,
    c.title_updated_at,
    c.automation_id,
    c.turn_started_at
   FROM ((chats c
     LEFT JOIN chats root ON ((root.id = COALESCE(c.root_chat_id, c.parent_chat_id))))
     JOIN visible_users owner ON ((owner.id = c.owner_id)));
