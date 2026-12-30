import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation } from "react-router";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import type { ProxyContextValue } from "#/contexts/ProxyContext";
import {
	MockHealthyWildWorkspaceProxy,
	MockPrimaryWorkspaceProxy,
	MockProxyLatencies,
	MockWorkspaceProxies,
} from "#/testHelpers/entities";
import { AppearanceProvider } from "#/theme/appearance";
import { SectionSwitcher } from "./SectionSwitcher";

const renderSwitcher = (
	route = "/workspaces",
	agentsAutomationsEnabled = false,
	agentsAutomationsSearch?: string,
) =>
	render(
		<MemoryRouter initialEntries={[route]}>
			<SectionSwitcher
				adminPermissions={{}}
				canCreateChat
				agentsAutomationsEnabled={agentsAutomationsEnabled}
				agentsAutomationsSearch={agentsAutomationsSearch}
			/>
			<CurrentRoute />
		</MemoryRouter>,
	);

const CurrentRoute: React.FC = () => {
	const location = useLocation();
	return (
		<>
			<output aria-label="Current route">{location.pathname}</output>
			<output aria-label="Current search">{location.search}</output>
			<output aria-label="Current route state">
				{JSON.stringify(location.state)}
			</output>
		</>
	);
};

const renderProxySwitcher = (
	proxyLatencies: ProxyContextValue["proxyLatencies"] = MockProxyLatencies,
) => {
	const setProxy = vi.fn<ProxyContextValue["setProxy"]>();
	const refetchProxyLatencies = vi.fn(() => new Date(0));
	render(
		<AppearanceProvider externalImages={{}}>
			<TooltipProvider>
				<MemoryRouter initialEntries={["/workspaces"]}>
					<SectionSwitcher
						adminPermissions={{}}
						canCreateChat
						proxyContextValue={{
							latenciesLoaded: true,
							proxy: {
								preferredPathAppURL: "",
								preferredWildcardHostname: "",
								proxy: MockPrimaryWorkspaceProxy,
							},
							isFetched: true,
							isLoading: false,
							proxyLatencies,
							proxies: MockWorkspaceProxies,
							setProxy,
							clearProxy: vi.fn(),
							refetchProxyLatencies,
						}}
					/>
				</MemoryRouter>
			</TooltipProvider>
		</AppearanceProvider>,
	);
	return { setProxy, refetchProxyLatencies };
};

const mockProxyLatenciesWithoutSelectedProxy = Object.fromEntries(
	Object.entries(MockProxyLatencies).filter(
		([id]) => id !== MockPrimaryWorkspaceProxy.id,
	),
);

