WITH created AS (
    INSERT INTO engine_rules (user_id, name, symbols, condition_json)
    VALUES ($1, $2, $3, $4) RETURNING rule_id, symbols
), indexed AS (
    INSERT INTO engine_rule_symbols (rule_id, symbol)
    SELECT rule_id, unnest(symbols) FROM created
)
SELECT rule_id FROM created;
