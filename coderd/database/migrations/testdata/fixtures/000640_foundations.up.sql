INSERT INTO files (
	id,
	hash,
	created_at,
	created_by,
	mimetype,
	data
) VALUES (
	'b57b26e9-9145-4c4a-9753-55c5676349eb',
	'b3f4c5a8e2d14f6a9c0b7e1d2a3f4c5b6e7d8a9b0c1d2e3f4a5b6c7d8e9f0a1b',
	'2026-11-04 10:00:00+00',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'application/x-tar',
	'\x'
);

-- The foundation's build and snapshot pointers are set below, once the rows
-- they reference exist.
INSERT INTO foundations (
	id,
	organization_id,
	name,
	display_name,
	description,
	icon,
	provisioner,
	provisioner_tags,
	status,
	prevent_destroy_with_workspaces,
	created_by,
	created_at,
	updated_at,
	deleted
) VALUES (
	'068b5256-d436-40a0-ad0d-56e9849312cc',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'network-policy',
	'Network Policy',
	'Default-deny egress for workspace namespaces.',
	'/icon/kubernetes.svg',
	'terraform',
	'{"scope": "organization", "pool": "foundations"}',
	'applied',
	true,
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'2026-11-04 10:00:00+00',
	'2026-11-04 10:05:00+00',
	false
);

INSERT INTO foundation_versions (
	id,
	foundation_id,
	organization_id,
	name,
	message,
	file_id,
	created_by,
	created_at
) VALUES (
	'540c6da8-97d4-4724-94a1-4fc6d484b942',
	'068b5256-d436-40a0-ad0d-56e9849312cc',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'v1',
	'Initial network policy.',
	'b57b26e9-9145-4c4a-9753-55c5676349eb',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'2026-11-04 10:00:00+00'
);

-- A completed Apply and a running Apply that started from its state.
INSERT INTO provisioner_jobs (
	id,
	created_at,
	updated_at,
	started_at,
	completed_at,
	error,
	organization_id,
	initiator_id,
	provisioner,
	storage_method,
	type,
	input,
	file_id,
	tags,
	required_api_minor
) VALUES (
	'19257ce7-f7b2-4ce5-bde7-4a4764fb1e3e',
	'2026-11-04 10:01:00+00',
	'2026-11-04 10:03:00+00',
	'2026-11-04 10:01:05+00',
	'2026-11-04 10:03:00+00',
	'',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'terraform',
	'file',
	'foundation_build',
	'{"foundation_build_id": "a49bb68d-56c6-4510-97e7-3a7dd5fddc56"}',
	'b57b26e9-9145-4c4a-9753-55c5676349eb',
	'{"scope": "organization", "pool": "foundations"}',
	21
), (
	'e10fbd59-1a62-41a4-9724-835c44c4ade0',
	'2026-11-04 10:04:00+00',
	'2026-11-04 10:04:05+00',
	'2026-11-04 10:04:05+00',
	NULL,
	NULL,
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'terraform',
	'file',
	'foundation_build',
	'{"foundation_build_id": "4a8c4c5f-924e-4ba6-8486-3074b98fb944"}',
	'b57b26e9-9145-4c4a-9753-55c5676349eb',
	'{"scope": "organization", "pool": "foundations"}',
	21
);

INSERT INTO foundation_builds (
	id,
	foundation_id,
	organization_id,
	foundation_version_id,
	build_number,
	action,
	initiator_id,
	job_id,
	template_ids,
	input_state_build_id,
	provisioner_state,
	state_disposition,
	plan_summary,
	delete_on_success,
	created_at,
	updated_at
) VALUES (
	'a49bb68d-56c6-4510-97e7-3a7dd5fddc56',
	'068b5256-d436-40a0-ad0d-56e9849312cc',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'540c6da8-97d4-4724-94a1-4fc6d484b942',
	1,
	'apply',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'19257ce7-f7b2-4ce5-bde7-4a4764fb1e3e',
	ARRAY['4cc1f466-f326-477e-8762-9d0c6781fc56']::uuid[],
	NULL,
	'\x7b2276657273696f6e223a347d',
	'checkpoint',
	'{"resource_changes": [{"address": "kubernetes_network_policy.default_deny", "action": "create"}], "output_changes": [{"name": "namespace", "action": "create"}]}',
	false,
	'2026-11-04 10:01:00+00',
	'2026-11-04 10:03:00+00'
), (
	'4a8c4c5f-924e-4ba6-8486-3074b98fb944',
	'068b5256-d436-40a0-ad0d-56e9849312cc',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'540c6da8-97d4-4724-94a1-4fc6d484b942',
	2,
	'apply',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'e10fbd59-1a62-41a4-9724-835c44c4ade0',
	ARRAY['4cc1f466-f326-477e-8762-9d0c6781fc56']::uuid[],
	'a49bb68d-56c6-4510-97e7-3a7dd5fddc56',
	NULL,
	NULL,
	NULL,
	false,
	'2026-11-04 10:04:00+00',
	'2026-11-04 10:04:05+00'
);

INSERT INTO foundation_output_snapshots (
	id,
	foundation_id,
	build_id,
	public_values,
	sensitive_values,
	sensitive_values_key_id,
	output_metadata,
	template_ids,
	created_at
) VALUES (
	'aed751a6-90ef-411f-91fa-1924f1c1d49d',
	'068b5256-d436-40a0-ad0d-56e9849312cc',
	'a49bb68d-56c6-4510-97e7-3a7dd5fddc56',
	'{"namespace": "coder-workspaces"}',
	'\x7b22746f6b656e223a22736563726574227d',
	NULL,
	'{"namespace": {"type": "string", "sensitive": false}, "token": {"type": "string", "sensitive": true}}',
	ARRAY['4cc1f466-f326-477e-8762-9d0c6781fc56']::uuid[],
	'2026-11-04 10:03:00+00'
);

UPDATE foundations
SET
	state_build_id = 'a49bb68d-56c6-4510-97e7-3a7dd5fddc56',
	output_snapshot_id = 'aed751a6-90ef-411f-91fa-1924f1c1d49d',
	active_build_id = '4a8c4c5f-924e-4ba6-8486-3074b98fb944'
WHERE id = '068b5256-d436-40a0-ad0d-56e9849312cc';

UPDATE templates
SET foundation_id = '068b5256-d436-40a0-ad0d-56e9849312cc'
WHERE id = '4cc1f466-f326-477e-8762-9d0c6781fc56';

UPDATE template_versions
SET import_foundation_snapshot_id = 'aed751a6-90ef-411f-91fa-1924f1c1d49d'
WHERE id = '4e681a60-83da-42c2-902e-6535376ebb77';

UPDATE workspace_builds
SET
	foundation_snapshot_id = 'aed751a6-90ef-411f-91fa-1924f1c1d49d',
	state_foundation_snapshot_id = 'aed751a6-90ef-411f-91fa-1924f1c1d49d'
WHERE id = 'cd6fe03b-d6cf-4d5d-a448-cef52c3ddea2';

INSERT INTO provisioner_daemons (
	id,
	created_at,
	name,
	provisioners,
	tags,
	version,
	api_version,
	organization_id,
	key_id,
	job_types
) VALUES (
	'f4d9da41-8e50-41ec-81e9-531752b46a7f',
	'2026-11-04 10:00:00+00',
	'foundation-provisioner',
	'{terraform}',
	'{"scope": "organization", "pool": "foundations"}',
	'v2.30.0',
	'1.21',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'00000000-0000-0000-0000-000000000001',
	'{foundation_build}'
);
