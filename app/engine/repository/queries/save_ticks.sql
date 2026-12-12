INSERT INTO engine_last_ticks AS t (symbol, tick_at, price)
SELECT * FROM unnest($1::text[], $2::text[], $3::double precision[])
ON CONFLICT (symbol) DO UPDATE SET tick_at = excluded.tick_at, price = excluded.price
WHERE (t.tick_at, t.price) IS DISTINCT FROM (excluded.tick_at, excluded.price);
