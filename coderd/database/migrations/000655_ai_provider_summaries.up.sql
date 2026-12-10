ALTER TABLE ai_providers ADD COLUMN supports_keyless_auth boolean NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN ai_providers.supports_keyless_auth IS 'Whether the settings let the provider authenticate without a key. Written with settings, which SQL cannot read when they are encrypted.';

-- The application has only ever stored two settings variants, Bedrock and
-- Claude Platform on AWS. Both authenticate without a key.
UPDATE ai_providers SET supports_keyless_auth = TRUE WHERE settings IS NOT NULL;

CREATE VIEW ai_provider_summaries AS
SELECT
    p.id,
    p.type,
    p.name,
    p.display_name,
    p.icon,
    p.enabled,
    p.deleted,
    p.created_at,
    p.updated_at,
    EXISTS (
        SELECT 1 FROM ai_provider_keys k WHERE k.provider_id = p.id
    ) AS has_key,
    (p.type = 'bedrock' OR p.supports_keyless_auth) AS keyless_auth
FROM
    ai_providers p;

COMMENT ON VIEW ai_provider_summaries IS 'What the ai_provider read action may see. Never add the base URL, the settings or a key.';
