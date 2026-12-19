package regosql

import "github.com/coder/coder/v2/coderd/rbac/regosql/sqltypes"

func resourceIDMatcher() sqltypes.VariableMatcher {
	return sqltypes.StringVarMatcher("id :: text", "id")
}

func chatResourceIDMatcher() sqltypes.VariableMatcher {
	return sqltypes.StringVarMatcher("chats_expanded.id :: text", "id")
}

func organizationOwnerMatcher() sqltypes.VariableMatcher {
	return sqltypes.StringVarMatcher("organization_id :: text", "org_owner")
}

func userOwnerMatcher() sqltypes.VariableMatcher {
	return sqltypes.StringVarMatcher("owner_id :: text", "owner")
}

func groupACLMatcher() ACLMappingVar {
	return ACLMappingMatcher("group_acl", "acl_group_list")
}

func userACLMatcher() ACLMappingVar {
	return ACLMappingMatcher("user_acl", "acl_user_list")
}

func TemplateConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		sqltypes.StringVarMatcher("t.id :: text", "id"),
		sqltypes.StringVarMatcher("t.organization_id :: text", "org_owner"),
		// Templates have no user owner, only owner by an organization.
		sqltypes.AlwaysFalse(userOwnerMatcher()),
		groupACLMatcher(),
		userACLMatcher(),
	)
}

func WorkspaceConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		sqltypes.StringVarMatcher("workspaces.id :: text", "id"),
		sqltypes.StringVarMatcher("workspaces.organization_id :: text", "org_owner"),
		userOwnerMatcher(),
		ACLMappingMatcher("workspaces.group_acl", "acl_group_list").UsingSubfield("permissions"),
		ACLMappingMatcher("workspaces.user_acl", "acl_user_list").UsingSubfield("permissions"),
	)
}

func ChatConverter() *sqltypes.VariableConverter {
	return chatBaseConverter().RegisterMatcher(
		ACLMappingMatcher("chats_expanded.group_acl", "acl_group_list").UsingSubfield("permissions"),
		ACLMappingMatcher("chats_expanded.user_acl", "acl_user_list").UsingSubfield("permissions"),
	)
}

func ChatNoACLConverter() *sqltypes.VariableConverter {
	return chatBaseConverter().RegisterMatcher(
		sqltypes.AlwaysFalse(groupACLMatcher()),
		sqltypes.AlwaysFalse(userACLMatcher()),
	)
}

func MCPServerConfigConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		resourceIDMatcher(),
		sqltypes.StringVarMatcher("mcp_server_configs.organization_id :: text", "org_owner"),
		sqltypes.AlwaysFalse(userOwnerMatcher()),
		ACLMappingMatcher("mcp_server_configs.group_acl", "acl_group_list").UsingSubfield("permissions"),
		ACLMappingMatcher("mcp_server_configs.user_acl", "acl_user_list").UsingSubfield("permissions"),
	)
}

// OrganizationSkillConverter compiles organization skill authorization into
// a filter over the skills table.
func OrganizationSkillConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		resourceIDMatcher(),
		sqltypes.StringVarMatcher("skills.organization_id :: text", "org_owner"),
		sqltypes.AlwaysFalse(userOwnerMatcher()),
		ACLMappingMatcher("skills.group_acl", "acl_group_list").UsingSubfield("permissions"),
		ACLMappingMatcher("skills.user_acl", "acl_user_list").UsingSubfield("permissions"),
	)
}

func chatBaseConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		chatResourceIDMatcher(),
		sqltypes.StringVarMatcher("chats_expanded.organization_id :: text", "org_owner"),
		userOwnerMatcher(),
	)
}

// ChatModelConfigConverter qualifies columns against the cmc alias used by
// GetChatModelConfigs. Chat model configs have no user owner,
// only an organization owner.
func ChatModelConfigConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		sqltypes.StringVarMatcher("cmc.id :: text", "id"),
		sqltypes.StringVarMatcher("cmc.organization_id :: text", "org_owner"),
		sqltypes.AlwaysFalse(userOwnerMatcher()),
		ACLMappingMatcher("cmc.group_acl", "acl_group_list").UsingSubfield("permissions"),
		ACLMappingMatcher("cmc.user_acl", "acl_user_list").UsingSubfield("permissions"),
	)
}

func AuditLogConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		sqltypes.StringVarMatcher("audit_logs.id :: text", "id"),
		sqltypes.UUIDVarMatcher("audit_logs.organization_id", "org_owner"),
		// Audit logs have no user owner, only owner by an organization.
		sqltypes.AlwaysFalse(userOwnerMatcher()),
		sqltypes.AlwaysFalse(groupACLMatcher()),
		sqltypes.AlwaysFalse(userACLMatcher()),
	)
}

func ConnectionLogConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		sqltypes.StringVarMatcher("connection_logs.id :: text", "id"),
		sqltypes.UUIDVarMatcher("connection_logs.organization_id", "org_owner"),
		// Connection logs have no user owner, only owner by an organization.
		sqltypes.AlwaysFalse(userOwnerMatcher()),
		sqltypes.AlwaysFalse(groupACLMatcher()),
		sqltypes.AlwaysFalse(userACLMatcher()),
	)
}

func AIBridgeInterceptionConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		resourceIDMatcher(),
		// AI Bridge interceptions are not tied to any organization.
		sqltypes.StringVarMatcher("''", "org_owner"),
		sqltypes.StringVarMatcher("initiator_id :: text", "owner"),
		// No ACLs on the aibridge interception type
		sqltypes.AlwaysFalse(groupACLMatcher()),
		sqltypes.AlwaysFalse(userACLMatcher()),
	)
}

func UserConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		resourceIDMatcher(),
		// Users are never owned by an organization, so always return the empty string
		// for the org owner.
		sqltypes.StringVarMatcher("''", "org_owner"),
		// Users are always owned by themselves.
		sqltypes.StringVarMatcher("id :: text", "owner"),
		// No ACLs on the user type
		sqltypes.AlwaysFalse(groupACLMatcher()),
		sqltypes.AlwaysFalse(userACLMatcher()),
	)
}

// NoACLConverter should be used when the target SQL table does not contain
// group or user ACL columns.
func NoACLConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		resourceIDMatcher(),
		organizationOwnerMatcher(),
		userOwnerMatcher(),
		sqltypes.AlwaysFalse(groupACLMatcher()),
		sqltypes.AlwaysFalse(userACLMatcher()),
	)
}

func DefaultVariableConverter() *sqltypes.VariableConverter {
	return sqltypes.NewVariableConverter().RegisterMatcher(
		resourceIDMatcher(),
		organizationOwnerMatcher(),
		userOwnerMatcher(),
		groupACLMatcher(),
		userACLMatcher(),
	)
}
