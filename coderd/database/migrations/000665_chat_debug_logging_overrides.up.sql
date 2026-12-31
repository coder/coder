CREATE TABLE chat_debug_logging_overrides (
	chat_id uuid PRIMARY KEY REFERENCES chats (id) ON DELETE CASCADE
);

COMMENT ON TABLE chat_debug_logging_overrides IS 'Chats an administrator turned full debug logging on for. A row turns debug logging on for that chat, regardless of the runtime admin gate and the owner''s own setting.';
