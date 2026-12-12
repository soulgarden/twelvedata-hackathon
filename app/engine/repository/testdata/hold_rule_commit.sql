-- Wait on the test's schema lock only when COMMIT runs, after the rule
-- and revision have both been written but neither is visible to others.
CREATE FUNCTION hold_rule_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtext(current_schema()), hashtext('engine_schema'));
    RETURN NULL;
END;
$$;
CREATE CONSTRAINT TRIGGER hold_rule_commit AFTER INSERT OR UPDATE ON engine_rules
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION hold_rule_commit();
