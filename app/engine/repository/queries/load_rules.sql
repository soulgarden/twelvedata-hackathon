SELECT r.rule_id, r.user_id, r.name, r.symbols, r.condition_json,
       array_agg(s.symbol ORDER BY s.symbol), array_agg(s.latched ORDER BY s.symbol)
FROM engine_rule_symbols s JOIN engine_rules r USING (rule_id)
WHERE s.symbol = ANY($1)
GROUP BY r.rule_id ORDER BY r.write_order;
