import type { Meta, StoryObj } from "@storybook/react-vite";
import { NavLink } from "react-router";
import { fn, screen, userEvent, within } from "storybook/test";
import { ProductLogo } from "#/components/Icons/ProductLogo";
import {
	MockPrimaryWorkspaceProxy,
	MockProxyLatencies,
	MockWorkspaceProxies,
} from "#/testHelpers/entities";
import { pixelWithPhone } from "#/testHelpers/pixel";
import { SectionSwitcher } from "./SectionSwitcher";

const defaultProxyContextValue = {
	latenciesLoaded: true,
	proxy: {
		preferredPathAppURL: "",
		preferredWildcardHostname: "",
		proxy: MockPrimaryWorkspaceProxy,
	},
	isLoading: false,
	isFetched: true,
	setProxy: fn(),
	clearProxy: fn(),
	refetchProxyLatencies: fn(),
	proxyLatencies: MockProxyLatencies,
	proxies: MockWorkspaceProxies,
};

const allAdminPermissions = {
	canViewDeployment: true,
	canViewOrganizations: true,
	canViewAISettings: true,
	canViewAuditLog: true,
	canViewConnectionLog: true,
	canViewAIBridge: true,
	canViewHealth: true,
};

const meta: Meta<typeof SectionSwitcher> = {
	title: "modules/dashboard/SectionSwitcher",
	parameters: {
		layout: "fullscreen",
		viewport: { defaultViewport: "iphone12" },
		pixel: { matrix: pixelWithPhone },
		reactRouter: {
			location: { path: "/workspaces" },
			routing: [
				{ path: "/workspaces", useStoryElement: true },
				{ path: "/templates", useStoryElement: true },
				{ path: "/agents", useStoryElement: true },
				{ path: "/deployment", useStoryElement: true },
			],
		},
	},
	component: SectionSwitcher,
	args: {
		proxyContextValue: defaultProxyContextValue,
		adminPermissions: allAdminPermissions,
		canCreateChat: true,
	},
	decorators: [withNavbarMock],
};

export default meta;
type Story = StoryObj<typeof SectionSwitcher>;

const openSwitcher = async (canvasElement: HTMLElement) => {
	await userEvent.click(within(canvasElement).getByRole("button"));
};

export const Closed: Story = {};

export const Agents: Story = {
	parameters: { reactRouter: { location: { path: "/agents" } } },
	play: ({ canvasElement }) => openSwitcher(canvasElement),
};

export const AgentsWithAutomations: Story = {
	args: { agentsAutomationsEnabled: true },
	parameters: { reactRouter: { location: { path: "/agents" } } },
	play: ({ canvasElement }) => openSwitcher(canvasElement),
};

export const Admin: Story = {
	parameters: {
		viewport: { defaultViewport: "shortMobile256" },
		reactRouter: { location: { path: "/deployment" } },
	},
	play: ({ canvasElement }) => openSwitcher(canvasElement),
};

export const Member: Story = {
	args: { adminPermissions: {}, canCreateChat: false },
	play: ({ canvasElement }) => openSwitcher(canvasElement),
};

export const ProxySettings: Story = {
	play: async ({ canvasElement }) => {
		await openSwitcher(canvasElement);
		await userEvent.click(
			await screen.findByRole("menuitem", { name: /workspace proxy/i }),
		);
	},
};

function withNavbarMock(StoryComponent: React.FC) {
	return (
		<div className="h-18 border-b px-6 flex items-center">
			<NavLink to="/workspaces">
				<ProductLogo className="h-6" />
			</NavLink>
			<div className="ml-2">
				<StoryComponent />
			</div>
		</div>
	);
}
