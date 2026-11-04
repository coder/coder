-- Nothing in this migration uses the new enum values, so ADD VALUE is safe
-- inside the single migration transaction.
ALTER TYPE provisioner_job_type ADD VALUE IF NOT EXISTS 'foundation_build';
ALTER TYPE resource_type ADD VALUE IF NOT EXISTS 'foundation';
ALTER TYPE resource_type ADD VALUE IF NOT EXISTS 'foundation_build';

CREATE TYPE foundation_status AS ENUM (
	'never_applied',
	'applied',
	'failed',
	'destroyed',
	'needs_reconciliation'
);

CREATE TYPE foundation_build_action AS ENUM (
	'plan',
	'apply',
	'destroy'
);

CREATE TYPE foundation_state_disposition AS ENUM (
	'unchanged',
	'checkpoint',
	'unknown'
);

CREATE TABLE foundations (
	id uuid NOT NULL,
	organization_id uuid NOT NULL,
	name varchar(64) NOT NULL,
	display_name varchar(64) NOT NULL DEFAULT '',
	description varchar(128) NOT NULL DEFAULT '',
	icon varchar(256) NOT NULL DEFAULT '',
	provisioner provisioner_type NOT NULL DEFAULT 'terraform',
	provisioner_tags jsonb NOT NULL DEFAULT '{}',
	status foundation_status NOT NULL DEFAULT 'never_applied',
	state_build_id uuid,
	output_snapshot_id uuid,
	active_build_id uuid,
	prevent_destroy_with_workspaces boolean NOT NULL DEFAULT true,
	created_by uuid NOT NULL,
	created_at timestamptz NOT NULL,
	updated_at timestamptz NOT NULL,
	deleted boolean NOT NULL DEFAULT false
);

CREATE TABLE foundation_versions (
	id uuid NOT NULL,
	foundation_id uuid NOT NULL,
	organization_id uuid NOT NULL,
	name varchar(64) NOT NULL,
	message varchar(1048576) NOT NULL DEFAULT '',
	file_id uuid NOT NULL,
	created_by uuid NOT NULL,
	created_at timestamptz NOT NULL
);

CREATE TABLE foundation_builds (
	id uuid NOT NULL,
	foundation_id uuid NOT NULL,
	organization_id uuid NOT NULL,
	foundation_version_id uuid NOT NULL,
	build_number integer NOT NULL,
	action foundation_build_action NOT NULL,
	initiator_id uuid NOT NULL,
	job_id uuid NOT NULL,
	template_ids uuid[] NOT NULL,
	input_state_build_id uuid,
	provisioner_state bytea,
	state_disposition foundation_state_disposition,
	plan_summary jsonb,
	delete_on_success boolean NOT NULL DEFAULT false,
	created_at timestamptz NOT NULL,
	updated_at timestamptz NOT NULL
);

CREATE TABLE foundation_output_snapshots (
	id uuid NOT NULL,
	foundation_id uuid NOT NULL,
	build_id uuid NOT NULL,
	public_values jsonb NOT NULL,
	sensitive_values bytea NOT NULL,
	sensitive_values_key_id text,
	output_metadata jsonb NOT NULL,
	template_ids uuid[] NOT NULL,
	created_at timestamptz NOT NULL
);

-- Organization and creator foreign keys follow templates: deleting the
-- organization cascades, deleting a referenced user is refused.
ALTER TABLE ONLY foundations
	ADD CONSTRAINT foundations_pkey PRIMARY KEY (id),
	ADD CONSTRAINT foundations_id_organization_id_key UNIQUE (id, organization_id),
	ADD CONSTRAINT foundations_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES organizations(id) ON DELETE CASCADE,
	ADD CONSTRAINT foundations_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE RESTRICT;

CREATE UNIQUE INDEX foundations_organization_id_name_idx
	ON foundations USING btree (organization_id, lower((name)::text)) WHERE (deleted = false);

