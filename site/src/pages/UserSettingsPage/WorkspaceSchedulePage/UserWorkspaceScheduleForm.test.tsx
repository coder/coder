import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	MockUserDefaultWorkspaceSchedule,
	MockWorkspacesResponse,
} from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";

const renderForm = () => {
	const onSubmit = vi.fn();
	renderComponent(
		<UserWorkspaceScheduleForm
			schedule={MockUserDefaultWorkspaceSchedule}
			workspaces={MockWorkspacesResponse.workspaces.slice(0, 3)}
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

		await user.click(screen.getByRole("switch", { name: "Enable autostart" }));
		await user.click(screen.getByRole("button", { name: "Saturday" }));
		await user.click(screen.getByRole("button", { name: "Save" }));

		await vi.waitFor(() =>
			expect(onSubmit).toHaveBeenCalledWith(
				{
					autostart_schedule: "CRON_TZ=UTC 00 09 * * 1,2,3,4,5,6",
					ttl_ms: 8 * 60 * 60 * 1000,
				},
				expect.anything(),
			),
		);
	});

	it("leaves the TTL unset when autostop is off", async () => {
		const { onSubmit, user } = renderForm();

		await user.click(screen.getByRole("switch", { name: "Enable autostop" }));
		await user.click(screen.getByRole("button", { name: "Save" }));

		await vi.waitFor(() =>
			expect(onSubmit).toHaveBeenCalledWith(
				{
					autostart_schedule: "CRON_TZ=UTC 00 09 * * 1-5",
					ttl_ms: undefined,
				},
				expect.anything(),
			),
		);
	});

	it("applies the schedule to existing workspaces once", async () => {
		const { onSubmit, user } = renderForm();
		onSubmit.mockImplementation((_request, { onSuccess }) => onSuccess());
		const scope = screen.getByRole("checkbox", { name: /Apply this schedule/ });

		await user.click(scope);
		await user.click(screen.getByRole("button", { name: "Save" }));

		await vi.waitFor(() =>
			expect(onSubmit).toHaveBeenCalledWith(
				expect.objectContaining({ apply_to_existing_workspaces: true }),
				expect.anything(),
			),
		);
		expect(scope).not.toBeChecked();
	});

	it("sends the excluded workspaces when applying to existing ones", async () => {
		const { onSubmit, user } = renderForm();

		await user.click(
			screen.getByRole("checkbox", { name: /Apply this schedule/ }),
		);
		await user.click(screen.getByRole("button", { name: "Add workspaces" }));
		await user.click(
			await screen.findByRole("option", { name: /test-workspace2/ }),
		);
		await user.keyboard("{Escape}");
		await user.click(screen.getByRole("button", { name: "Save" }));

		await vi.waitFor(() =>
			expect(onSubmit).toHaveBeenCalledWith(
				expect.objectContaining({
					apply_to_existing_workspaces: true,
					excluded_workspace_ids: ["2"],
				}),
				expect.anything(),
			),
		);
	});

	it("drops a removed workspace from the exclusions", async () => {
		const { onSubmit, user } = renderForm();

		await user.click(
			screen.getByRole("checkbox", { name: /Apply this schedule/ }),
		);
		await user.click(screen.getByRole("button", { name: "Add workspaces" }));
		await user.click(await screen.findByRole("option", { name: /workspace1/ }));
		await user.click(screen.getByRole("option", { name: /workspace2/ }));
		await user.keyboard("{Escape}");
		await user.click(
			screen.getByRole("button", { name: "Remove test-workspace1" }),
		);
		await user.click(screen.getByRole("button", { name: "Save" }));

		await vi.waitFor(() =>
			expect(onSubmit).toHaveBeenCalledWith(
				expect.objectContaining({ excluded_workspace_ids: ["2"] }),
				expect.anything(),
			),
		);
	});
});
