INSERT INTO files (id, hash, created_at, created_by, mimetype, data)
VALUES (
	'49413f4e-e621-4371-bb94-84c2f14882d7',
	'a042558578feb7ce039636070836e5abfb41613549c08ba59ebe3c895662085a',
	'2025-01-01 00:00:00+00',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'application/x-tar',
	''
);

INSERT INTO provisioner_jobs (
	id,
	created_at,
	updated_at,
	started_at,
	completed_at,
	organization_id,
	initiator_id,
	provisioner,
	storage_method,
	type,
	input,
	file_id
)
VALUES (
	'a39d6e2a-565b-4889-b2a2-02d4c9798b90',
	'2025-01-01 00:00:00+00',
	'2025-01-01 00:01:00+00',
	'2025-01-01 00:00:10+00',
	'2025-01-01 00:01:00+00',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'terraform',
	'file',
	'foundation_build',
	'{}',
	'49413f4e-e621-4371-bb94-84c2f14882d7'
), (
	'8c0938b9-87e6-49f3-8ae3-2abd8831cddb',
	'2025-01-01 00:02:00+00',
	'2025-01-01 00:03:00+00',
	'2025-01-01 00:02:10+00',
	'2025-01-01 00:03:00+00',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'terraform',
	'file',
	'foundation_build',
	'{}',
	'49413f4e-e621-4371-bb94-84c2f14882d7'
), (
	'99f567f6-aa5c-4630-9af3-12b28d852acf',
	'2025-01-01 00:04:00+00',
	'2025-01-01 00:05:00+00',
	'2025-01-01 00:04:10+00',
	'2025-01-01 00:05:00+00',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'terraform',
	'file',
	'foundation_build',
	'{}',
	'49413f4e-e621-4371-bb94-84c2f14882d7'
), (
	'f93258ce-6faf-4a1e-8268-68679f06a0d6',
	'2025-01-01 00:06:00+00',
	'2025-01-01 00:07:00+00',
	'2025-01-01 00:06:10+00',
	'2025-01-01 00:07:00+00',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'terraform',
	'file',
	'foundation_build',
	'{}',
	'49413f4e-e621-4371-bb94-84c2f14882d7'
);

INSERT INTO foundations (
	id,
	organization_id,
	name,
	display_name,
	description,
	icon,
	provisioner,
	provisioner_tags,
	prevent_destroy_with_workspaces,
	created_by,
	created_at,
	updated_at,
	deleted
)
VALUES (
	'd0def5d6-a768-48b1-ab05-00a8587ac864',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'network',
	'Network',
	'Shared network',
	'/icon/terraform.svg',
	'terraform',
	'{"scope": "organization"}',
	true,
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'2025-01-01 00:00:00+00',
	'2025-01-01 00:03:00+00',
	false
);

INSERT INTO foundation_versions (
	id,
	version_number,
	foundation_id,
	organization_id,
	name,
	message,
	file_id,
	created_by,
	created_at
)
VALUES (
	'83dfcb6d-1408-44ab-b248-629810dd21fb',
	1,
	'd0def5d6-a768-48b1-ab05-00a8587ac864',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'v1',
	'Initial version',
	'49413f4e-e621-4371-bb94-84c2f14882d7',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'2025-01-01 00:00:00+00'
);

-- A Plan and the Apply that runs it, then a destroy Plan and its Destroy.
INSERT INTO foundation_builds (
	id,
	foundation_id,
	organization_id,
	foundation_version_id,
	build_number,
	action,
	plan_mode,
	initiator_id,
	job_id,
	plan_build_id,
	input_state_build_id,
	provisioner_state,
	provisioner_state_key_id,
	plan_file,
	plan_file_key_id,
	module_files_id,
	plan_summary,
	plan_diff,
	plan_diff_key_id,
	outputs,
	outputs_key_id,
	created_at,
	updated_at
)
VALUES (
	'15fcb758-153c-4f99-aad6-890ba1593d33',
	'd0def5d6-a768-48b1-ab05-00a8587ac864',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'83dfcb6d-1408-44ab-b248-629810dd21fb',
	1,
	'plan',
	'normal',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'a39d6e2a-565b-4889-b2a2-02d4c9798b90',
	NULL,
	NULL,
	NULL,
	NULL,
	'plan file',
	NULL,
	'49413f4e-e621-4371-bb94-84c2f14882d7',
	'{}',
	'Plan: 1 to add, 0 to change, 0 to destroy.',
	NULL,
	NULL,
	NULL,
	'2025-01-01 00:00:00+00',
	'2025-01-01 00:01:00+00'
), (
	'f43421b3-db7a-497d-a7b8-e997ceb14f0c',
	'd0def5d6-a768-48b1-ab05-00a8587ac864',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'83dfcb6d-1408-44ab-b248-629810dd21fb',
	2,
	'apply',
	NULL,
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'8c0938b9-87e6-49f3-8ae3-2abd8831cddb',
	'15fcb758-153c-4f99-aad6-890ba1593d33',
	NULL,
	'{}',
	NULL,
	NULL,
	NULL,
	NULL,
	NULL,
	NULL,
	NULL,
	'{"vpc_id": {"type": "string", "sensitive": false, "value": "vpc-1"}}',
	NULL,
	'2025-01-01 00:02:00+00',
	'2025-01-01 00:03:00+00'
), (
	'eadbac8b-7347-494d-90ff-a12eb86758c5',
	'd0def5d6-a768-48b1-ab05-00a8587ac864',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'83dfcb6d-1408-44ab-b248-629810dd21fb',
	3,
	'plan',
	'destroy',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'99f567f6-aa5c-4630-9af3-12b28d852acf',
	NULL,
	'f43421b3-db7a-497d-a7b8-e997ceb14f0c',
	NULL,
	NULL,
	'plan file',
	NULL,
	'49413f4e-e621-4371-bb94-84c2f14882d7',
	'{}',
	'Plan: 0 to add, 0 to change, 1 to destroy.',
	NULL,
	NULL,
	NULL,
	'2025-01-01 00:04:00+00',
	'2025-01-01 00:05:00+00'
), (
	'e0157a1e-76b4-41f4-a26f-9ca9ccf9d294',
	'd0def5d6-a768-48b1-ab05-00a8587ac864',
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'83dfcb6d-1408-44ab-b248-629810dd21fb',
	4,
	'destroy',
	NULL,
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'f93258ce-6faf-4a1e-8268-68679f06a0d6',
	'eadbac8b-7347-494d-90ff-a12eb86758c5',
	'f43421b3-db7a-497d-a7b8-e997ceb14f0c',
	'fixture-ciphertext',
	'fixture-000561-key-digest',
	NULL,
	NULL,
	NULL,
	NULL,
	NULL,
	NULL,
	NULL,
	NULL,
	'2025-01-01 00:06:00+00',
	'2025-01-01 00:07:00+00'
);

UPDATE templates
SET foundation_id = 'd0def5d6-a768-48b1-ab05-00a8587ac864'
WHERE id = '4cc1f466-f326-477e-8762-9d0c6781fc56';

INSERT INTO workspace_build_foundation_builds (
	workspace_build_id,
	foundation_id,
	foundation_build_id
)
VALUES (
	'a8c0b8c5-c9a8-4f33-93a4-8142e6858244',
	'd0def5d6-a768-48b1-ab05-00a8587ac864',
	'f43421b3-db7a-497d-a7b8-e997ceb14f0c'
);

UPDATE provisioner_daemons
SET job_types = '{template_version_import,workspace_build,template_version_dry_run,foundation_build}'
WHERE id = '22c3662c-60eb-408b-99e1-85b447c2b7e5';
