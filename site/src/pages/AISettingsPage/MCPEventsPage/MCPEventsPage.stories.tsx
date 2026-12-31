import type { Meta, StoryObj } from "@storybook/react-vite";
import { type QueryClient, useQueryClient } from "react-query";
import { spyOn, userEvent, within } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import { organizationMCPEventSettingsKey } from "#/api/queries/organizationMCPEvents";
import { organizationsPermissionsKey } from "#/api/queries/organizations";
import {
	MockDefaultOrganization,
	MockNoOrganizationPermissions,
	MockOrganization2,
	MockOrganizationPermissions,
	MockUserMember,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import { MockOrganizationMCPEventSettings } from "#/testHelpers/mcpEvents";
import {
	withAuthProvider,
	withDashboardProvider,
	withToaster,
} from "#/testHelpers/storybook";
import MCPEventsPage from "./MCPEventsPage";

const meta = {
	title: "pages/AISettingsPage/MCPEventsPage",
	component: MCPEventsPage,
	decorators: [withToaster, withAuthProvider, withDashboardProvider],
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
		experiments: ["mcp-server-producer-events"],
		organizations: [MockDefaultOrganization],
		reactRouter: reactRouterParameters({
			location: { path: "/ai/settings/mcp-events" },
			routing: { path: "/ai/settings/mcp-events" },
		}),
	},
} satisfies Meta<typeof MCPEventsPage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const OrganizationAdmin: Story = {
	parameters: {
		queries: [
			{
				key: organizationsPermissionsKey([MockDefaultOrganization.id]),
				data: { [MockDefaultOrganization.id]: MockOrganizationPermissions },
			},
			{
				key: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventSettings,
			},
		],
	},
};

export const SeveralOrganizations: Story = {
	parameters: {
		organizations: [MockDefaultOrganization, MockOrganization2],
		queries: [
			{
				key: organizationsPermissionsKey([
					MockDefaultOrganization.id,
					MockOrganization2.id,
				]),
				data: {
					[MockDefaultOrganization.id]: MockOrganizationPermissions,
					[MockOrganization2.id]: MockOrganizationPermissions,
				},
			},
			{
				key: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventSettings,
			},
		],
	},
};

export const DeniedOrganization: Story = {
	parameters: {
		user: MockUserMember,
		organizations: [MockDefaultOrganization, MockOrganization2],
		reactRouter: reactRouterParameters({
			location: {
				path: "/ai/settings/mcp-events",
				searchParams: { org: MockOrganization2.name },
			},
			routing: { path: "/ai/settings/mcp-events" },
		}),
		queries: [
			{
				key: organizationsPermissionsKey([
					MockDefaultOrganization.id,
					MockOrganization2.id,
				]),
				data: {
					[MockDefaultOrganization.id]: MockOrganizationPermissions,
					[MockOrganization2.id]: MockNoOrganizationPermissions,
				},
			},
			{
				key: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventSettings,
			},
		],
	},
};

export const NoEventTypes: Story = {
	parameters: {
		queries: [
			{
				key: organizationsPermissionsKey([MockDefaultOrganization.id]),
				data: { [MockDefaultOrganization.id]: MockOrganizationPermissions },
			},
			{
				key: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
				data: { event_types: [] },
			},
		],
	},
};

export const Loading: Story = {
	parameters: {
		queries: [
			{
				key: organizationsPermissionsKey([MockDefaultOrganization.id]),
				data: { [MockDefaultOrganization.id]: MockOrganizationPermissions },
			},
		],
	},
	beforeEach: () => {
		spyOn(API.experimental, "getOrganizationMCPEventSettings").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const Saving: Story = {
	parameters: {
		queries: [
			{
				key: organizationsPermissionsKey([MockDefaultOrganization.id]),
				data: { [MockDefaultOrganization.id]: MockOrganizationPermissions },
			},
			{
				key: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventSettings,
			},
		],
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"updateOrganizationMCPEventSettings",
		).mockReturnValue(new Promise(() => {}));
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("switch", {
				name: "workspace.build.completed",
			}),
		);
	},
};

export const SaveError: Story = {
	parameters: {
		queries: [
			{
				key: organizationsPermissionsKey([MockDefaultOrganization.id]),
				data: { [MockDefaultOrganization.id]: MockOrganizationPermissions },
			},
			{
				key: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventSettings,
			},
		],
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"updateOrganizationMCPEventSettings",
		).mockRejectedValue(
			mockApiError({ message: "Failed to update the recorded MCP events." }),
		);
	},
	play: async ({ canvasElement }) => {
		await userEvent.click(
			await within(canvasElement).findByRole("switch", {
				name: "workspace.build.completed",
			}),
		);
	},
};

export const PermissionsLoading: Story = {
	beforeEach: () => {
		spyOn(API, "checkAuthorization").mockReturnValue(new Promise(() => {}));
	},
};

export const PermissionsError: Story = {
	beforeEach: () => {
		spyOn(API, "checkAuthorization").mockRejectedValue(
			new Error("Failed to load your organization permissions."),
		);
	},
};

export const LoadError: Story = {
	parameters: {
		queries: [
			{
				key: organizationsPermissionsKey([MockDefaultOrganization.id]),
				data: { [MockDefaultOrganization.id]: MockOrganizationPermissions },
			},
		],
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getOrganizationMCPEventSettings",
		).mockRejectedValue(new Error("Failed to load the MCP event settings."));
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
				key: organizationsPermissionsKey([MockDefaultOrganization.id]),
				data: { [MockDefaultOrganization.id]: MockOrganizationPermissions },
			},
			{
				key: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
				data: MockOrganizationMCPEventSettings,
			},
		],
	},
	beforeEach: () => {
		spyOn(
			API.experimental,
			"getOrganizationMCPEventSettings",
		).mockRejectedValue(new Error("Failed to load the MCP event settings."));
	},
	play: async () => {
		if (!capturedQueryClient) {
			throw new Error("query client was not captured by the story decorator");
		}
		await capturedQueryClient.refetchQueries({
			queryKey: organizationMCPEventSettingsKey(MockDefaultOrganization.id),
			exact: true,
		});
	},
};
