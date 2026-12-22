import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import {
	assignableRole,
	MockUserAdminRole,
	MockUserMember,
	mockApiError,
} from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { UserActionDialogs } from "./UserActionDialogs";

const renderEditRoles = () => {
	const updateRoles = vi
		.spyOn(API, "updateUserRoles")
		.mockResolvedValue(MockUserMember);
	const user = userEvent.setup();
	render(
		<UserActionDialogs
			action={{ type: "editRoles", user: MockUserMember }}
			onClose={vi.fn()}
		/>,
	);

	const dialog = within(screen.getByRole("dialog", { name: "Edit roles" }));
	return { dialog, updateRoles, user };
};

it("submits the selected role for the user after assignable roles load", async () => {
	vi.spyOn(API, "getRoles").mockResolvedValue([
		assignableRole(MockUserAdminRole, true),
	]);
	const { dialog, updateRoles, user } = renderEditRoles();

	await user.click(
		await dialog.findByRole("checkbox", { name: /^User Admin/ }),
	);
	await user.click(dialog.getByRole("button", { name: "Confirm" }));

	await waitFor(() => {
		expect(updateRoles).toHaveBeenCalledExactlyOnceWith(
			[MockUserAdminRole.name],
			MockUserMember.id,
		);
	});
});

it("prevents submitting role changes after loading assignable roles fails", async () => {
	const message = "Failed to fetch assignable roles.";
	vi.spyOn(API, "getRoles").mockRejectedValue(mockApiError({ message }));
	const { dialog, updateRoles, user } = renderEditRoles();

	await dialog.findByText(message);
	const confirm = dialog.getByRole("button", { name: "Confirm" });
	await user.click(confirm);
	expect(updateRoles).not.toHaveBeenCalled();
	expect(confirm).toBeDisabled();
});
