-- Give active AI Governance models without a display name the one their live
-- Coder Agents configurations share. Models whose configurations disagree, or
-- that have none, keep an empty display name.
UPDATE ai_models
SET display_name = shared.display_name,
    updated_at = NOW()
FROM (
    SELECT ai_model_id, MIN(display_name) AS display_name
    FROM chat_model_configs
    WHERE deleted = FALSE
        AND ai_model_id IS NOT NULL
        AND display_name <> ''
    GROUP BY ai_model_id
    HAVING COUNT(DISTINCT display_name) = 1
) AS shared
WHERE ai_models.id = shared.ai_model_id
    AND ai_models.state = 'active'
    AND ai_models.display_name = '';
