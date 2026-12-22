-- AI Governance models. Each organization model gets its own UUID and a
-- lifecycle state, and is retired instead of deleted. Organization prices move
-- to an insert-only table, so a price is a row of its own that later records
-- can reference. Coder Agents configurations point at their model.

-- 1. The model.
ALTER TABLE ai_model_configs RENAME TO ai_models;
ALTER TABLE ai_models RENAME CONSTRAINT ai_model_configs_pkey TO ai_models_pkey;
ALTER TABLE ai_models RENAME CONSTRAINT ai_model_configs_model_check TO ai_models_model_check;
ALTER TABLE ai_models RENAME CONSTRAINT ai_model_configs_organization_id_fkey TO ai_models_organization_id_fkey;
ALTER INDEX idx_ai_model_configs_provider_id RENAME TO idx_ai_models_provider_id;

COMMENT ON TABLE ai_models IS 'AI Governance model: one model on one configured AI provider within one organization. Models are retired, never deleted, so anything that references one keeps its meaning.';

-- An empty string means the model has none, and the model identifier is
-- shown instead.
ALTER TABLE ai_models ADD COLUMN display_name TEXT NOT NULL DEFAULT '';
COMMENT ON COLUMN ai_models.display_name IS 'Display name of the AI Governance model. Empty when the model has none.';

-- State is free text so new states need no enum migration. Queries name the
-- state they want, for example state = 'active', and never exclude one.
ALTER TABLE ai_models ADD COLUMN state TEXT NOT NULL DEFAULT 'active' CHECK (state <> '');
COMMENT ON COLUMN ai_models.state IS 'Lifecycle state of the model: active or retired. A retired model is kept for history and does not block a new active model for the same key.';

UPDATE ai_models SET state = 'retired' WHERE deleted;
DROP INDEX ai_model_configs_organization_provider_model_unique;
ALTER TABLE ai_models DROP COLUMN deleted;

-- One active model per organization, provider and model. Retiring and
-- re-creating a model gives the new one a new UUID.
CREATE UNIQUE INDEX ai_models_active_key
    ON ai_models (organization_id, provider_id, model)
    WHERE state = 'active';

-- Target of the composite foreign key from chat_model_configs, so a
-- configuration cannot point at a model of another organization, provider or
-- model identifier.
ALTER TABLE ai_models
    ADD CONSTRAINT ai_models_id_key_unique
    UNIQUE (id, organization_id, provider_id, model);

-- 2. Organization prices. Insert-only: a price change inserts a new row, and
-- the latest row is the model's price. A row with every price NULL clears the
-- price. created_at defaults to clock_timestamp() so that rows inserted in one
-- transaction still sort in insertion order.
CREATE TABLE ai_model_org_prices (
    id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- Prices go with their model. Models are only deleted with their
    -- organization.
    ai_model_id       UUID        NOT NULL REFERENCES ai_models(id) ON DELETE CASCADE,
    -- Prices per million tokens, in micro-units (1 unit = 1,000,000).
    -- A NULL column means the price is unknown for this dimension; an explicit zero means "free".
    input_price       BIGINT      CHECK (input_price >= 0),
    output_price      BIGINT      CHECK (output_price >= 0),
    cache_read_price  BIGINT      CHECK (cache_read_price >= 0),
    cache_write_price BIGINT      CHECK (cache_write_price >= 0),
    created_by        UUID        REFERENCES users(id),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

COMMENT ON TABLE ai_model_org_prices IS 'Organization token prices of an AI Governance model. Insert-only: the latest row per model is its price, and a row with every price NULL means the model has no organization price.';

-- Serves the latest-price lookup per model, including its id tie-break.
CREATE INDEX idx_ai_model_org_prices_model_created
    ON ai_model_org_prices (ai_model_id, created_at DESC, id DESC);

-- The price in effect for each model. Every lookup reads it here, so they all
-- break ties the same way. The per-model LIMIT 1 keeps a lookup for one model
-- on the index above; a DISTINCT ON view would read every price row instead.
CREATE VIEW ai_model_latest_org_prices AS
SELECT
    latest.id,
    ai_models.id AS ai_model_id,
    latest.input_price,
    latest.output_price,
    latest.cache_read_price,
    latest.cache_write_price,
    latest.created_by,
    latest.created_at
FROM ai_models
CROSS JOIN LATERAL (
    SELECT *
    FROM ai_model_org_prices
    WHERE ai_model_org_prices.ai_model_id = ai_models.id
    ORDER BY ai_model_org_prices.created_at DESC, ai_model_org_prices.id DESC
    LIMIT 1
) AS latest;

COMMENT ON VIEW ai_model_latest_org_prices IS 'The latest ai_model_org_prices row of each AI Governance model, which is its organization price. A row with every price NULL means the model has no organization price.';

INSERT INTO ai_model_org_prices
    (ai_model_id, input_price, output_price, cache_read_price, cache_write_price, created_at)
SELECT id, input_price, output_price, cache_read_price, cache_write_price, updated_at
FROM ai_models
WHERE COALESCE(input_price, output_price, cache_read_price, cache_write_price) IS NOT NULL;

ALTER TABLE ai_models
    DROP COLUMN input_price,
    DROP COLUMN output_price,
    DROP COLUMN cache_read_price,
    DROP COLUMN cache_write_price;

-- 3. Link Coder Agents configurations. Every live configuration gets an
-- active model. A configuration without a provider or model stays unlinked,
-- and a soft-deleted one is linked only when an active model exists for it.
INSERT INTO ai_models (organization_id, provider_id, model)
SELECT DISTINCT cmc.organization_id, cmc.ai_provider_id, cmc.model
FROM chat_model_configs cmc
WHERE NOT cmc.deleted
    AND cmc.ai_provider_id IS NOT NULL
    AND cmc.model <> ''
ON CONFLICT (organization_id, provider_id, model) WHERE state = 'active' DO NOTHING;

ALTER TABLE chat_model_configs ADD COLUMN ai_model_id UUID;
COMMENT ON COLUMN chat_model_configs.ai_model_id IS 'AI Governance model this configuration serves. Matches the configuration''s organization, provider and model.';

UPDATE chat_model_configs cmc
SET ai_model_id = m.id
FROM ai_models m
WHERE m.state = 'active'
    AND m.organization_id = cmc.organization_id
    AND m.provider_id = cmc.ai_provider_id
    AND m.model = cmc.model;

-- organization_id, ai_provider_id and model stay on chat_model_configs because
-- chatd, RBAC and the override foreign keys read them. The composite key keeps
-- them in step with the model. It is not checked while ai_model_id or
-- ai_provider_id is NULL.
ALTER TABLE chat_model_configs
    ADD CONSTRAINT chat_model_configs_ai_model_fkey
    FOREIGN KEY (ai_model_id, organization_id, ai_provider_id, model)
    REFERENCES ai_models (id, organization_id, provider_id, model);

-- Supports looking up the Coder Agents configurations of one model.
CREATE INDEX idx_chat_model_configs_ai_model_id
    ON chat_model_configs (ai_model_id)
    WHERE deleted = FALSE;

-- 4. Never lose a model through a cascade. Providers are soft-deleted.
ALTER TABLE ai_models
    DROP CONSTRAINT ai_model_configs_provider_id_fkey,
    ADD CONSTRAINT ai_models_provider_id_fkey
    FOREIGN KEY (provider_id) REFERENCES ai_providers(id) ON DELETE RESTRICT;

-- Audit entries for AI Governance models. No migration uses the value, so
-- adding it in the migration transaction is safe.
ALTER TYPE resource_type ADD VALUE IF NOT EXISTS 'ai_model';
