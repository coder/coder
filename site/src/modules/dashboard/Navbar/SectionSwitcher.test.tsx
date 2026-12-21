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

const renderSwitcher = (route = "/workspaces") => {
	render(
		<MemoryRouter initialEntries={[route]}>
			<SectionSwitcher adminPermissions={{}} canCreateChat />
			<CurrentRoute />
		</MemoryRouter>,
	);
};

const CurrentRoute: React.FC = () => {
	const location = useLocation();
	return <output aria-label="Current route">{location.pathname}</output>;
};

describe("SectionSwitcher", () => {
	it("uses arrow keys to expand Agents and navigate to Projects", async () => {
		const user = userEvent.setup();
		renderSwitcher();
		const trigger = screen.getByRole("button", { name: "Workspaces" });

		await user.click(trigger);
		await screen.findByRole("menu");
		await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}{Enter}");
		await user.click(screen.getByRole("menuitem", { name: "Projects" }));

		expect(
			screen.getByRole("status", { name: "Current route" }),
		).toHaveTextContent(/^\/agents\/projects$/);
	});

	it("selects a healthy proxy and refreshes its latency", async () => {
		const user = userEvent.setup();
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
								proxyLatencies: MockProxyLatencies,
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
