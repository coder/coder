import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Outlet, useLocation } from "react-router";
import type { ProxyContextValue, ProxyProvider } from "#/contexts/ProxyContext";
import { ProxyContext } from "#/contexts/ProxyContext";
import type {
	DashboardProvider,
	DashboardValue,
} from "#/modules/dashboard/DashboardProvider";
import { DashboardContext } from "#/modules/dashboard/DashboardProvider";
import {
	MockAppearanceConfig,
	MockBuildInfo,
	MockEntitlements,
	MockPrimaryWorkspaceProxy,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { belowMdViewportMediaQuery } from "#/utils/mobile";
import type { AgentsPageOutletContext } from "../AgentsPageLayout";
import { AgentPageHeader } from "./AgentPageHeader";

const mockDashboardValue: DashboardValue = {
	appearance: MockAppearanceConfig,
	buildInfo: MockBuildInfo,
	entitlements: MockEntitlements,
	experiments: [],
	organizations: [],
	showOrganizations: false,
	canViewOrganizationSettings: false,
};

const mockProxyContextValue: ProxyContextValue = {
	latenciesLoaded: true,
	proxy: {
		preferredPathAppURL: "",
		preferredWildcardHostname: "",
		proxy: MockPrimaryWorkspaceProxy,
	},
	proxies: [MockPrimaryWorkspaceProxy],
	isFetched: true,
	isLoading: false,
	proxyLatencies: {},
	refetchProxyLatencies: () => new Date(0),
	setProxy: () => undefined,
	clearProxy: () => undefined,
};

const MockDashboardProvider: typeof DashboardProvider = ({ children }) => (
	<DashboardContext.Provider value={mockDashboardValue}>
		{children}
	</DashboardContext.Provider>
);

const MockProxyProvider: typeof ProxyProvider = ({ children }) => (
	<ProxyContext.Provider value={mockProxyContextValue}>
		{children}
	</ProxyContext.Provider>
);

const outletContext: AgentsPageOutletContext = {
	chatErrorReasons: {},
	setChatErrorReason: vi.fn(),
	clearChatErrorReason: vi.fn(),
	navigateAfterArchive: vi.fn(),
	activeChatChildren: undefined,
	isSidebarCollapsed: false,
	onToggleSidebarCollapsed: vi.fn(),
	onExpandSidebar: vi.fn(),
	onChatReady: vi.fn(),
};

const CurrentRoute: React.FC = () => {
	const location = useLocation();
	return <output aria-label="Current route">{location.pathname}</output>;
};

const mockMatchMedia = (query: string): MediaQueryList => ({
	matches: query === belowMdViewportMediaQuery,
	media: query,
	onchange: null,
	addEventListener: () => undefined,
	removeEventListener: () => undefined,
	addListener: () => undefined,
	removeListener: () => undefined,
	dispatchEvent: () => true,
});

describe("AgentPageHeader mobile navigation", () => {
	beforeEach(() => {
		vi.stubGlobal("matchMedia", mockMatchMedia);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it("starts a new chat from the Agents menu", async () => {
		const user = userEvent.setup();
		const { router } = renderWithAuth(
			<>
				<Outlet context={outletContext} />
				<CurrentRoute />
			</>,
			{
				path: "/agents",
				route: "/agents/settings",
				children: [
					{
						path: "settings",
						element: <AgentPageHeader />,
					},
				],
				mockAuthProviders: {
					DashboardProvider: MockDashboardProvider,
					ProxyProvider: MockProxyProvider,
				},
			},
		);

		await user.click(await screen.findByRole("button", { name: "Agents" }));
		await user.keyboard("{Escape}");
		await user.click(screen.getByRole("link", { name: "Start a new chat" }));

		expect(
			screen.getByRole("status", { name: "Current route" }),
		).toHaveTextContent(/^\/agents$/);
		expect(router.state.location.search).toBe("?new=1");
	});
});
