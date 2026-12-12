UPDATE engine_rule_symbols SET daily_date = $3::text::date, latched = $4, daily_fields = $5
WHERE rule_id = $1 AND symbol = $2;
