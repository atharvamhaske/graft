-- Confined to a fresh, disposable destination database.
CREATE FUNCTION pilot_change_qty() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.customer = 'order-0042' THEN
    NEW.qty := NEW.qty + 1;
  END IF;
  RETURN NEW;
END $$;

CREATE FUNCTION pilot_inject() RETURNS event_trigger LANGUAGE plpgsql AS $$
DECLARE item record;
BEGIN
  FOR item IN SELECT objid FROM pg_event_trigger_ddl_commands()
    WHERE schema_name='public' AND object_type='table'
  LOOP
    IF (SELECT count(*) FROM pg_attribute WHERE attrelid=item.objid AND NOT attisdropped
        AND attname IN ('customer','qty','raw_bson')) = 3 THEN
      EXECUTE format('CREATE TRIGGER pilot_fault BEFORE INSERT ON %s FOR EACH ROW EXECUTE FUNCTION pilot_change_qty()',item.objid::regclass);
    END IF;
  END LOOP;
END $$;
CREATE EVENT TRIGGER pilot_chaos ON ddl_command_end WHEN TAG IN ('CREATE TABLE') EXECUTE FUNCTION pilot_inject();
