import type {
	OrganizationMCPEventPreferences,
	OrganizationMCPEventSettings,
} from "#/api/typesGenerated";

export const MockOrganizationMCPEventSettings: OrganizationMCPEventSettings = {
	event_types: [
		{
			name: "workspace.build.completed",
			group: "Workspaces",
			description:
				"A build of a workspace that you can read succeeded, failed or was canceled.",
			enabled: false,
		},
		{
			name: "chat.status_changed",
			group: "Chats",
			description:
				"A chat that you can read changed status, for example to requires_action.",
			enabled: true,
		},
	],
};

export const MockOrganizationMCPEventPreferences: OrganizationMCPEventPreferences =
	{
		event_types: MockOrganizationMCPEventSettings.event_types.map(
			({ name, group, description, enabled }) => ({
				name,
				group,
				description,
				enabled_by_organization: enabled,
				enabled: false,
			}),
		),
	};