ALTER TABLE ONLY foundation_versions
	ADD CONSTRAINT foundation_versions_pkey PRIMARY KEY (id),
	ADD CONSTRAINT foundation_versions_foundation_id_name_key UNIQUE (foundation_id, name),
	ADD CONSTRAINT foundation_versions_foundation_id_fkey FOREIGN KEY (foundation_id, organization_id) REFERENCES foundations(id, organization_id) ON DELETE CASCADE,
	ADD CONSTRAINT foundation_versions_file_id_fkey FOREIGN KEY (file_id) REFERENCES files(id),
	ADD CONSTRAINT foundation_versions_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE RESTRICT;

CREATE INDEX foundation_versions_foundation_id_created_at_idx
	ON foundation_versions USING btree (foundation_id, created_at DESC);

ALTER TABLE ONLY foundation_builds
	ADD CONSTRAINT foundation_builds_pkey PRIMARY KEY (id),
	ADD CONSTRAINT foundation_builds_foundation_id_build_number_key UNIQUE (foundation_id, build_number),
	ADD CONSTRAINT foundation_builds_job_id_key UNIQUE (job_id),
	ADD CONSTRAINT foundation_builds_foundation_id_fkey FOREIGN KEY (foundation_id, organization_id) REFERENCES foundations(id, organization_id) ON DELETE CASCADE,
	ADD CONSTRAINT foundation_builds_foundation_version_id_fkey FOREIGN KEY (foundation_version_id) REFERENCES foundation_versions(id),
	ADD CONSTRAINT foundation_builds_job_id_fkey FOREIGN KEY (job_id) REFERENCES provisioner_jobs(id) ON DELETE CASCADE,
	ADD CONSTRAINT foundation_builds_initiator_id_fkey FOREIGN KEY (initiator_id) REFERENCES users(id) ON DELETE RESTRICT,
	ADD CONSTRAINT foundation_builds_input_state_build_id_fkey FOREIGN KEY (input_state_build_id) REFERENCES foundation_builds(id);

-- Snapshots use the default NO ACTION, so Postgres refuses to delete a
-- snapshot that a workspace build still needs for cleanup.
ALTER TABLE ONLY foundation_output_snapshots
	ADD CONSTRAINT foundation_output_snapshots_pkey PRIMARY KEY (id),
	ADD CONSTRAINT foundation_output_snapshots_build_id_key UNIQUE (build_id),
	ADD CONSTRAINT foundation_output_snapshots_foundation_id_fkey FOREIGN KEY (foundation_id) REFERENCES foundations(id) ON DELETE CASCADE,
	ADD CONSTRAINT foundation_output_snapshots_build_id_fkey FOREIGN KEY (build_id) REFERENCES foundation_builds(id),
	ADD CONSTRAINT foundation_output_snapshots_sensitive_values_key_id_fkey FOREIGN KEY (sensitive_values_key_id) REFERENCES dbcrypt_keys(active_key_digest);

CREATE INDEX foundation_output_snapshots_foundation_id_idx
	ON foundation_output_snapshots USING btree (foundation_id);

-- foundations points back at builds and snapshots, so these go last.
ALTER TABLE ONLY foundations
	ADD CONSTRAINT foundations_state_build_id_fkey FOREIGN KEY (state_build_id) REFERENCES foundation_builds(id),
	ADD CONSTRAINT foundations_active_build_id_fkey FOREIGN KEY (active_build_id) REFERENCES foundation_builds(id),
	ADD CONSTRAINT foundations_output_snapshot_id_fkey FOREIGN KEY (output_snapshot_id) REFERENCES foundation_output_snapshots(id);

