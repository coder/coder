import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { reactRouterParameters } from "storybook-addon-remix-react-router";
import {
	MockDefaultOrganization,
	MockOrganization2,
} from "#/testHelpers/entities";
import MCPServersPageView from "./MCPServersPageView";
import {
	MockCoderMCPServer,
	MockGitHubMCPServer,
	MockImageMCPServer,
	MockMemoryMCPServer,
} from "./testFixtures";

const meta: Meta<typeof MCPServersPageView> = {
	title: "pages/AISettingsPage/MCPServersPage/MCPServersPageView",
	component: MCPServersPageView,
	args: {
		isLoading: false,
		error: null,
		servers: [
			MockCoderMCPServer,
			MockGitHubMCPServer,
			MockImageMCPServer,
			MockMemoryMCPServer,
		],
		organizations: [MockDefaultOrganization],
		organization: MockDefaultOrganization,
		addOrganization: MockDefaultOrganization,
		canOpenServer: true,
		onSelectOrganization: fn(),
	},
	parameters: {
		// TODO: Stories in this file fail when pixel runs their play functions. Fix them and remove the exclude.
		pixel: { exclude: true },
		reactRouter: reactRouterParameters({
			location: { path: "/ai/settings/mcp-servers" },
			routing: [
				{ path: "/ai/settings/mcp-servers", useStoryElement: true },
				{ path: "/ai/settings/mcp-servers/add", useStoryElement: true },
				{ path: "/ai/settings/mcp-servers/:serverId", useStoryElement: true },
			],
		}),
	},
};

export default meta;
type Story = StoryObj<typeof MCPServersPageView>;

export const Default: Story = {};

export const Loading: Story = {
	args: {
		isLoading: true,
		servers: [],
	},
};

export const Empty: Story = {
	args: {
		servers: [],
	},
};

export const MultipleOrganizations: Story = {
	args: {
		organizations: [MockDefaultOrganization, MockOrganization2],
	},
};

export const LoadError: Story = {
	args: {
		error: new Error("Failed to load MCP servers"),
		servers: [],
	},
};
