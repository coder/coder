CREATE TYPE workspace_access_request_status AS ENUM (
	'waiting',
	'accepted',
	'declined',
	'withdrawn',
	'timed_out',
	'workspace_deleted'
);

CREATE TYPE workspace_share_end_cause AS ENUM (
	'expired',
	'revoked',
	'workspace_deleted',
	'replaced'
);

CREATE TABLE workspace_access_requests (
	id uuid PRIMARY KEY,
	workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
	organization_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
	requester_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
	reason text NOT NULL,
	duration bigint NOT NULL,
	status workspace_access_request_status NOT NULL DEFAULT 'waiting',
	created_at timestamp with time zone NOT NULL,
	answered_at timestamp with time zone,
	answered_by uuid REFERENCES users (id) ON DELETE SET NULL,
	share_expires_at timestamp with time zone,
	share_ended_at timestamp with time zone,
	share_end_cause workspace_share_end_cause
);

COMMENT ON TABLE workspace_access_requests IS 'A request by one user for time-limited access to another user''s workspace, answered by the workspace owner.';
COMMENT ON COLUMN workspace_access_requests.duration IS 'How long the access lasts once the request is accepted, in nanoseconds.';
COMMENT ON COLUMN workspace_access_requests.share_expires_at IS 'When the access given by an accepted request ends. Set on accept.';
COMMENT ON COLUMN workspace_access_requests.share_ended_at IS 'When the access given by an accepted request was removed, at its end time or earlier.';

-- A requester has at most one open request per workspace. A request is open
-- while it waits, and while the access it gave is still there.
CREATE UNIQUE INDEX workspace_access_requests_one_open ON workspace_access_requests (workspace_id, requester_id)
WHERE
	status = 'waiting' OR (status = 'accepted' AND share_ended_at IS NULL);

CREATE INDEX workspace_access_requests_waiting ON workspace_access_requests (created_at)
WHERE
	status = 'waiting';

CREATE INDEX workspace_access_requests_requester ON workspace_access_requests (requester_id);
