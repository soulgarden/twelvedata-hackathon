-- Never skip a locked predecessor. A rollback must leave the entire prefix pending.
SELECT sequence, event_id, symbol, price, received_ns, provider_minute, gap, rule_revision
FROM engine_live_ticks WHERE is_correction IS NULL
ORDER BY sequence LIMIT $1 FOR UPDATE;