COMMENT ON TABLE foundations IS 'Organization-scoped Terraform deployments of shared infrastructure whose outputs attached templates consume.';
COMMENT ON COLUMN foundations.provisioner_tags IS 'Tags that route foundation builds to provisioner daemons.';
COMMENT ON COLUMN foundations.state_build_id IS 'Build holding the authoritative Terraform state.';
COMMENT ON COLUMN foundations.output_snapshot_id IS 'Latest published outputs. NULL before the first Apply and after Destroy.';
COMMENT ON COLUMN foundations.active_build_id IS 'The running Apply or Destroy. Only one may be active at a time.';
COMMENT ON COLUMN foundations.deleted IS 'Soft delete flag.';

COMMENT ON TABLE foundation_versions IS 'Immutable versions of a foundation''s Terraform files.';
COMMENT ON COLUMN foundation_versions.file_id IS 'The tar archive of the version''s Terraform files.';

COMMENT ON TABLE foundation_builds IS 'Plan, Apply, and Destroy runs of a foundation, each backed by a foundation_build provisioner job.';
COMMENT ON COLUMN foundation_builds.template_ids IS 'Templates attached to the foundation when the build was created.';
COMMENT ON COLUMN foundation_builds.input_state_build_id IS 'State build this build started from. Plans against older state are stale.';
COMMENT ON COLUMN foundation_builds.provisioner_state IS 'Terraform state returned by Apply and Destroy builds.';
COMMENT ON COLUMN foundation_builds.plan_summary IS 'Resource and output change metadata from the plan. Never contains values.';
COMMENT ON COLUMN foundation_builds.delete_on_success IS 'Soft delete the foundation when this Destroy succeeds.';

COMMENT ON TABLE foundation_output_snapshots IS 'Immutable root outputs published by a successful foundation Apply.';
COMMENT ON COLUMN foundation_output_snapshots.build_id IS 'The Apply that published these outputs.';
COMMENT ON COLUMN foundation_output_snapshots.public_values IS 'Non-sensitive root outputs.';
COMMENT ON COLUMN foundation_output_snapshots.sensitive_values IS 'JSON object of sensitive root outputs, encrypted by dbcrypt when enabled.';
COMMENT ON COLUMN foundation_output_snapshots.sensitive_values_key_id IS 'Digest of the dbcrypt key that encrypted sensitive_values.';
COMMENT ON COLUMN foundation_output_snapshots.output_metadata IS 'Type and sensitivity of each output, keyed by output name.';
COMMENT ON COLUMN foundation_output_snapshots.template_ids IS 'Templates attached to the foundation when the Apply ran.';

-- Every new column on an existing table is nullable or has a constant
-- default, so none of these rewrite the table.
ALTER TABLE templates ADD COLUMN foundation_id uuid;
ALTER TABLE ONLY templates
	ADD CONSTRAINT templates_foundation_id_fkey FOREIGN KEY (foundation_id, organization_id) REFERENCES foundations(id, organization_id);
CREATE INDEX templates_foundation_id_idx
	ON templates USING btree (foundation_id) WHERE (foundation_id IS NOT NULL AND deleted = false);
COMMENT ON COLUMN templates.foundation_id IS 'Foundation whose outputs new workspace builds of this template pin.';

ALTER TABLE template_versions ADD COLUMN import_foundation_snapshot_id uuid;
ALTER TABLE ONLY template_versions
	ADD CONSTRAINT template_versions_import_foundation_snapshot_id_fkey FOREIGN KEY (import_foundation_snapshot_id) REFERENCES foundation_output_snapshots(id) ON DELETE SET NULL;

ALTER TABLE workspace_builds
	ADD COLUMN foundation_snapshot_id uuid,
	ADD COLUMN state_foundation_snapshot_id uuid;
ALTER TABLE ONLY workspace_builds
	ADD CONSTRAINT workspace_builds_foundation_snapshot_id_fkey FOREIGN KEY (foundation_snapshot_id) REFERENCES foundation_output_snapshots(id),
	ADD CONSTRAINT workspace_builds_state_foundation_snapshot_id_fkey FOREIGN KEY (state_foundation_snapshot_id) REFERENCES foundation_output_snapshots(id);
