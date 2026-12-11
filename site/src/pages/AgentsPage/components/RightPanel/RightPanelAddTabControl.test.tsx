import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import type { WorkspaceApp } from "#/api/typesGenerated";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { getPreferredProxy, ProxyContext } from "#/contexts/ProxyContext";
import {
	MockHealthyWildWorkspaceProxy,
	MockListeningPortsResponse,
	MockSharedPortsResponse,
	MockWorkspace,
	MockWorkspaceAgent,
	MockWorkspaceApp,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { RightPanelAddTabControl } from "./RightPanelAddTabControl";

const embeddableApp: WorkspaceApp = {
	...MockWorkspaceApp,
	id: "preview-app",
	slug: "preview",
	display_name: "Preview",
	health: "healthy",
	external: false,
	hidden: false,
	command: undefined,
};

const commandApp: WorkspaceApp = {
	...MockWorkspaceApp,
	id: "command-app",
	slug: "claude-code",
	display_name: "Claude Code",
	health: "healthy",
	external: false,
	hidden: false,
	command: "claude",
};

const externalApp: WorkspaceApp = {
	...MockWorkspaceApp,
	id: "docs-app",
	slug: "docs",
	display_name: "Documentation",
	health: "healthy",
	external: true,
	url: "https://example.com",
	open_in: "tab",
};

const renderControl = () => {
	vi.spyOn(API, "getAgentListeningPorts").mockResolvedValue(
		MockListeningPortsResponse,
	);
	vi.spyOn(API, "getWorkspaceAgentSharedPorts").mockResolvedValue(
		MockSharedPortsResponse,
	);

	const onToggleSingletonTab = vi.fn();
	const onNewTerminal = vi.fn();
	const onOpenWorkspaceApp = vi.fn();
	const onOpenCommandApp = vi.fn();
	const onOpenPort = vi.fn();

	render(
		<MemoryRouter>
			<QueryClientProvider client={createTestQueryClient()}>
				<TooltipProvider>
					<ProxyContext
						value={{
							proxy: getPreferredProxy(
								[MockHealthyWildWorkspaceProxy],
								MockHealthyWildWorkspaceProxy,
							),
							proxies: [MockHealthyWildWorkspaceProxy],
							proxyLatencies: {},
							latenciesLoaded: true,
							isLoading: false,
							isFetched: true,
							setProxy: vi.fn(),
							clearProxy: vi.fn(),
							refetchProxyLatencies: () => new Date(),
						}}
					>
						<RightPanelAddTabControl
							workspace={MockWorkspace}
							agent={{
								...MockWorkspaceAgent,
								apps: [embeddableApp, commandApp, externalApp],
							}}
							host="*.apps.example.com"
							isRunning
							supportedSingletonTabs={["browser", "desktop", "debug"]}
							visibleSingletonTabs={["desktop"]}
							onToggleSingletonTab={onToggleSingletonTab}
							onNewTerminal={onNewTerminal}
							onOpenWorkspaceApp={onOpenWorkspaceApp}
							onOpenCommandApp={onOpenCommandApp}
							onOpenPort={onOpenPort}
						/>
					</ProxyContext>
				</TooltipProvider>
			</QueryClientProvider>
		</MemoryRouter>,
	);

	return {
		user: userEvent.setup(),
		onToggleSingletonTab,
		onNewTerminal,
		onOpenWorkspaceApp,
		onOpenCommandApp,
		onOpenPort,
	};
};

describe("RightPanelAddTabControl", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("marks singleton tabs as checked/unchecked checkboxes and invokes each panel callback", async () => {
		const {
			user,
			onToggleSingletonTab,
			onNewTerminal,
			onOpenWorkspaceApp,
			onOpenCommandApp,
			onOpenPort,
		} = renderControl();

		const openMenu = async () => {
			await user.click(screen.getByRole("button", { name: "Add panel" }));
		};

		await openMenu();
		await screen.findByRole("menuitem", { name: "New terminal" });

		expect(
			screen.getByRole("menuitemcheckbox", { name: "Desktop" }),
		).toHaveAttribute("aria-checked", "true");
		expect(
			screen.getByRole("menuitemcheckbox", { name: "Browser" }),
		).toHaveAttribute("aria-checked", "false");
		expect(
			screen.getByRole("menuitemcheckbox", { name: "Debug" }),
		).toHaveAttribute("aria-checked", "false");
		expect(
			screen.queryByRole("menuitemcheckbox", { name: "New terminal" }),
		).toBeNull();

		await user.click(screen.getByRole("menuitemcheckbox", { name: "Browser" }));
		expect(onToggleSingletonTab).toHaveBeenCalledWith("browser");

		await openMenu();
		await user.click(
			await screen.findByRole("menuitemcheckbox", { name: "Desktop" }),
		);
		expect(onToggleSingletonTab).toHaveBeenCalledWith("desktop");

		await openMenu();
		await user.click(
			await screen.findByRole("menuitemcheckbox", { name: "Debug" }),
		);
		expect(onToggleSingletonTab).toHaveBeenCalledWith("debug");

		await openMenu();
		await user.click(
			await screen.findByRole("menuitem", { name: "New terminal" }),
		);
		expect(onNewTerminal).toHaveBeenCalledTimes(1);

		await openMenu();
		await user.click(await screen.findByRole("menuitem", { name: "Preview" }));
		expect(onOpenWorkspaceApp).toHaveBeenCalledWith(
			expect.objectContaining({ slug: "preview" }),
		);

		await openMenu();
		await user.click(
			await screen.findByRole("menuitem", { name: "Claude Code" }),
		);
		expect(onOpenCommandApp).toHaveBeenCalledWith(
			expect.objectContaining({ slug: "claude-code" }),
		);

		await openMenu();
		const portsTrigger = await screen.findByRole("menuitem", {
			name: "Ports (3)",
		});
		await user.click(portsTrigger);
		const port8080 = await screen.findByRole("menuitem", { name: /8080/ });
		port8080.focus();
		await user.keyboard("{Enter}");
		expect(onOpenPort).toHaveBeenCalledWith(
			expect.objectContaining({ port: 8080 }),
		);
	});
});
