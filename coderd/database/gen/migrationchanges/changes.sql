-- Triggers that record each migration's table changes. main.go loads this file,
-- runs migrations.Up and reads migrationchanges.changes.
--
-- The database here is empty, so the result says only what each migration
-- does to which table. Before an upgrade, the entries of the pending
-- migrations are shown with the size and row count of each table in the
-- deployment's database.

-- Objects in this schema are never reported.
CREATE SCHEMA migrationchanges;

-- One row per change, in the order Postgres reported it.
CREATE TABLE migrationchanges.changes (
	change_id bigserial PRIMARY KEY,
	version bigint NOT NULL,
	kind text NOT NULL,
	table_id oid NOT NULL,
	table_name text NOT NULL,
	column_name text,
	new_table text
);

-- scans has the seq_scan count of each table at the start of the current schema command.
CREATE TABLE migrationchanges.scans (
	table_id oid PRIMARY KEY,
	seq_scan bigint NOT NULL
);

-- report records a change for the running migration, which golang-migrate marks
-- dirty. Outside a migration there is no dirty row, so nothing is recorded.
CREATE FUNCTION migrationchanges.report(
	kind text,
	table_id oid,
	table_name text,
	column_name text DEFAULT NULL,
	new_table text DEFAULT NULL
) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
	INSERT INTO migrationchanges.changes (version, kind, table_id, table_name, column_name, new_table)
	SELECT version, kind, table_id, table_name, column_name, new_table
	FROM schema_migrations
	WHERE dirty;
END
$$;

-- table_of returns the table an object belongs to, such as an index's table, or
-- NULL for objects outside tables and for schema_migrations.
CREATE FUNCTION migrationchanges.table_of(classid oid, objid oid) RETURNS oid
LANGUAGE sql STABLE AS $$
	SELECT c.oid
	FROM pg_class c
	WHERE c.oid = CASE classid
			WHEN 'pg_class'::regclass THEN coalesce((SELECT indrelid FROM pg_index WHERE indexrelid = objid), objid)
			WHEN 'pg_trigger'::regclass THEN (SELECT tgrelid FROM pg_trigger WHERE oid = objid)
			WHEN 'pg_constraint'::regclass THEN (SELECT conrelid FROM pg_constraint WHERE oid = objid)
		END
		AND c.relkind IN ('r', 'p')
		AND c.relnamespace = current_schema()::regnamespace
		AND c.relname <> 'schema_migrations';
$$;

-- report_data reports INSERT, UPDATE, DELETE and TRUNCATE.
CREATE FUNCTION migrationchanges.report_data() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
	PERFORM migrationchanges.report(TG_OP, TG_RELID, TG_TABLE_NAME);
	RETURN NULL;
END
$$;

-- snapshot_scans saves each table's seq_scan count before a schema command.
-- report_command compares the counts after the command to find the tables
-- that the command read in full. seq_scan counts reads, not rows, so this
-- works on the empty database.
CREATE FUNCTION migrationchanges.snapshot_scans() RETURNS event_trigger
LANGUAGE plpgsql AS $$
BEGIN
	-- Skip report_command's own CREATE TRIGGER.
	IF current_setting('migrationchanges.internal', true) = 'on' THEN
		RETURN;
	END IF;

	DELETE FROM migrationchanges.scans;
	INSERT INTO migrationchanges.scans (table_id, seq_scan)
	SELECT relid, seq_scan FROM pg_stat_xact_user_tables;
	-- Changes after this ID belong to the current command.
	PERFORM set_config(
		'migrationchanges.command_start',
		(SELECT coalesce(max(change_id), 0) FROM migrationchanges.changes)::text,
		true
	);
END
$$;

-- report_command reports each schema command.
CREATE FUNCTION migrationchanges.report_command() RETURNS event_trigger
LANGUAGE plpgsql AS $$
DECLARE
	command_start bigint := current_setting('migrationchanges.command_start')::bigint;
	cmd record;
	scanned record;
	tbl oid;
	tbl_name text;
	previous_name text;