-- Partial so the indexes stay empty on deployments that don't use foundations.
CREATE INDEX workspace_builds_foundation_snapshot_id_idx
	ON workspace_builds USING btree (foundation_snapshot_id) WHERE (foundation_snapshot_id IS NOT NULL);
CREATE INDEX workspace_builds_state_foundation_snapshot_id_idx
	ON workspace_builds USING btree (state_foundation_snapshot_id) WHERE (state_foundation_snapshot_id IS NOT NULL);
COMMENT ON COLUMN workspace_builds.foundation_snapshot_id IS 'Foundation outputs supplied to this build.';
COMMENT ON COLUMN workspace_builds.state_foundation_snapshot_id IS 'Foundation outputs paired with this build''s provisioner_state. Stop and delete builds use these.';

ALTER TABLE provisioner_jobs ADD COLUMN required_api_minor integer NOT NULL DEFAULT 0;
COMMENT ON COLUMN provisioner_jobs.required_api_minor IS 'Minimum provisionerd API minor version that can acquire this job.';

ALTER TABLE provisioner_daemons ADD COLUMN job_types provisioner_job_type[] NOT NULL DEFAULT '{}';
COMMENT ON COLUMN provisioner_daemons.job_types IS 'Job types this daemon accepts. Empty accepts all types.';

-- The views must expose every base-table column to keep the generated models
-- consistent, so recreate them to pick up the new columns.
DROP VIEW template_with_names;

CREATE VIEW template_with_names AS
SELECT templates.*,
	   COALESCE(visible_users.avatar_url, ''::text) AS created_by_avatar_url,
	   COALESCE(visible_users.username, ''::text) AS created_by_username,
	   COALESCE(visible_users.name, ''::text) AS created_by_name,
	   COALESCE(organizations.name, ''::text) AS organization_name,
	   COALESCE(organizations.display_name, ''::text) AS organization_display_name,
	   COALESCE(organizations.icon, ''::text) AS organization_icon
FROM ((templates
	LEFT JOIN visible_users ON ((templates.created_by = visible_users.id)))
	LEFT JOIN organizations ON ((templates.organization_id = organizations.id)));

COMMENT ON VIEW template_with_names IS 'Joins in the display name information such as username, avatar, and organization name.';

DROP VIEW template_version_with_user;

CREATE VIEW template_version_with_user AS
SELECT
	template_versions.id,
	template_versions.template_id,
	template_versions.organization_id,
	template_versions.created_at,
	template_versions.updated_at,
	template_versions.name,
	template_versions.readme,
	template_versions.job_id,
	template_versions.created_by,
	template_versions.external_auth_providers,
	template_versions.message,
	template_versions.archived,
	template_versions.source_example_id,
	template_versions.has_external_agent,
	template_versions.script_order_data_source_count,
	template_versions.script_order_rule_count,
	template_versions.import_foundation_snapshot_id,
	COALESCE(visible_users.avatar_url, ''::text) AS created_by_avatar_url,
	COALESCE(visible_users.username, ''::text) AS created_by_username,
	COALESCE(visible_users.name, ''::text) AS created_by_name
FROM template_versions
LEFT JOIN visible_users ON template_versions.created_by = visible_users.id;

COMMENT ON VIEW template_version_with_user IS 'Joins in the username + avatar url of the created by user.';

DROP VIEW workspace_build_with_user;

CREATE VIEW workspace_build_with_user AS
SELECT
	workspace_builds.id,
	workspace_builds.created_at,
	workspace_builds.updated_at,
	workspace_builds.workspace_id,
	workspace_builds.template_version_id,
	workspace_builds.build_number,
	workspace_builds.transition,
	workspace_builds.initiator_id,
	workspace_builds.job_id,
	workspace_builds.deadline,
	workspace_builds.reason,
	workspace_builds.daily_cost,
	workspace_builds.max_deadline,
	workspace_builds.template_version_preset_id,
	workspace_builds.has_external_agent,
	workspace_builds.notified_autostop_deadline,
	workspace_builds.foundation_snapshot_id,
	workspace_builds.state_foundation_snapshot_id,
	COALESCE(visible_users.avatar_url, ''::text) AS initiator_by_avatar_url,
	COALESCE(visible_users.username, ''::text) AS initiator_by_username,
	COALESCE(visible_users.name, ''::text) AS initiator_by_name
