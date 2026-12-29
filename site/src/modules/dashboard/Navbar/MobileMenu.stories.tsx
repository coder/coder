import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, screen, userEvent } from "storybook/test";
import {
	MockPrimaryWorkspaceProxy,
	MockProxyLatencies,
	MockUserMember,
	MockUserOwner,
	MockWorkspaceProxies,
} from "#/testHelpers/entities";
import { MobileMenu } from "./MobileMenu";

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

const meta: Meta<typeof MobileMenu> = {
	title: "modules/dashboard/MobileMenu",
	parameters: {
		layout: "fullscreen",
		viewport: {
			defaultViewport: "iphone12",
		},
	},
	component: MobileMenu,
	args: {
		proxyContextValue: defaultProxyContextValue,
		user: MockUserOwner,
		supportLinks: [
			{ icon: "docs", name: "Documentation", target: "" },
			{ icon: "bug", name: "Report a bug", target: "" },
			{ icon: "chat", name: "Join the Coder Discord", target: "" },
		],
		onSignOut: fn(),
		adminPermissions: {
			canViewDeployment: true,
			canViewOrganizations: true,
			canViewAISettings: true,
			canViewAuditLog: true,
			canViewConnectionLog: true,
			canViewAIBridge: true,
			canViewHealth: true,
		},
	},
	decorators: [withNavbarMock],
};

export default meta;
type Story = StoryObj<typeof MobileMenu>;

export const Closed: Story = {};

export const Admin: Story = {
	play: openAdminSettings,
};

export const Auditor: Story = {
	args: {
		user: MockUserMember,
		adminPermissions: {
			canViewAuditLog: true,
		},
	},
	play: openAdminSettings,
};

export const OrgAdmin: Story = {
	args: {
		user: MockUserMember,
		adminPermissions: {
			canViewAuditLog: true,
			canViewOrganizations: true,
		},
	},
	play: openAdminSettings,
};

export const Member: Story = {
	args: {
		user: MockUserMember,
		adminPermissions: {},
	},
	play: openMenu,
};

export const ProxySettings: Story = {
	play: async () => {
		await openMenu();
		const menuItem = await screen.findByRole("menuitem", {
			name: /workspace proxy settings/i,
		});
		await userEvent.click(menuItem);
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
	play: openMenu,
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
	play: openMenu,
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
	play: openMenu,
};

export const UserSettings: Story = {
	play: async () => {
		await openMenu();
		const menuItem = await screen.findByRole("menuitem", {
			name: /user settings/i,
		});
		await userEvent.click(menuItem);
	},
};

function withNavbarMock(Story: React.FC) {
	return (
		<div className="h-18 border-b px-6 flex items-center justify-end">
			<Story />
		</div>
	);
}

async function openMenu() {
	await userEvent.click(screen.getByRole("button", { name: "Open menu" }));
}

async function openAdminSettings() {
	await openMenu();
	const menuItem = await screen.findByRole("menuitem", {
		name: /admin settings/i,
	});
	await userEvent.click(menuItem);
}
