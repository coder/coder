CREATE INDEX foundation_builds_module_files_id_idx
    ON foundation_builds USING btree (module_files_id, organization_id) WHERE (module_files_id IS NOT NULL);

COMMENT ON INDEX foundation_builds_module_files_id_idx IS 'Supports the lookup of a module archive by file and organization in HasFoundationBuildsUsingModuleFileInOrg.';
