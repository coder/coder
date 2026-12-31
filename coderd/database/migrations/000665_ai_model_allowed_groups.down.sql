DROP TABLE IF EXISTS ai_model_allowed_groups;
ALTER TABLE groups DROP CONSTRAINT IF EXISTS groups_id_organization_id_key;
ALTER TABLE ai_models DROP CONSTRAINT IF EXISTS ai_models_id_organization_id_key;
