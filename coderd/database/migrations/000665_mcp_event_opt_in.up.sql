ALTER TABLE organizations
    ADD COLUMN mcp_event_types text[] NOT NULL DEFAULT '{}';

COMMENT ON COLUMN organizations.mcp_event_types IS 'MCP event types that the organization records. A member''s event is recorded only when the member also turned the type on in organization_member_mcp_event_types.';

-- MCP event types that a member turned on for their own resources. Removing
-- the membership deletes the rows.
CREATE TABLE organization_member_mcp_event_types (
    organization_id uuid NOT NULL,
    user_id         uuid NOT NULL,
    event_type      text NOT NULL,
    PRIMARY KEY (organization_id, user_id, event_type),
    FOREIGN KEY (organization_id, user_id)
        REFERENCES organization_members (organization_id, user_id) ON DELETE CASCADE
);

COMMENT ON TABLE organization_member_mcp_event_types IS 'MCP event types that an organization member turned on for their own resources. Applied only while the type is in organizations.mcp_event_types; a choice is kept while the organization has the type off.';
