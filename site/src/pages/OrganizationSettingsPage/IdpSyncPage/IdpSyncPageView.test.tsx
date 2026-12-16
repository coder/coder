import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockGroupSyncSettings } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./IdpSyncPageView.stories";

const { Default } = composeStories(stories);

describe("IdpSyncPageView", () => {
	it("requires typing the group name to confirm deleting a group mapping", async () => {
		const user = userEvent.setup();
		const onSubmitGroupSyncSettings = vi.fn();

		render(<Default onSubmitGroupSyncSettings={onSubmitGroupSyncSettings} />);

		const row = screen.getByRole("row", { name: /idp-group-1/ });
		await user.click(
			within(row).getByRole("button", {
				name: "Delete mapping for idp-group-1",
			}),
		);

		const dialog = await screen.findByRole("dialog", {
			name: "Delete group mapping",
		});
		expect(
			within(dialog).getByRole("button", { name: /^delete$/i }),
		).toBeDisabled();

		await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(onSubmitGroupSyncSettings).not.toHaveBeenCalled();

		await user.click(
			within(row).getByRole("button", {
				name: "Delete mapping for idp-group-1",
			}),
		);
		const confirmDialog = await screen.findByRole("dialog", {
			name: "Delete group mapping",
		});
		await user.type(
			within(confirmDialog).getByLabelText(
				"Name of the group mapping to delete",
			),
			"idp-group-1",
		);
		const confirmButton = within(confirmDialog).getByRole("button", {
			name: /^delete$/i,
		});
		expect(confirmButton).toBeEnabled();
		await user.click(confirmButton);

		const { "idp-group-1": _, ...remainingMapping } =
			MockGroupSyncSettings.mapping;
		await waitFor(() =>
			expect(onSubmitGroupSyncSettings).toHaveBeenCalledWith(
				{
					...MockGroupSyncSettings,
					mapping: remainingMapping,
				},
				expect.anything(),
			),
		);
	});
});
