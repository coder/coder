import type { Meta, StoryObj } from "@storybook/react-vite";
import { NavLink } from "react-router";
import { fn, screen, userEvent } from "storybook/test";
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

export const Closed: Story = {};

export const Agents: Story = {
	args: { isDefaultOpen: true },
	parameters: { reactRouter: { location: { path: "/agents" } } },
};

export const Admin: Story = {
	args: { isDefaultOpen: true },
	parameters: { reactRouter: { location: { path: "/deployment" } } },
};

export const Auditor: Story = {
	args: {
		isDefaultOpen: true,
		adminPermissions: { canViewAuditLog: true },
	},
	parameters: { reactRouter: { location: { path: "/deployment" } } },
};

export const OrgAdmin: Story = {
	args: {
		isDefaultOpen: true,
		adminPermissions: {
			canViewAuditLog: true,
			canViewOrganizations: true,
		},
	},
	parameters: { reactRouter: { location: { path: "/deployment" } } },
};

export const Member: Story = {
	args: {
		adminPermissions: {},
		canCreateChat: false,
	},
};

export const OpenShortViewport: Story = {
	args: { isDefaultOpen: true },
	parameters: {
		viewport: { defaultViewport: "shortMobile256" },
		reactRouter: { location: { path: "/deployment" } },
	},
};

export const ProxySettings: Story = {
	args: { isDefaultOpen: true },
	play: async () => {
		const user = userEvent.setup();
		await user.click(
			await screen.findByRole("menuitem", { name: /workspace proxy/i }),
		);
	},
};

export const ProxyWarningLatency: Story = {
	args: {
		proxyContextValue: {
			...defaultProxyContextValue,
			proxyLatencies: {
				...MockProxyLatencies,
				[MockPrimaryWorkspaceProxy.id]: {
					accurate: true,
					latencyMS: 224,
					at: new Date(),
					nextHopProtocol: "h2",
				},
			},
		},
	},
};

export const ProxyCriticalLatency: Story = {
	args: {
		proxyContextValue: {
			...defaultProxyContextValue,
			proxyLatencies: {
				...MockProxyLatencies,
				[MockPrimaryWorkspaceProxy.id]: {
					accurate: true,
					latencyMS: 471,
					at: new Date(),
					nextHopProtocol: "h2",
				},
			},
		},
	},
};

export const ProxyNoLatency: Story = {
	args: {
		proxyContextValue: {
			...defaultProxyContextValue,
			proxyLatencies: Object.fromEntries(
				Object.entries(MockProxyLatencies).filter(
					([id]) => id !== MockPrimaryWorkspaceProxy.id,
				),
			),
		},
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
