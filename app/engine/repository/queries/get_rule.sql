SELECT rule_id, name, symbols, condition_json FROM engine_rules
WHERE user_id = $1 AND rule_id = $2 AND deleted_at IS NULL;
