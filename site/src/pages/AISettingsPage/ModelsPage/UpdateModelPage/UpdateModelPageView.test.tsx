import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { mockGPT5 } from "../testFixtures";
import * as stories from "./UpdateModelPageView.stories";

const { CreateOnlyUser, UpdateOnlyUser } = composeStories(stories);

const renderUpdateModelPageView = (element: React.ReactNode) => {
	const path = `/ai/settings/models/${mockGPT5.id}`;
	renderWithRouter(
		createMemoryRouter([{ path, element }], { initialEntries: [path] }),
	);
};

describe("UpdateModelPageView", () => {
	it("disables editing and invokes onDuplicate for a create-only user", async () => {
		const user = userEvent.setup();
		const onDuplicate = vi.fn();
		renderUpdateModelPageView(<CreateOnlyUser onDuplicate={onDuplicate} />);

		expect(screen.getByLabelText(/model identifier/i)).toBeDisabled();
		expect(
			screen.queryByRole("button", { name: /^update model$/i }),
		).toBeNull();
		expect(screen.queryByRole("switch", { name: /model enabled/i })).toBeNull();

		await user.click(screen.getByRole("button", { name: /model actions/i }));
		const menu = await screen.findByRole("menu");
		expect(
			within(menu).queryByRole("menuitem", { name: /delete/i }),
		).toBeNull();
		await user.click(
			within(menu).getByRole("menuitem", { name: /duplicate model/i }),
		);

		expect(onDuplicate).toHaveBeenCalledTimes(1);
	});

	it("toggles enabled state and submits updates for an update-only user", async () => {
		const user = userEvent.setup();
		const onToggleEnabled = vi.fn();
		const onUpdateModel = vi.fn(async () => undefined);
		renderUpdateModelPageView(
			<UpdateOnlyUser
				onToggleEnabled={onToggleEnabled}
				onUpdateModel={onUpdateModel}
			/>,
		);

		expect(screen.getByLabelText(/model identifier/i)).toBeEnabled();
		expect(screen.queryByRole("button", { name: /model actions/i })).toBeNull();

		await user.click(screen.getByRole("switch", { name: /model enabled/i }));
		expect(onToggleEnabled).toHaveBeenCalledTimes(1);
		expect(onToggleEnabled).toHaveBeenCalledWith(false);

		const displayName = screen.getByLabelText(/display name/i);
		await user.clear(displayName);
		await user.type(displayName, "Updated model");
		await user.click(screen.getByRole("button", { name: /^update model$/i }));

		await waitFor(() =>
			expect(onUpdateModel).toHaveBeenCalledWith(
				mockGPT5.id,
				expect.objectContaining({ display_name: "Updated model" }),
			),
		);
		expect(onUpdateModel).toHaveBeenCalledTimes(1);
	});
});
