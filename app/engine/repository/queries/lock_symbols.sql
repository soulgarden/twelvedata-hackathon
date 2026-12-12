SELECT pg_advisory_xact_lock(lock_id)
FROM (
    SELECT DISTINCT hashtextextended(symbol, hashtextextended(current_schema(), 0)) AS lock_id
    FROM unnest($1::text[]) AS symbols(symbol)
) AS keys
ORDER BY lock_id;
