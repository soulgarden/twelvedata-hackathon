-- Keep even overlapping writer retries in one commit order. The consumer
-- locks only its inbox prefix, so intake remains independent of evaluation.
WITH writer AS MATERIALIZED (
    SELECT pg_advisory_xact_lock(hashtext(current_schema()), hashtext('engine_live_writer'))
)
INSERT INTO engine_live_ticks (event_id, symbol, price, received_ns, provider_minute, gap, rule_revision)
SELECT t.id, t.symbol, t.price, t.received_ns, t.minute, t.gap, t.revision
FROM writer CROSS JOIN unnest($1::text[], $2::text[], $3::double precision[],
                             $4::bigint[], $5::timestamptz[], $6::boolean[], $7::bigint[])
    WITH ORDINALITY AS t(id, symbol, price, received_ns, minute, gap, revision, position)
ORDER BY t.position
ON CONFLICT (event_id) DO NOTHING;
