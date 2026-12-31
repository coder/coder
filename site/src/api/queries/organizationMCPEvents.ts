import type { QueryClient } from "react-query";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";

/** Key of the MCP event types that an organization records. */
export const organizationMCPEventSettingsKey = (organizationId: string) =>
	["organization-mcp-event-settings", organizationId] as const;

/** Key of the current user's MCP event choices in an organization. */
export const organizationMCPEventPreferencesKey = (organizationId: string) =>
	["organization-mcp-event-preferences", organizationId] as const;

/** Reads which MCP event types the organization records. */
export const organizationMCPEventSettings = (organizationId: string) => ({
	queryKey: organizationMCPEventSettingsKey(organizationId),
	queryFn: (): Promise<TypesGen.OrganizationMCPEventSettings> =>
		API.experimental.getOrganizationMCPEventSettings(organizationId),
});

/** Replaces the MCP event types that the organization records. */
export const updateOrganizationMCPEventSettings = (
	queryClient: QueryClient,
	organizationId: string,
) => ({
	mutationFn: (req: TypesGen.UpdateOrganizationMCPEventSettingsRequest) =>
		API.experimental.updateOrganizationMCPEventSettings(organizationId, req),
	onSuccess: async (settings: TypesGen.OrganizationMCPEventSettings) => {
		// A refetch that started before the write would otherwise
		// overwrite the saved value with the old one when it lands.
		await queryClient.cancelQueries({
			queryKey: organizationMCPEventSettingsKey(organizationId),
		});

		queryClient.setQueryData(
			organizationMCPEventSettingsKey(organizationId),
			settings,
		);

		// Member preferences embed the setting.
		return queryClient.invalidateQueries({
			queryKey: organizationMCPEventPreferencesKey(organizationId),
		});
	},
});

/** Reads the current user's MCP event choices in the organization. */
export const organizationMCPEventPreferences = (organizationId: string) => ({
	queryKey: organizationMCPEventPreferencesKey(organizationId),
	queryFn: (): Promise<TypesGen.OrganizationMCPEventPreferences> =>
		API.experimental.getOrganizationMCPEventPreferences(organizationId),
});

/** Applies a sparse update to the current user's MCP event choices. */
export const updateOrganizationMCPEventPreferences = (
	queryClient: QueryClient,
	organizationId: string,
) => ({
	mutationFn: (req: TypesGen.UpdateOrganizationMCPEventPreferencesRequest) =>
		API.experimental.updateOrganizationMCPEventPreferences(organizationId, req),
	onSuccess: async (preferences: TypesGen.OrganizationMCPEventPreferences) => {
		await queryClient.cancelQueries({
			queryKey: organizationMCPEventPreferencesKey(organizationId),
		});

		queryClient.setQueryData(
			organizationMCPEventPreferencesKey(organizationId),
			preferences,
		);
	},
	// Turning on a type fails once an admin stops recording it, so reload
	// the preferences to show the current setting.
	onError: () =>
		queryClient.invalidateQueries({
			queryKey: organizationMCPEventPreferencesKey(organizationId),
		}),
});
