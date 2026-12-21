import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import {
	MockAuthMethodsPasswordOnly,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import * as stories from "./CreateUserPage.stories";

const { ShowsServiceAccountSuccessNotificationOnSubmit } =
	composeStories(stories);

describe("CreateUserPage", () => {
	it("submits service_account: true and navigates back after creating a service account", async () => {
		vi.spyOn(API, "getAuthMethods").mockResolvedValue(
			MockAuthMethodsPasswordOnly,
		);
		vi.spyOn(API, "getRoles").mockResolvedValue([]);
		const createUserSpy = vi.spyOn(API, "createUser").mockResolvedValue({
			...MockUserMember,
			username: "someuser",
			is_service_account: true,
		});

		const user = userEvent.setup();
		const { router } = renderWithAuth(
			<ShowsServiceAccountSuccessNotificationOnSubmit />,
			{
				route: "/deployment/users/create",
				path: "/deployment/users/create",
				extraRoutes: [
					{
						path: "/deployment/users",
						element: <div>Users list</div>,
					},
				],
			},
		);

		await user.type(await screen.findByLabelText(/username/i), "someuser");
		const loginType = screen.getByRole("combobox", { name: "Login type *" });
		await user.click(loginType);
		await user.click(
			await screen.findByRole("option", { name: /service account/i }),
		);
		await waitFor(() => expect(loginType).toHaveFocus());
		await user.click(screen.getByRole("button", { name: /save/i }));

		await waitFor(() => {
			expect(createUserSpy).toHaveBeenCalledWith(
				expect.objectContaining({
					username: "someuser",
					service_account: true,
					login_type: "none",
				}),
			);
		});
		await waitFor(() => {
			expect(router.state.location.pathname).toBe("/deployment/users");
		});
	});
});
