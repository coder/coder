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
    (p.type = 'bedrock' OR p.settings IS NOT NULL) AS keyless_auth
FROM
    ai_providers p;

COMMENT ON VIEW ai_provider_summaries IS 'What the ai_provider read action may see. Never add the base URL, the settings or a key.';
