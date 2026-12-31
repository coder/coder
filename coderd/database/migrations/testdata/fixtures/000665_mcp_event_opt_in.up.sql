UPDATE organizations
SET mcp_event_types = '{chat.status_changed}'
WHERE id = 'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1';

INSERT INTO organization_member_mcp_event_types (
	organization_id,
	user_id,
	event_type
) VALUES (
	'bb640d07-ca8a-4869-b6bc-ae61ebb2fda1',
	'30095c71-380b-457a-8995-97b8ee6e5307',
	'chat.status_changed'
);
