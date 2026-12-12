UPDATE engine_rules SET deleted_at = $3, deleted_revision = $4
WHERE user_id = $1 AND rule_id = $2 AND deleted_at IS NULL;
