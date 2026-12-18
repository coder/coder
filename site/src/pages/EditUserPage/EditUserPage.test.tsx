import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import { MockUserMember } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import * as stories from "./EditUserPage.stories";

const { Ready } = composeStories(stories);

describe("EditUserPage", () => {
	it("deletes the user after confirmation and navigates back to users", async () => {
		vi.spyOn(API, "getUser").mockResolvedValue(MockUserMember);
		const deleteUserSpy = vi
			.spyOn(API, "deleteUser")
			.mockResolvedValue(undefined);

		const user = userEvent.setup();
		const { router } = renderWithAuth(<Ready />, {
			route: `/deployment/users/${MockUserMember.username}`,
			path: "/deployment/users/:user",
			extraRoutes: [
				{
					path: "/deployment/users",
					element: <div>Users list</div>,
				},
			],
		});

		await user.click(await screen.findByRole("button", { name: /open menu/i }));
		await user.click(await screen.findByRole("menuitem", { name: "Delete…" }));

		const dialog = await screen.findByRole("dialog");
		expect(
			within(dialog).getByRole("button", { name: "Delete" }),
		).toBeDisabled();
		await user.type(
			within(dialog).getByLabelText("Name of the user to delete"),
			MockUserMember.username,
		);
		await user.click(within(dialog).getByRole("button", { name: "Delete" }));

		await waitFor(() => {
			expect(deleteUserSpy).toHaveBeenCalledWith(MockUserMember.id);
		});
		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/deployment/users");
		});
	});
});
