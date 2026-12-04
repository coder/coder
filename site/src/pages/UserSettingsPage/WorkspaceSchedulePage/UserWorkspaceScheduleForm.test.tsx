import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { UserDefaultWorkspaceSchedule } from "#/api/typesGenerated";
import { MockWorkspace } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { getPreferredTimezone } from "#/utils/timeZones";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";

const eightHours = 8 * 60 * 60 * 1000;
const mockOtherWorkspace = { ...MockWorkspace, id: "other-id", name: "other" };

const renderForm = (schedule: Partial<UserDefaultWorkspaceSchedule> = {}) => {
	const onSubmit = vi.fn();
	renderComponent(
		<UserWorkspaceScheduleForm
			schedule={{ autostart_schedule: "", ...schedule }}
			workspaces={[MockWorkspace, mockOtherWorkspace]}
			now={new Date("2026-01-15T12:00:00Z")}
			isSubmitting={false}
			submitError={undefined}
			onSubmit={onSubmit}
		/>,
	);
	return onSubmit;
};

const save = () =>
	userEvent.click(screen.getByRole("button", { name: "Save" }));

const saveRequest = async (onSubmit: ReturnType<typeof vi.fn>) => {
	await save();
	await waitFor(() => expect(onSubmit).toHaveBeenCalled());
	return onSubmit.mock.calls[0][0];
};

test("turning on auto-start saves 9:00 AM on weekdays in the browser timezone", async () => {
	const onSubmit = renderForm();
	await userEvent.click(screen.getByRole("switch", { name: "Auto-start" }));
	expect(await saveRequest(onSubmit)).toEqual({
		autostart_schedule: `CRON_TZ=${getPreferredTimezone()} 00 09 * * 1-5`,
		ttl_ms: undefined,
	});
});

test("editing a switched-off section turns it on", async () => {
	const onSubmit = renderForm();
	await userEvent.click(screen.getByRole("button", { name: "Saturday" }));
	expect((await saveRequest(onSubmit)).autostart_schedule).toBe(
		`CRON_TZ=${getPreferredTimezone()} 00 09 * * 1,2,3,4,5,6`,
	);
});

test("does not save auto-start without a day", async () => {
	const onSubmit = renderForm({ autostart_schedule: "CRON_TZ=UTC 0 9 * * 1" });
	await userEvent.click(screen.getByRole("button", { name: "Monday" }));
	await save();
	await waitFor(() =>
		expect(
			screen.getByRole("group", { name: "Days of week" }),
		).toHaveAccessibleDescription("Select at least one day."),
	);
	expect(onSubmit).not.toHaveBeenCalled();
});

test("turning off auto-stop saves no TTL", async () => {
	const onSubmit = renderForm({ ttl_ms: eightHours });
	await userEvent.click(screen.getByRole("switch", { name: "Auto-stop" }));
	expect(await saveRequest(onSubmit)).toEqual({
		autostart_schedule: "",
		ttl_ms: undefined,
	});
});

const applyExcluding = async (...names: RegExp[]) => {
	await userEvent.click(
		screen.getByRole("checkbox", { name: "Apply to my existing workspaces" }),
	);
	for (const name of names) {
		await userEvent.click(
			screen.getByRole("button", { name: "Exclude workspaces" }),
		);
		await userEvent.click(screen.getByRole("option", { name }));
	}
};

test("applies the schedule to existing workspaces except the excluded ones", async () => {
	const onSubmit = renderForm({ ttl_ms: eightHours });
	await applyExcluding(/^other/);
	expect(await saveRequest(onSubmit)).toEqual({
		autostart_schedule: "",
		ttl_ms: eightHours,
		apply_to_existing_workspaces: true,
		excluded_workspace_ids: [mockOtherWorkspace.id],
	});
});

test("does not apply when every workspace is excluded", async () => {
	const onSubmit = renderForm({ ttl_ms: eightHours });
	await applyExcluding(/^other/, new RegExp(`^${MockWorkspace.name}`));
	await save();
	await waitFor(() =>
		expect(
			screen.getByRole("button", { name: "Exclude workspaces" }),
		).toHaveAccessibleDescription(/All workspaces are excluded/),
	);
	expect(onSubmit).not.toHaveBeenCalled();
});
