INSERT INTO custom_roles (
    name,
    display_name,
    organization_id,
    site_permissions,
    org_permissions,
    user_permissions,
    member_permissions,
    is_system,
    created_at,
    updated_at
)
VALUES
    (
        'ai-model-price-reader',
        'AI model price reader',
        'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
        '[]'::jsonb,
        '[{"negate": false, "resource_type": "ai_model_price", "action": "read"}]'::jsonb,
        '[]'::jsonb,
        '[]'::jsonb,
        false,
        NOW(),
        NOW()
    ),
    (
        'ai-model-price-updater',
        'AI model price updater',
        'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
        '[]'::jsonb,
        '[{"negate": false, "resource_type": "ai_model_price", "action": "update"}]'::jsonb,
        '[]'::jsonb,
        '[]'::jsonb,
        false,
        NOW(),
        NOW()
    ),
    (
        'ai-model-price-wildcard',
        'AI model price wildcard',
        'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
        '[]'::jsonb,
        '[{"negate": false, "resource_type": "ai_model_price", "action": "*"}]'::jsonb,
        '[]'::jsonb,
        '[]'::jsonb,
        false,
        NOW(),
        NOW()
    ),
    (
        'ai-model-price-negated',
        'AI model price negated',
        'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
        '[]'::jsonb,
        '[{"negate": true, "resource_type": "ai_model_price", "action": "read"}]'::jsonb,
        '[]'::jsonb,
        '[]'::jsonb,
        false,
        NOW(),
        NOW()
    ),
    (
        'no-ai-model-price',
        'No AI model price',
        'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
        '[]'::jsonb,
        '[{"negate": false, "resource_type": "template", "action": "read"}]'::jsonb,
        '[]'::jsonb,
        '[]'::jsonb,
        false,
        NOW(),
        NOW()
    )
ON CONFLICT DO NOTHING;
