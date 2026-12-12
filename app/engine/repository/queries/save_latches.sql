UPDATE engine_rule_symbols s SET latched = u.latched
FROM unnest($1::text[], $2::text[], $3::boolean[]) AS u(rule_id, symbol, latched)
WHERE s.rule_id = u.rule_id AND s.symbol = u.symbol;
