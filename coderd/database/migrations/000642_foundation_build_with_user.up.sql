-- Foundation builds are read through this view so that the Terraform state
-- never leaves the database by accident: provisioner_state contains secrets and
-- is only read through GetFoundationBuildProvisionerStateByID, which requires
-- foundation:apply. The view also joins the initiator for API responses.
CREATE VIEW foundation_build_with_user AS
SELECT
    foundation_builds.id,
    foundation_builds.foundation_id,
    foundation_builds.organization_id,
    foundation_builds.foundation_version_id,
    foundation_builds.build_number,
    foundation_builds.action,
    foundation_builds.initiator_id,
    foundation_builds.job_id,
    foundation_builds.template_ids,
    foundation_builds.input_state_build_id,
    foundation_builds.state_disposition,
    foundation_builds.plan_summary,
    foundation_builds.delete_on_success,
    foundation_builds.created_at,
    foundation_builds.updated_at,
    COALESCE(visible_users.avatar_url, ''::text) AS initiator_by_avatar_url,
    COALESCE(visible_users.username, ''::text) AS initiator_by_username,
    COALESCE(visible_users.name, ''::text) AS initiator_by_name
FROM
    foundation_builds
LEFT JOIN
    visible_users ON foundation_builds.initiator_id = visible_users.id;

COMMENT ON VIEW foundation_build_with_user IS 'Joins in the initiator of foundation builds. Excludes provisioner_state, which holds Terraform state.';
