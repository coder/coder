import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { UserDefaultWorkspaceSchedule } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { MockUserDefaultWorkspaceSchedule } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import UserWorkspaceSchedulePage from "./UserWorkspaceSchedulePage";

test("confirms a save that finishes after the page unmounts", async () => {
	vi.spyOn(API, "getUserDefaultWorkspaceSchedule").mockResolvedValue(
		MockUserDefaultWorkspaceSchedule,
	);
	let finishSave: (schedule: UserDefaultWorkspaceSchedule) => void = () => {};
	const update = vi
		.spyOn(API, "updateUserDefaultWorkspaceSchedule")
		.mockReturnValue(
			new Promise((resolve) => {
				finishSave = resolve;
			}),
		);
	const toastSuccess = vi.spyOn(toast, "success");
	const { unmount } = renderWithAuth(<UserWorkspaceSchedulePage />);

	await userEvent.click(
		await screen.findByRole("switch", { name: "Auto-stop" }),
	);
	await waitFor(() => expect(update).toHaveBeenCalledOnce(), {
		timeout: 3000,
	});
	unmount();
	finishSave(MockUserDefaultWorkspaceSchedule);

	await waitFor(() =>
		expect(toastSuccess).toHaveBeenCalledWith("Workspace schedule saved."),
	);
});
