UPDATE engine_rule_symbols SET daily_date = $3::text::date, latched = $4
WHERE rule_id = $1 AND symbol = $2;