BEGIN
	-- Skip this function's own CREATE TRIGGER.
	IF current_setting('migrationchanges.internal', true) = 'on' THEN
		RETURN;
	END IF;

	FOR cmd IN SELECT * FROM pg_event_trigger_ddl_commands() LOOP
		CONTINUE WHEN cmd.command_tag = 'COMMENT';
		tbl := migrationchanges.table_of(cmd.classid, cmd.objid);
		CONTINUE WHEN tbl IS NULL;
		SELECT relname INTO tbl_name FROM pg_class WHERE oid = tbl;

		-- Postgres reports only a table's new name, so compare it with the last recorded name.
		SELECT coalesce(c.new_table, c.table_name) INTO previous_name
		FROM migrationchanges.changes c
		WHERE c.table_id = tbl
		ORDER BY c.change_id DESC
		LIMIT 1;
		IF previous_name <> tbl_name THEN
			PERFORM migrationchanges.report('RENAME TABLE', tbl, previous_name, NULL, tbl_name);
		END IF;

		-- Postgres reports a column only for RENAME COLUMN, with its new name.
		-- Other column changes, such as ADD COLUMN, report only the table and
		-- are saved as ALTER TABLE.
		IF cmd.object_type = 'table column' THEN
			PERFORM migrationchanges.report('RENAME COLUMN', tbl, tbl_name,
				(SELECT attname FROM pg_attribute WHERE attrelid = tbl AND attnum = cmd.objsubid));
		ELSE
			PERFORM migrationchanges.report(cmd.command_tag, tbl, tbl_name);
		END IF;

		-- Report later data changes of a new table. CREATE TRIGGER is a schema
		-- command too, so the transaction-local setting migrationchanges.internal
		-- tells the event triggers to skip it.
		IF cmd.command_tag IN ('CREATE TABLE', 'CREATE TABLE AS', 'SELECT INTO') AND cmd.objid = tbl THEN
			PERFORM set_config('migrationchanges.internal', 'on', true);
			EXECUTE format(
				'CREATE TRIGGER migrationchanges_report_data
				AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON %s
				FOR EACH STATEMENT EXECUTE FUNCTION migrationchanges.report_data()',
				tbl::regclass
			);
			PERFORM set_config('migrationchanges.internal', 'off', true);
		END IF;
	END LOOP;

	-- Report a SCAN for each table that this command read in full without
	-- rewriting it, for example to check SET NOT NULL. Such a table's seq_scan
	-- count is higher than the one snapshot_scans saved; a table that the
	-- command created has no saved count, so it counts from 0. A rewrite also
	-- reads the whole table, but it is already reported as REWRITE. Not
	-- recorded: a new foreign key's check may also read the referenced table,
	-- depending on its data.
	FOR scanned IN
		SELECT s.relid, s.relname
		FROM pg_stat_xact_user_tables s
		LEFT JOIN migrationchanges.scans b ON b.table_id = s.relid
		WHERE s.seq_scan > coalesce(b.seq_scan, 0)
			AND migrationchanges.table_of('pg_class'::regclass, s.relid) IS NOT NULL
			AND NOT EXISTS (
				SELECT 1 FROM migrationchanges.changes c
				WHERE c.change_id > command_start AND c.table_id = s.relid AND c.kind = 'REWRITE'
			)
		ORDER BY s.relname
	LOOP
		PERFORM migrationchanges.report('SCAN', scanned.relid, scanned.relname);
	END LOOP;
END
$$;

-- report_drop reports dropped tables and columns.
CREATE FUNCTION migrationchanges.report_drop() RETURNS event_trigger
LANGUAGE plpgsql AS $$
DECLARE
	obj record;
BEGIN
	FOR obj IN
		SELECT * FROM pg_event_trigger_dropped_objects()
		WHERE object_type IN ('table', 'table column') AND schema_name = current_schema()
	LOOP
		-- address_names is the object's name in parts: [1] schema, [2] table,
		-- and [3] column, for a column only.
		IF obj.object_type = 'table' THEN
			PERFORM migrationchanges.report('DROP TABLE', obj.objid, obj.address_names[2]);
		ELSE
			PERFORM migrationchanges.report('DROP COLUMN', obj.objid, obj.address_names[2], obj.address_names[3]);
		END IF;
	END LOOP;
END
$$;

-- report_rewrite reports a rewritten table.
CREATE FUNCTION migrationchanges.report_rewrite() RETURNS event_trigger
LANGUAGE plpgsql AS $$
DECLARE
	tbl oid := migrationchanges.table_of('pg_class'::regclass, pg_event_trigger_table_rewrite_oid());
BEGIN
	IF tbl IS NOT NULL THEN
		PERFORM migrationchanges.report('REWRITE', tbl, (SELECT relname FROM pg_class WHERE oid = tbl));
	END IF;
END
$$;

CREATE EVENT TRIGGER changes_start ON ddl_command_start
	EXECUTE FUNCTION migrationchanges.snapshot_scans();

CREATE EVENT TRIGGER changes_end ON ddl_command_end
	EXECUTE FUNCTION migrationchanges.report_command();

CREATE EVENT TRIGGER changes_drop ON sql_drop
	EXECUTE FUNCTION migrationchanges.report_drop();

CREATE EVENT TRIGGER changes_rewrite ON table_rewrite
	EXECUTE FUNCTION migrationchanges.report_rewrite();