FROM workspace_builds
LEFT JOIN visible_users ON workspace_builds.initiator_id = visible_users.id;

COMMENT ON VIEW workspace_build_with_user IS 'Joins in the username + avatar url of the initiated by user.';

-- Same as the previous definition, plus non-deleted foundations block
-- organization deletion.
CREATE OR REPLACE FUNCTION protect_deleting_organizations()
	RETURNS TRIGGER AS
$$
DECLARE
    workspace_count int;
    template_count int;
    foundation_count int;
    group_count int;
    member_count int;
    provisioner_keys_count int;
BEGIN
    workspace_count := (
        SELECT count(*) as count FROM workspaces
        WHERE
            workspaces.organization_id = OLD.id
            AND workspaces.deleted = false
    );

    template_count := (
        SELECT count(*) as count FROM templates
        WHERE
            templates.organization_id = OLD.id
            AND templates.deleted = false
    );

    foundation_count := (
        SELECT count(*) AS count FROM foundations
        WHERE
            foundations.organization_id = OLD.id
            AND foundations.deleted = false
    );

    group_count := (
        SELECT count(*) as count FROM groups
        WHERE
            groups.organization_id = OLD.id
    );

    member_count := (
        SELECT
            count(*) AS count
        FROM
            organization_members
        LEFT JOIN users ON users.id = organization_members.user_id
        WHERE
            organization_members.organization_id = OLD.id
            AND users.deleted = FALSE
    );

    provisioner_keys_count := (
        Select count(*) as count FROM provisioner_keys
        WHERE
            provisioner_keys.organization_id = OLD.id
    );

    -- Fail the deletion if one of the following:
    -- * the organization has 1 or more workspaces
    -- * the organization has 1 or more templates
    -- * the organization has 1 or more foundations
    -- * the organization has 1 or more groups other than "Everyone" group
    -- * the organization has 1 or more members other than the organization owner
    -- * the organization has 1 or more provisioner keys

    -- Only create error message for resources that actually exist
    IF (workspace_count + template_count + foundation_count + provisioner_keys_count) > 0 THEN
        DECLARE
            error_message text := 'cannot delete organization: organization has ';
            error_parts text[] := '{}';
        BEGIN
            IF workspace_count > 0 THEN
                error_parts := array_append(error_parts, workspace_count || ' workspaces');
            END IF;

            IF template_count > 0 THEN
                error_parts := array_append(error_parts, template_count || ' templates');
            END IF;

            IF foundation_count > 0 THEN
                error_parts := array_append(error_parts, foundation_count || ' foundations');
            END IF;

            IF provisioner_keys_count > 0 THEN
                error_parts := array_append(error_parts, provisioner_keys_count || ' provisioner keys');
            END IF;

            error_message := error_message || array_to_string(error_parts, ', ') || ' that must be deleted first';
            RAISE EXCEPTION '%', error_message;
        END;
    END IF;

    IF (group_count) > 1 THEN
            RAISE EXCEPTION 'cannot delete organization: organization has % groups that must be deleted first', group_count - 1;
    END IF;

    -- Allow 1 member to exist, because you cannot remove yourself. You can
    -- remove everyone else. Ideally, we only omit the member that matches
    -- the user_id of the caller, however in a trigger, the caller is unknown.
    IF (member_count) > 1 THEN
            RAISE EXCEPTION 'cannot delete organization: organization has % members that must be deleted first', member_count - 1;
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
