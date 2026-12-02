DROP INDEX IF EXISTS idx_chat_model_configs_organization_provider_model;

-- PostgreSQL does not support removing enum values, so 'ai_model_config'
-- stays in resource_type.

ALTER TABLE ai_model_configs DROP COLUMN IF EXISTS display_name;
