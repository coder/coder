import type { Meta, StoryObj } from "@storybook/react-vite";
import { type QueryClient, useQueryClient } from "react-query";
import { spyOn, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import { organizationMCPEventPreferencesKey } from "#/api/queries/organizationMCPEvents";
import type { OrganizationMCPEventPreferences } from "#/api/typesGenerated";
import {
	MockDefaultOrganization,
	MockOrganization2,
	MockUserMember,
	mockApiError,
} from "#/testHelpers/entities";
import { MockOrganizationMCPEventPreferences } from "#/testHelpers/mcpEvents";
import {
	withAuthProvider,
	withDashboardProvider,
	withToaster,
} from "#/testHelpers/storybook";
import AgentSettingsMCPEventsPage from "./AgentSettingsMCPEventsPage";

const meta = {
	title: "pages/AgentsPage/AgentSettingsMCPEventsPage",
	component: AgentSettingsMCPEventsPage,
	decorators: [withToaster, withAuthProvider, withDashboardProvider],
	parameters: {
		user: {
			...MockUserMember,
			organization_ids: [MockDefaultOrganization.id, MockOrganization2.id],
		},
		experiments: ["mcp-server-producer-events"],
		organizations: [MockDefaultOrganization, MockOrganization2],
		reactRouter: reactRouterParameters({
			location: { path: "/agents/settings/mcp-events" },
			routing: { path: "/agents/settings/mcp-events" },
		}),
	},
} satisfies Meta<typeof AgentSettingsMCPEventsPage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const NotRecordedByOrganization: Story = {
	parameters: {
		queries: [
			{
				key: organizationMCPEventPreferencesKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventPreferences,
			},
		],
	},
};

const mockKeptChoicePreferences: OrganizationMCPEventPreferences = {
	event_types: MockOrganizationMCPEventPreferences.event_types.map(
		(preference) => ({ ...preference, enabled: true }),
	),
};

export const KeptWhileOrganizationHasTypeOff: Story = {
	parameters: {
		queries: [
			{
				key: organizationMCPEventPreferencesKey(MockDefaultOrganization.id),
				data: mockKeptChoicePreferences,
			},
		],
	},
};

export const LoadError: Story = {
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getOrganizationMCPEventPreferences",
		).mockRejectedValue(new Error("Failed to load your MCP event choices."));
	},
};

let capturedQueryClient: QueryClient | undefined;

export const ReloadError: Story = {
	decorators: [
		(Story) => {
			capturedQueryClient = useQueryClient();
			return <Story />;
		},
	],
	parameters: {
		queries: [
			{
				key: organizationMCPEventPreferencesKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventPreferences,
			},
		],
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getOrganizationMCPEventPreferences",
		).mockRejectedValue(new Error("Failed to load your MCP event choices."));
	},
	play: async () => {
		if (!capturedQueryClient) {
			throw new Error("query client was not captured by the story decorator");
		}
		await capturedQueryClient.refetchQueries({
			queryKey: organizationMCPEventPreferencesKey(MockDefaultOrganization.id),
			exact: true,
		});
	},
};

export const Loading: Story = {
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getOrganizationMCPEventPreferences",
		).mockReturnValue(new Promise(() => {}));
	},
};

export const Saving: Story = {
	parameters: {
		queries: [
			{
				key: organizationMCPEventPreferencesKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventPreferences,
			},
		],
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"updateOrganizationMCPEventPreferences",
		).mockReturnValue(new Promise(() => {}));
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("switch", {
				name: "chat.status_changed",
			}),
		);
	},
};

const mockNoLongerRecordedPreferences: OrganizationMCPEventPreferences = {
	event_types: MockOrganizationMCPEventPreferences.event_types.map(
		(preference) => ({ ...preference, enabled_by_organization: false }),
	),
};

// An admin stops recording the type before the member's change is saved.
export const SaveError: Story = {
	parameters: {
		queries: [
			{
				key: organizationMCPEventPreferencesKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventPreferences,
			},
		],
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getOrganizationMCPEventPreferences",
		).mockResolvedValue(mockNoLongerRecordedPreferences);
		spyOn(
			API.experimental,
			"updateOrganizationMCPEventPreferences",
		).mockRejectedValue(
			mockApiError({
				message:
					"This organization does not record chat.status_changed events.",
				detail: "An organization admin must turn the event type on first.",
			}),
		);
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("switch", {
				name: "chat.status_changed",
			}),
		);
	},
};

export const NoOrganizations: Story = {
	parameters: {
		user: { ...MockUserMember, organization_ids: [] },
	},
};
