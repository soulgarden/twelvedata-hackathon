SELECT rule_id, name, symbols, condition_json FROM engine_rules
WHERE user_id = $1 AND deleted_at IS NULL ORDER BY write_order;
