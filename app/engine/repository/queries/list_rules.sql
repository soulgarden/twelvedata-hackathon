SELECT rule_id, name, symbols, condition_json FROM engine_rules
WHERE user_id = $1 ORDER BY write_order;
