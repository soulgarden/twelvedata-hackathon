-- Read the clock after acquiring the lock, so waiting across a minute
-- boundary can neither consume stale credits nor roll a new minute back.
WITH locked AS MATERIALIZED (
    SELECT minute, used FROM engine_credits WHERE singleton FOR UPDATE
), instant AS MATERIALIZED (
    SELECT minute, used, clock_timestamp() AS ts FROM locked
), budget AS (
    -- Never move the durable window backwards. While the clock is behind,
    -- even unused reservations belong to a different minute.
    SELECT ts, greatest(minute, date_trunc('minute', ts, 'UTC')) AS start,
           CASE WHEN minute >= date_trunc('minute', ts, 'UTC') THEN used ELSE 0 END AS spent
    FROM instant
)
UPDATE engine_credits SET minute = b.start,
    used = CASE WHEN $1::boolean THEN $2::integer
                WHEN b.ts < b.start THEN b.spent
                ELSE least(b.spent + 1, $2) END
FROM budget b WHERE singleton
RETURNING greatest(0, (extract(epoch FROM b.start - b.ts +
    CASE WHEN b.spent >= $2 OR $1 THEN interval '1 minute' ELSE interval '0' END) * 1000000)::bigint);
