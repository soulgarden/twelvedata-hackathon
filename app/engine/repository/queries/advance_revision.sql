-- Unlike a sequence, this row orders concurrent commits and rolls back
-- together with the rule change. Only writers of real rules contend here.
UPDATE engine_live_revision SET revision = revision + 1
WHERE singleton RETURNING revision;
