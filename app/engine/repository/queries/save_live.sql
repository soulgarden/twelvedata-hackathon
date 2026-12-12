WITH completed AS (
    UPDATE engine_live_ticks t SET is_correction = c.correction
    FROM unnest($1::bigint[], $2::boolean[]) AS c(sequence, correction)
    WHERE t.sequence = c.sequence
)
INSERT INTO engine_last_ticks (symbol, price, tick_at, live_sequence, live_minute, live_gap)
SELECT * FROM unnest($3::text[], $4::double precision[], $5::text[],
                     $6::bigint[], $7::timestamptz[], $8::boolean[])
ON CONFLICT (symbol) DO UPDATE SET
    price = excluded.price, tick_at = excluded.tick_at,
    live_sequence = excluded.live_sequence, live_minute = excluded.live_minute,
    live_gap = excluded.live_gap;
