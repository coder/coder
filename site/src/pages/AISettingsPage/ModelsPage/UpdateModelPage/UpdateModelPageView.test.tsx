import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { renderWithRouter } from "#/testHelpers/renderHelpers";
import { mockGPT5 } from "../testFixtures";
import * as stories from "./UpdateModelPageView.stories";

const { CreateOnlyUser, DeleteOnlyUser, ReadOnlyUser, UpdateOnlyUser } =
	composeStories(stories);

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

		const identifier = screen.getByLabelText(/model identifier/i);
		await user.type(identifier, "-edited");
		expect(identifier).toHaveValue(mockGPT5.model);

		await user.click(screen.getByRole("button", { name: /model actions/i }));
		await user.click(
			await screen.findByRole("menuitem", { name: /duplicate model/i }),
		);

		expect(onDuplicate).toHaveBeenCalledTimes(1);
	});

	it.each([
		{ View: DeleteOnlyUser, role: "a delete-only user" },
		{ View: ReadOnlyUser, role: "a read-only user" },
	])("prevents $role from editing the model identifier", async ({ View }) => {
		const user = userEvent.setup();
		renderUpdateModelPageView(<View />);
		const identifier = screen.getByLabelText(/model identifier/i);
		await user.type(identifier, "-edited");
		expect(identifier).toHaveValue(mockGPT5.model);
	});

	it("allows a delete-only user to delete the model only after confirmation", async () => {
		const user = userEvent.setup();
		const onDeleteModel = vi.fn(async () => undefined);
		renderUpdateModelPageView(<DeleteOnlyUser onDeleteModel={onDeleteModel} />);
		await user.click(screen.getByRole("button", { name: /model actions/i }));
		await user.click(await screen.findByRole("menuitem", { name: /delete/i }));
		const confirm = await screen.findByRole("button", { name: "Delete model" });
		expect(onDeleteModel).not.toHaveBeenCalled();
		await user.click(confirm);
		await waitFor(() =>
			expect(onDeleteModel).toHaveBeenCalledExactlyOnceWith(mockGPT5.id),
		);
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

		await user.type(screen.getByLabelText(/model identifier/i), "-edited");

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
				expect.objectContaining({
					model: `${mockGPT5.model}-edited`,
					display_name: "Updated model",
				}),
			),
		);
		expect(onUpdateModel).toHaveBeenCalledTimes(1);
	});
});
