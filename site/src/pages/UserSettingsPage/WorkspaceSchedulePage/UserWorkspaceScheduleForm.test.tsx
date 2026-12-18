import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Mock } from "vitest";
import type {
	UpdateUserDefaultWorkspaceScheduleRequest,
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import { MockWorkspace } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { getPreferredTimezone } from "#/utils/timeZones";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";

const eightHours = 8 * 60 * 60 * 1000;

type OnSave = (request: UpdateUserDefaultWorkspaceScheduleRequest) => void;
const mockOtherWorkspace = { ...MockWorkspace, id: "other-id", name: "other" };

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
});

const renderForm = (
	schedule: Partial<UserDefaultWorkspaceSchedule> = {},
	workspaces: readonly Workspace[] = [MockWorkspace, mockOtherWorkspace],
) => {
	const onSave = vi.fn<OnSave>();
	renderComponent(
		<UserWorkspaceScheduleForm
			initialSchedule={{ autostart_schedule: "", ...schedule }}
			workspaces={workspaces}
			now={new Date("2026-01-15T12:00:00Z")}
			saveError={undefined}
			onSave={onSave}
		/>,
	);
	return {
		onSave,
		user: userEvent.setup({ advanceTimers: vi.advanceTimersByTime }),
	};
};

/** Waits out the autosave delay and returns the only request it sent. */
const savedRequest = async (onSave: Mock<OnSave>) => {
	await vi.runAllTimersAsync();
	expect(onSave).toHaveBeenCalledOnce();
	return onSave.mock.calls[0][0];
};

test("turning on auto-start saves 9:00 AM on weekdays in the browser timezone", async () => {
	const { onSave, user } = renderForm();
	await user.click(screen.getByRole("switch", { name: "Auto-start" }));
	expect(await savedRequest(onSave)).toEqual({
		autostart_schedule: `CRON_TZ=${getPreferredTimezone()} 00 09 * * 1-5`,
		ttl_ms: undefined,
	});
});

test("quick edits to a switched-off section turn it on and save once", async () => {
	const { onSave, user } = renderForm();
	await user.click(screen.getByRole("button", { name: "Saturday" }));
	await user.click(screen.getByRole("button", { name: "Sunday" }));
	expect((await savedRequest(onSave)).autostart_schedule).toBe(
		`CRON_TZ=${getPreferredTimezone()} 00 09 * * *`,
	);
});

test("does not save auto-start without a day", async () => {
	const { onSave, user } = renderForm({
		autostart_schedule: "CRON_TZ=UTC 0 9 * * 1",
	});
	await user.click(screen.getByRole("button", { name: "Monday" }));
	await vi.runAllTimersAsync();
	expect(
		screen.getByRole("group", { name: "Days of week" }),
	).toHaveAccessibleDescription("Select at least one day.");
	expect(onSave).not.toHaveBeenCalled();
});

test("turning off auto-stop saves no TTL", async () => {
	const { onSave, user } = renderForm({ ttl_ms: eightHours });
	await user.click(screen.getByRole("switch", { name: "Auto-stop" }));
	expect(await savedRequest(onSave)).toEqual({
		autostart_schedule: "",
		ttl_ms: undefined,
	});
});

const exclude = async (
	user: ReturnType<typeof userEvent.setup>,
	name: RegExp,
) => {
	await user.click(screen.getByRole("button", { name: "Exclude workspaces" }));
	await user.click(screen.getByRole("option", { name }));
};

test("exclusions picked before the scope option are saved with its first apply", async () => {
	const { onSave, user } = renderForm({ ttl_ms: eightHours });
	await exclude(user, /^other/);
	expect(await savedRequest(onSave)).toEqual({
		autostart_schedule: "",
		ttl_ms: eightHours,
		excluded_workspace_ids: [mockOtherWorkspace.id],
	});

	await user.click(
		screen.getByRole("checkbox", { name: "Apply to my existing workspaces" }),
	);
	await vi.runAllTimersAsync();
	expect(onSave).toHaveBeenCalledTimes(2);
	expect(onSave.mock.calls[1][0]).toEqual({
		autostart_schedule: "",
		ttl_ms: eightHours,
		apply_to_existing_workspaces: true,
		excluded_workspace_ids: [mockOtherWorkspace.id],
	});
});

test("does not save when every workspace is excluded", async () => {
	const { onSave, user } = renderForm({
		apply_to_existing_workspaces: true,
		excluded_workspace_ids: [mockOtherWorkspace.id],
	});
	await exclude(user, new RegExp(`^${MockWorkspace.name}`));
	await vi.runAllTimersAsync();
	expect(
		screen.getByRole("button", { name: "Exclude workspaces" }),
	).toHaveAccessibleDescription(/All workspaces are excluded/);
	expect(onSave).not.toHaveBeenCalled();
});

test("a saved scope option stays visible while toggled without workspaces", async () => {
	const { user } = renderForm({ apply_to_existing_workspaces: true }, []);
	const checkbox = screen.getByRole("checkbox", {
		name: "Apply to my existing workspaces",
	});
	await user.click(checkbox);
	expect(checkbox).not.toBeChecked();
	await user.click(checkbox);
	expect(checkbox).toBeChecked();
});
