-- Limit recovery to known commits. A concurrent create beyond this revision
-- must never inherit an earlier timestamp. Confirm each activation only once.
UPDATE engine_rules SET created_at = $1
WHERE created_at IS NULL AND created_revision <= $2
  AND ($3::text IS NULL OR rule_id = $3);
