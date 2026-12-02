-- An AI Governance model's display name. An empty string means the model has
-- none, and the model identifier is shown instead.
ALTER TABLE ai_model_configs ADD COLUMN display_name TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN ai_model_configs.display_name IS 'Display name of the AI Governance model. Empty when the model has none.';

-- Audit entries for creating, updating and deleting AI Governance models.
ALTER TYPE resource_type ADD VALUE IF NOT EXISTS 'ai_model_config';

-- Supports looking up the Coder Agents configurations of one AI Governance
-- model, keyed by its organization, provider and model.
CREATE INDEX idx_chat_model_configs_organization_provider_model
    ON chat_model_configs (organization_id, ai_provider_id, model)
    WHERE deleted = FALSE;
