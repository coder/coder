-- Fast processing is priced separately from standard processing. A NULL Fast
-- input or output price means this source does not offer a Fast price.
ALTER TABLE ai_model_prices
    ADD COLUMN fast_input_price BIGINT CHECK (fast_input_price >= 0),
    ADD COLUMN fast_output_price BIGINT CHECK (fast_output_price >= 0),
    ADD COLUMN fast_cache_read_price BIGINT CHECK (fast_cache_read_price >= 0),
    ADD COLUMN fast_cache_write_price BIGINT CHECK (fast_cache_write_price >= 0);

ALTER TABLE ai_model_configs
    ADD COLUMN fast_input_price BIGINT CHECK (fast_input_price >= 0),
    ADD COLUMN fast_output_price BIGINT CHECK (fast_output_price >= 0),
    ADD COLUMN fast_cache_read_price BIGINT CHECK (fast_cache_read_price >= 0),
    ADD COLUMN fast_cache_write_price BIGINT CHECK (fast_cache_write_price >= 0);
