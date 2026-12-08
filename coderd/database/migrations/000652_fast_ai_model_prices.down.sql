ALTER TABLE ai_model_configs
    DROP COLUMN fast_input_price,
    DROP COLUMN fast_output_price,
    DROP COLUMN fast_cache_read_price,
    DROP COLUMN fast_cache_write_price;

ALTER TABLE ai_model_prices
    DROP COLUMN fast_input_price,
    DROP COLUMN fast_output_price,
    DROP COLUMN fast_cache_read_price,
    DROP COLUMN fast_cache_write_price;
