SELECT alert_id, user_id, rule_id, symbol, triggered_at, detected_at, operand_values
FROM engine_alerts
WHERE user_id = $1 AND ($2::timestamptz IS NULL OR detected_at >= $2)
ORDER BY detected_at, write_order;
