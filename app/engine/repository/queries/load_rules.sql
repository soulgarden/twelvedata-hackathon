SELECT r.rule_id, r.user_id, r.name, r.symbols, r.condition_json,
       array_agg(s.symbol ORDER BY s.symbol), array_agg(s.latched ORDER BY s.symbol),
       r.created_at, r.deleted_at, r.created_revision, r.deleted_revision
FROM engine_rule_symbols s JOIN engine_rules r USING (rule_id)
-- Include retired rules for the oldest legacy receipt or revision in this
-- batch. Both bounds are NULL for injected ticks, which use active rules only.
WHERE s.symbol = ANY($1)
  AND (r.deleted_at IS NULL OR r.deleted_revision > $3 OR
       ($2::timestamptz IS NOT NULL AND r.created_revision = 1
        AND (r.deleted_revision > 1 OR r.deleted_at > $2)))
GROUP BY r.rule_id ORDER BY r.write_order;
