import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { GroupSyncSettings } from "#/api/typesGenerated";
import { MockGroupSyncSettings } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./IdpSyncPageView.stories";

const { Default, RolesTab } = composeStories(stories);

describe("IdpSyncPageView", () => {
	it.each([
		{
			Story: Default,
			initialTab: "Group",
			nextTab: "Role",
			search: "?tab=roles",
		},
		{
			Story: RolesTab,
			initialTab: "Role",
			nextTab: "Group",
			search: "?tab=groups",
		},
	])(
		"selects $initialTab sync settings and links to $nextTab sync settings",
		async ({ Story, initialTab, nextTab, search }) => {
			const user = userEvent.setup();
			const { router } = render(<Story />);
			const activeTab = screen.getByRole("tab", {
				name: `${initialTab} sync settings`,
			});
			expect(activeTab).toHaveAttribute("aria-selected", "true");

			await user.click(
				screen.getByRole("tab", { name: `${nextTab} sync settings` }),
			);

			expect(router.state.location.search).toBe(search);
		},
	);

	it("keeps the canceled mapping and submits only the confirmed deletion", async () => {
		const user = userEvent.setup();
		const onSubmitGroupSyncSettings =
			vi.fn<(data: GroupSyncSettings) => void>();
		render(<Default onSubmitGroupSyncSettings={onSubmitGroupSyncSettings} />);

		await user.click(
			screen.getByRole("button", { name: "Delete mapping for idp-group-2" }),
		);
		await user.click(screen.getByRole("button", { name: "Cancel" }));
		expect(onSubmitGroupSyncSettings).not.toHaveBeenCalled();

		await user.click(
			screen.getByRole("button", { name: "Delete mapping for idp-group-1" }),
		);
		const dialog = within(
			screen.getByRole("dialog", { name: "Delete group mapping" }),
		);
		const input = dialog.getByLabelText("Name of the group mapping to delete");
		await user.type(input, "idp-group-2{Enter}");
		expect(onSubmitGroupSyncSettings).not.toHaveBeenCalled();

		await user.clear(input);
		await user.type(input, "idp-group-1");
		await user.click(dialog.getByRole("button", { name: "Delete" }));

		await waitFor(() =>
			expect(onSubmitGroupSyncSettings).toHaveBeenCalledExactlyOnceWith(
				{
					...MockGroupSyncSettings,
					mapping: {
						"idp-group-2": MockGroupSyncSettings.mapping["idp-group-2"],
					},
				},
				expect.anything(),
			),
		);
	});
});
