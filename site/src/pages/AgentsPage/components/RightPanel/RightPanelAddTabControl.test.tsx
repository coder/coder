import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";

import {
	MockListeningPortsResponse,
	MockSharedPortsResponse,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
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
		render(<Default />);

		const openMenu = async () => {
			await user.click(screen.getByRole("button", { name: "Add panel" }));
		};

		for (const [name, checked, id] of [
			["Browser", false, "browser"],
			["Desktop", true, "desktop"],
			["Debug", false, "debug"],
		] as const) {
			await openMenu();
			await user.click(
				await screen.findByRole("menuitemcheckbox", { name, checked }),
			);
			expect(onToggleSingletonTab).toHaveBeenLastCalledWith(id);
		}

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
		await user.keyboard("{End}");
		expect(portsTrigger).toHaveFocus();
		await user.keyboard("{ArrowRight}");
		const port8080 = await screen.findByRole("menuitem", { name: /8080/ });
		await user.keyboard("{Home}{ArrowDown}");
		expect(port8080).toHaveFocus();
		await user.keyboard("{Enter}");
		expect(onOpenPort).toHaveBeenCalledWith(
			expect.objectContaining({ port: 8080 }),
		);
	});
});
