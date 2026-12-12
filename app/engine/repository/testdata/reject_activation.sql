-- Sequence increments survive the failed statements. Fail the initial
-- activation and one retry, then allow the original boundary to persist.
CREATE SEQUENCE activation_attempt;
CREATE FUNCTION reject_activation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.user_id = 'rollback' OR
       (NEW.user_id = 'pending' AND nextval('activation_attempt') <= 2) THEN
        RAISE EXCEPTION 'injected failure';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER reject_early_starts BEFORE UPDATE OF created_at ON engine_rules
FOR EACH ROW EXECUTE FUNCTION reject_activation();
CREATE CONSTRAINT TRIGGER reject_commit AFTER INSERT ON engine_rules
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.user_id = 'rollback')
EXECUTE FUNCTION reject_activation();