describe("SectionSwitcher", () => {
	it("uses arrow keys to expand Agents and navigate to Projects", async () => {
		const user = userEvent.setup();
		renderSwitcher();
		const trigger = screen.getByRole("button", { name: "Workspaces" });

		await user.click(trigger);
		await screen.findByRole("menu");
		await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}{Enter}");
		screen.getByRole("menuitem", { name: "Agents", expanded: true });
		await user.click(screen.getByRole("menuitem", { name: "Projects" }));

		expect(
			screen.getByRole("status", { name: "Current route" }),
		).toHaveTextContent(/^\/agents\/projects$/);
	});

	it("navigates to Automations and preserves search", async () => {
		const user = userEvent.setup();
		const routeSearch = "?project_id=project-1";
		const automationSearch = "?archived=archived";
		renderSwitcher(`/agents${routeSearch}`, true, automationSearch);

		await user.click(screen.getByRole("button", { name: "Agents" }));
		await user.click(
			await screen.findByRole("menuitem", { name: "Automations" }),
		);

		expect(
			screen.getByRole("status", { name: "Current route" }),
		).toHaveTextContent(/^\/agents\/automations$/);
		expect(
			screen.getByRole("status", { name: "Current search" }),
		).toHaveTextContent(automationSearch);
	});

	it.each([
		{
			proxyLatencies: MockProxyLatencies,
			latencyText: "78 milliseconds",
		},
		{
			proxyLatencies: mockProxyLatenciesWithoutSelectedProxy,
			latencyText: "latency not available",
		},
	])(
		"includes $latencyText in the collapsed proxy row's accessible name",
		async ({ proxyLatencies, latencyText }) => {
			const user = userEvent.setup();
			renderProxySwitcher(proxyLatencies);

			await user.click(screen.getByRole("button", { name: "Workspaces" }));
			await screen.findByRole("menu");

			const name = `Workspace proxy. Latency for Default: ${latencyText}`;
			screen.getByRole("menuitem", { name });
		},
	);

	it("preserves search when navigating to Projects", async () => {
		const user = userEvent.setup();
		const search = "?project_id=project-1";
		render(
			<MemoryRouter initialEntries={[`/agents/chat-1${search}`]}>
				<SectionSwitcher
					adminPermissions={{}}
					canCreateChat
					agentsProjectsSearch={search}
				/>
				<CurrentRoute />
			</MemoryRouter>,
		);

		await user.click(screen.getByRole("button", { name: "Agents" }));
		await user.click(await screen.findByRole("menuitem", { name: "Projects" }));

		expect(
			screen.getByRole("status", { name: "Current route" }),
		).toHaveTextContent(/^\/agents\/projects$/);
		expect(
			screen.getByRole("status", { name: "Current search" }),
		).toHaveTextContent(search);
	});

	it("preserves the return route when navigating to Settings", async () => {
		const user = userEvent.setup();
		const from = "/agents/chat-1?project_id=project-1";
		render(
			<MemoryRouter initialEntries={[from]}>
				<SectionSwitcher
					adminPermissions={{}}
					canCreateChat
					agentsSettingsState={{ from }}
				/>
				<CurrentRoute />
			</MemoryRouter>,
		);

		await user.click(screen.getByRole("button", { name: "Agents" }));
		await user.click(await screen.findByRole("menuitem", { name: "Settings" }));

		expect(
			screen.getByRole("status", { name: "Current route" }),
		).toHaveTextContent(/^\/agents\/settings$/);
		expect(
			screen.getByRole("status", { name: "Current route state" }),
		).toHaveTextContent(from);
	});

	it("selects a healthy proxy and refreshes its latency", async () => {
		const user = userEvent.setup();
		const { setProxy, refetchProxyLatencies } = renderProxySwitcher();

		await user.click(screen.getByRole("button", { name: "Workspaces" }));
		await screen.findByRole("menu");
		await user.click(
			screen.getByRole("menuitem", { name: /workspace proxy/i }),
		);
		await user.click(
			await screen.findByRole("menuitem", { name: /Subdomain Supported/ }),
		);
		expect(setProxy).toHaveBeenCalledWith(MockHealthyWildWorkspaceProxy);

		await user.click(
			screen.getByRole("menuitem", { name: /workspace proxy/i }),
		);
		await user.click(
			await screen.findByRole("menuitem", { name: "Refresh latencies" }),
		);
		expect(refetchProxyLatencies).toHaveBeenCalledTimes(1);
	});

	it("returns focus to the trigger when Escape closes the menu", async () => {
		const user = userEvent.setup();
		renderSwitcher();
		const trigger = screen.getByRole("button", { name: "Workspaces" });

		await user.click(trigger);
		await screen.findByRole("menu");
		await user.keyboard("{Escape}");

		expect(trigger).toHaveFocus();
	});

	it("navigates to the user's permitted Admin page", async () => {
		const user = userEvent.setup();
		render(
			<MemoryRouter initialEntries={["/deployment"]}>
				<SectionSwitcher
					adminPermissions={{ canViewAuditLog: true }}
					canCreateChat={false}
				/>
				<CurrentRoute />
			</MemoryRouter>,
		);

		await user.click(screen.getByRole("button", { name: "Admin" }));
		await screen.findByRole("menu");
		await user.click(screen.getByRole("menuitem", { name: "Audit logs" }));

		expect(
			screen.getByRole("status", { name: "Current route" }),
		).toHaveTextContent(/^\/audit$/);
	});
});
