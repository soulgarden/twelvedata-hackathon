SELECT r.user_id, r.created_at, s.latched, COALESCE(to_char(s.daily_date, 'YYYY-MM-DD'), '')
FROM engine_rule_symbols s JOIN engine_rules r USING (rule_id)
WHERE s.rule_id = $1 AND s.symbol = $2 AND r.deleted_at IS NULL AND r.created_at IS NOT NULL
  AND s.symbol NOT LIKE 'EVAL:%';
