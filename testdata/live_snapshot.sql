-- Include pending receipts in the high-water mark, but only processed
-- ordinary prices prove that an active subscription was receiving data.
SELECT COALESCE((SELECT max(sequence) FROM engine_live_ticks), 0),
       (SELECT revision FROM engine_live_revision WHERE singleton),
       ARRAY(SELECT DISTINCT t.symbol
             FROM engine_live_ticks t
             JOIN engine_rule_symbols s USING (symbol)
             JOIN engine_rules r USING (rule_id)
             WHERE t.is_correction IS FALSE AND r.deleted_at IS NULL
               AND t.rule_revision >= r.created_revision),
       ARRAY(SELECT to_jsonb(a)::text FROM engine_alerts a);
