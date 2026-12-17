import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import { MockUserMember, mockApiError } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { UserActionDialogs } from "./UserActionDialogs";

it("prevents submitting role changes after loading assignable roles fails", async () => {
	const message = "Failed to fetch assignable roles.";
	vi.spyOn(API, "getRoles").mockRejectedValue(mockApiError({ message }));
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
	await dialog.findByText(message);
	const confirm = dialog.getByRole("button", { name: "Confirm" });
	await user.click(confirm);
	expect(updateRoles).not.toHaveBeenCalled();
	expect(confirm).toBeDisabled();
});
