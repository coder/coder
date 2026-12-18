-- A model retired and created again, the new one with a price that was set
-- and later cleared, so the latest price row has every price NULL.
INSERT INTO ai_models (
    id,
    organization_id,
    provider_id,
    model,
    display_name,
    state
) VALUES
    ('2b1f5c8e-6d0a-4e5b-9c3f-650a1b2c3d01', 'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1', '8e3c6e18-2b75-4c3f-9b35-9d1c6f4e1a01', 'gpt-4o-mini', 'GPT-4o mini', 'retired'),
    ('2b1f5c8e-6d0a-4e5b-9c3f-650a1b2c3d02', 'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1', '8e3c6e18-2b75-4c3f-9b35-9d1c6f4e1a01', 'gpt-4o-mini', 'GPT-4o mini', 'active');

INSERT INTO ai_model_org_prices (
    ai_model_id,
    input_price,
    output_price,
    cache_read_price,
    cache_write_price,
    created_at
) VALUES
    ('2b1f5c8e-6d0a-4e5b-9c3f-650a1b2c3d01', 150000, 600000, NULL, NULL, '2026-11-01 00:00:00+00'),
    ('2b1f5c8e-6d0a-4e5b-9c3f-650a1b2c3d02', 150000, 600000, 75000, NULL, '2026-11-02 00:00:00+00'),
    ('2b1f5c8e-6d0a-4e5b-9c3f-650a1b2c3d02', NULL, NULL, NULL, NULL, '2026-11-03 00:00:00+00');
