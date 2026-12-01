import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Workspace } from "#/api/typesGenerated";
import { MockWorkspace } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";

const initialValues = {
	autostartEnabled: false,
	sunday: false,
	monday: true,
	tuesday: true,
	wednesday: true,
	thursday: true,
	friday: true,
	saturday: false,
	startTime: "09:00",
	timezone: "Europe/Berlin",
	autostopEnabled: false,
	ttl: 8,
};

const workspaces: Workspace[] = [
	{ ...MockWorkspace, id: "ws-1", name: "gpu-training" },
	{ ...MockWorkspace, id: "ws-2", name: "legacy-api" },
];

const renderForm = () => {
	const onSubmit = vi.fn();
	renderComponent(
		<UserWorkspaceScheduleForm
			initialValues={initialValues}
			workspaces={workspaces}
			isSubmitting={false}
			submitError={undefined}
			onSubmit={onSubmit}
		/>,
	);
	return { onSubmit, user: userEvent.setup() };
};

describe("UserWorkspaceScheduleForm", () => {
	it("turns autostart on when a day changes while it is off", async () => {
		const { onSubmit, user } = renderForm();

		await user.click(screen.getByRole("button", { name: "Saturday" }));
		await user.click(screen.getByRole("button", { name: "Save" }));

		expect(onSubmit).toHaveBeenCalledWith({
			autostart_schedule: "CRON_TZ=Europe/Berlin 00 09 * * 1,2,3,4,5,6",
			ttl_ms: null,
			apply_to_existing_workspaces: false,
			excluded_workspace_ids: [],
		});
	});

	it("sends the excluded workspaces when applying to existing workspaces", async () => {
		const { onSubmit, user } = renderForm();

		await user.click(
			screen.getByRole("checkbox", {
				name: "Also apply to my existing workspaces",
			}),
		);
		await user.click(
			screen.getByRole("button", { name: "Exclude workspaces" }),
		);
		await user.click(
			await screen.findByRole("option", { name: /gpu-training/ }),
		);
		await user.keyboard("{Escape}");

		await user.click(screen.getByRole("button", { name: "Save" }));

		expect(onSubmit).toHaveBeenCalledWith(
			expect.objectContaining({
				apply_to_existing_workspaces: true,
				excluded_workspace_ids: ["ws-1"],
			}),
		);
	});
});
