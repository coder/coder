-- workspace_quota_fences orders quota commits of one owner and organization.
-- READ COMMITTED quota commits lock the owner's row. The triggers below bump
-- it whenever a build's cost or a workspace's owner changes, so older replicas
-- that commit at SERIALIZABLE write the same row and fail to serialize if a
-- concurrent commit bumped it after their snapshot, even if the row did not
-- exist yet. The table stores no consumption.
CREATE TABLE workspace_quota_fences (
	owner_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	organization_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
	version bigint NOT NULL DEFAULT 0,
	PRIMARY KEY (owner_id, organization_id)
);

COMMENT ON TABLE workspace_quota_fences IS 'One row per owner and organization that orders concurrent workspace quota commits. Quota commits lock the row, and triggers on workspace_builds and workspaces bump it whenever a build cost or a workspace owner changes.';

COMMENT ON COLUMN workspace_quota_fences.version IS 'Incremented on every update. Only the update itself matters; the value is informational.';

CREATE FUNCTION bump_workspace_quota_fence_on_build_cost() RETURNS trigger
	LANGUAGE plpgsql
AS $$
BEGIN
	INSERT INTO workspace_quota_fences (owner_id, organization_id)
	SELECT
		workspaces.owner_id,
		workspaces.organization_id
	FROM
		workspaces
	WHERE
		workspaces.id = NEW.workspace_id
	ON CONFLICT (owner_id, organization_id)
	DO UPDATE SET version = workspace_quota_fences.version + 1;
	RETURN NULL;
END;
$$;

-- A write that leaves the cost unchanged changes no consumption, so it cannot
-- admit a build over quota and does not need the fence. Skipping it keeps
-- cost-0 builds from contending on the row.
CREATE TRIGGER trigger_bump_workspace_quota_fence_on_build_cost
	AFTER UPDATE OF daily_cost ON workspace_builds
	FOR EACH ROW
	WHEN (OLD.daily_cost IS DISTINCT FROM NEW.daily_cost)
	EXECUTE FUNCTION bump_workspace_quota_fence_on_build_cost();

CREATE FUNCTION bump_workspace_quota_fence_on_owner_change() RETURNS trigger
	LANGUAGE plpgsql
AS $$
BEGIN
	INSERT INTO workspace_quota_fences (owner_id, organization_id)
	VALUES (NEW.owner_id, NEW.organization_id)
	ON CONFLICT (owner_id, organization_id)
	DO UPDATE SET version = workspace_quota_fences.version + 1;
	RETURN NULL;
END;
$$;

-- An owner change can carry a build's cost to the new owner, so the new
-- owner's fence is bumped. The previous owner's consumption only drops. The
-- bump is deferred to commit so that a prebuild claim, which inserts its
-- build later in the same transaction, does not hold the row for the rest of
-- the claim.
CREATE CONSTRAINT TRIGGER trigger_bump_workspace_quota_fence_on_owner_change
	AFTER UPDATE OF owner_id ON workspaces
	DEFERRABLE INITIALLY DEFERRED
	FOR EACH ROW
	WHEN (OLD.owner_id IS DISTINCT FROM NEW.owner_id)
	EXECUTE FUNCTION bump_workspace_quota_fence_on_owner_change();
