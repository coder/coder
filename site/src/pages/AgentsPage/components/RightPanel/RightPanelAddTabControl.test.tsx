import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import {
	MockListeningPortsResponse,
	MockSharedPortsResponse,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import * as stories from "./RightPanelAddTabControl.stories";

const { Default } = composeStories(stories);

describe("RightPanelAddTabControl", () => {
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("marks singleton tabs as checked/unchecked checkboxes and invokes each panel callback", async () => {
		vi.spyOn(API, "getAgentListeningPorts").mockResolvedValue(
			MockListeningPortsResponse,
		);
		vi.spyOn(API, "getWorkspaceAgentSharedPorts").mockResolvedValue(
			MockSharedPortsResponse,
		);
		const user = userEvent.setup();
		const {
			onToggleSingletonTab,
			onNewTerminal,
			onOpenWorkspaceApp,
			onOpenCommandApp,
			onOpenPort,
		} = Default.args;
		render(
			<MemoryRouter>
				<QueryClientProvider client={createTestQueryClient()}>
					<TooltipProvider>
						<Default />
					</TooltipProvider>
				</QueryClientProvider>
			</MemoryRouter>,
		);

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
