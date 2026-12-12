INSERT INTO engine_rules (rule_id, user_id, name, symbols, condition_json)
VALUES ('legacy', 'owner', 'mixed', ARRAY['EVAL:A', 'BTC/USD'],
        '{"left":{"price":{}},"op":"gt","right":{"value":100}}');
INSERT INTO engine_rule_symbols (rule_id, symbol, latched)
VALUES ('legacy', 'BTC/USD', false), ('legacy', 'EVAL:A', true);
INSERT INTO engine_last_ticks (symbol, price, tick_at)
VALUES ('EVAL:A', 101, '2026-12-12T12:00:00.123456789Z');
INSERT INTO engine_alerts (alert_id, user_id, rule_id, symbol, triggered_at, detected_at, operand_values)
VALUES ('first', 'owner', 'legacy', 'EVAL:A', '2026-12-12T12:00:00.123456789Z',
        '2026-12-12T12:00:01Z', '{"condition.left":101}');
