-- PostgreSQL does not support removing enum values, so 'ai_model' stays in
-- resource_type.

ALTER TABLE ai_models
    DROP CONSTRAINT ai_models_provider_id_fkey,
    ADD CONSTRAINT ai_model_configs_provider_id_fkey
    FOREIGN KEY (provider_id) REFERENCES ai_providers(id) ON DELETE CASCADE;

-- Dropping the column drops chat_model_configs_ai_model_fkey and
-- idx_chat_model_configs_ai_model_id with it. Models created for Coder Agents
-- configurations stay, as unpriced model configs.
ALTER TABLE chat_model_configs DROP COLUMN ai_model_id;

-- Each model takes back its latest organization price. A latest row with
-- every price NULL restores no price.
ALTER TABLE ai_models
    ADD COLUMN input_price       BIGINT CONSTRAINT ai_model_configs_input_price_check CHECK (input_price >= 0),
    ADD COLUMN output_price      BIGINT CONSTRAINT ai_model_configs_output_price_check CHECK (output_price >= 0),
    ADD COLUMN cache_read_price  BIGINT CONSTRAINT ai_model_configs_cache_read_price_check CHECK (cache_read_price >= 0),
    ADD COLUMN cache_write_price BIGINT CONSTRAINT ai_model_configs_cache_write_price_check CHECK (cache_write_price >= 0);

UPDATE ai_models m
SET input_price = latest.input_price,
    output_price = latest.output_price,
    cache_read_price = latest.cache_read_price,
    cache_write_price = latest.cache_write_price
FROM (
    SELECT DISTINCT ON (ai_model_id)
        ai_model_id, input_price, output_price, cache_read_price, cache_write_price
    FROM ai_model_org_prices
    ORDER BY ai_model_id, created_at DESC, id DESC
) latest
WHERE latest.ai_model_id = m.id;

DROP VIEW ai_model_latest_org_prices;
DROP TABLE ai_model_org_prices;

ALTER TABLE ai_models DROP CONSTRAINT ai_models_id_key_unique;
DROP INDEX ai_models_active_key;

ALTER TABLE ai_models ADD COLUMN deleted BOOLEAN NOT NULL DEFAULT FALSE;
COMMENT ON COLUMN ai_models.deleted IS 'Soft delete flag. Soft-deleted rows are kept for history and do not block a new live row for the same model.';
UPDATE ai_models SET deleted = TRUE WHERE state = 'retired';
ALTER TABLE ai_models DROP COLUMN state;

CREATE UNIQUE INDEX ai_model_configs_organization_provider_model_unique
    ON ai_models (organization_id, provider_id, model)
    WHERE deleted = FALSE;

ALTER TABLE ai_models DROP COLUMN display_name;

ALTER INDEX idx_ai_models_provider_id RENAME TO idx_ai_model_configs_provider_id;
ALTER TABLE ai_models RENAME CONSTRAINT ai_models_organization_id_fkey TO ai_model_configs_organization_id_fkey;
ALTER TABLE ai_models RENAME CONSTRAINT ai_models_model_check TO ai_model_configs_model_check;
ALTER TABLE ai_models RENAME CONSTRAINT ai_models_pkey TO ai_model_configs_pkey;
ALTER TABLE ai_models RENAME TO ai_model_configs;

COMMENT ON TABLE ai_model_configs IS 'AI Governance configuration for one model on one configured AI provider within one organization. The token prices override site-wide prices in ai_model_prices.';
