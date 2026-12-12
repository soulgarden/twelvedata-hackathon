SELECT r.rule_id, r.name, r.symbols, r.condition_json, r.created_at,
       COALESCE(json_object_agg(s.symbol, to_char(s.daily_date, 'YYYY-MM-DD'))
           FILTER (WHERE s.daily_date IS NOT NULL), '{}'::json),
       COALESCE(json_object_agg(s.symbol, s.daily_fields)
           FILTER (WHERE s.daily_fields IS NOT NULL), '{}'::json)
FROM engine_rules r JOIN engine_rule_symbols s USING (rule_id)
WHERE r.deleted_at IS NULL AND r.created_at IS NOT NULL AND s.symbol NOT LIKE 'EVAL:%'
GROUP BY r.rule_id ORDER BY r.write_order;
