WITH created AS (
    INSERT INTO engine_rules (user_id, name, symbols, condition_json, created_at, created_revision)
    -- EVAL-only rules require neither a live revision nor daily scheduling.
    VALUES ($1, $2, $3, $4, CASE WHEN $5::bigint = 0 THEN statement_timestamp() END, greatest(1, $5))
    RETURNING rule_id, symbols
), indexed AS (
    INSERT INTO engine_rule_symbols (rule_id, symbol)
    SELECT rule_id, unnest(symbols) FROM created
)
SELECT rule_id FROM created;
