import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { Workspace } from "#/api/typesGenerated";
import {
	MockStoppedWorkspace,
	MockTemplate,
	MockWorkspace,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import {
	formValuesToAutostartRequest,
	formValuesToTTLRequest,
} from "./formToRequest";
import { scheduleToAutostart } from "./schedule";
import { ttlMsToAutostop } from "./ttl";
import type { WorkspaceScheduleFormValues } from "./WorkspaceScheduleForm";
import WorkspaceSchedulePage from "./WorkspaceSchedulePage";
import * as stories from "./WorkspaceSchedulePage.stories";

const validValues: WorkspaceScheduleFormValues = {
	autostartEnabled: true,
	sunday: false,
	monday: true,
	tuesday: true,
	wednesday: true,
	thursday: true,
	friday: true,
	saturday: false,
	startTime: "09:30",
	timezone: "Canada/Eastern",
	autostopEnabled: true,
	ttl: 120,
};

describe("WorkspaceSchedulePage", () => {
	describe("formValuesToAutostartRequest", () => {
		it.each([
			[
				// Empty case
				{
					autostartEnabled: false,
					sunday: false,
					monday: false,
					tuesday: false,
					wednesday: false,
					thursday: false,
					friday: false,
					saturday: false,
					startTime: "",
					timezone: "",
					autostopEnabled: false,
					ttl: 0,
				},
				{
					schedule: "",
				},
			],
			[
				// Single day
				{
					autostartEnabled: true,
					sunday: true,
					monday: false,
					tuesday: false,
					wednesday: false,
					thursday: false,
					friday: false,
					saturday: false,
					startTime: "16:20",
					timezone: "Canada/Eastern",
					autostopEnabled: true,
					ttl: 120,
				},
				{
					schedule: "CRON_TZ=Canada/Eastern 20 16 * * 0",
				},
			],
			[
				// Standard 1-5 case
				{
					autostartEnabled: true,
					sunday: false,
					monday: true,
					tuesday: true,
					wednesday: true,
					thursday: true,
					friday: true,
					saturday: false,
					startTime: "09:30",
					timezone: "America/Central",
					autostopEnabled: true,
					ttl: 120,
				},
				{
					schedule: "CRON_TZ=America/Central 30 09 * * 1-5",
				},
			],
			[
				// Everyday
				{
					autostartEnabled: true,
					sunday: true,
					monday: true,
					tuesday: true,
					wednesday: true,
					thursday: true,
					friday: true,
					saturday: true,
					startTime: "09:00",
					timezone: "",
					autostopEnabled: true,
					ttl: 60 * 8,
				},
				{
					schedule: "00 09 * * *",
				},
			],
			[
				// Mon, Wed, Fri Evenings
				{
					autostartEnabled: true,
					sunday: false,
					monday: true,
					tuesday: false,
					wednesday: true,
					thursday: false,
					friday: true,
					saturday: false,
					startTime: "16:20",
					timezone: "",
					autostopEnabled: true,
					ttl: 60 * 3,
				},
				{
					schedule: "20 16 * * 1,3,5",
				},
			],
		] as const)(
			"formValuesToAutostartRequest(%p) return %p",
			(values, request) => {
				expect(formValuesToAutostartRequest(values)).toEqual(request);
			},
		);
	});

	describe("formValuesToTTLRequest", () => {
		it.each([
			[
				// 0 case
				{
					...validValues,
					ttl: 0,
				},
				{
					ttl_ms: null,
				},
			],
			[
				// 2 Hours = 7.2e+12 case
				{
					...validValues,
					ttl: 2,
				},
				{
					ttl_ms: 7_200_000,
				},
			],
			[
				// 8 hours = 2.88e+13 case
				{
					...validValues,
					ttl: 8,
				},
				{
					ttl_ms: 28_800_000,
				},
			],
		] as const)("formValuesToTTLRequest(%p) returns %p", (values, request) => {
			expect(formValuesToTTLRequest(values)).toEqual(request);
		});
	});

	describe("scheduleToAutostart", () => {
		it.each([
			// Empty case
			[
				undefined,
				{
					autostartEnabled: false,
					sunday: false,
					monday: false,
					tuesday: false,
					wednesday: false,
					thursday: false,
					friday: false,
					saturday: false,
					startTime: "",
					timezone: "",
				},
			],

			// Basic case: 9:30 1-5 UTC
			[
				"CRON_TZ=UTC 30 9 * * 1-5",
				{
					autostartEnabled: true,
					sunday: false,
					monday: true,
					tuesday: true,
					wednesday: true,
					thursday: true,
					friday: true,
					saturday: false,
					startTime: "09:30",
					timezone: "UTC",
				},
			],

			// Complex case: 4:20 1 3-4 6 Canada/Eastern
			[
				"CRON_TZ=Canada/Eastern 20 16 * * 1,3-4,6",
				{
					autostartEnabled: true,
					sunday: false,
					monday: true,
					tuesday: false,
					wednesday: true,
					thursday: true,
					friday: false,
					saturday: true,
					startTime: "16:20",
					timezone: "Canada/Eastern",
				},
			],
		] as const)("scheduleToAutostart(%p) returns %p", (schedule, autostart) => {
			expect(scheduleToAutostart(schedule)).toEqual(autostart);
		});
	});

	describe("ttlMsToAutostop", () => {
		it.each([
			// empty case
			[undefined, { autostopEnabled: false, ttl: 0 }],
			// zero
			[0, { autostopEnabled: false, ttl: 0 }],
			// basic case
			[28_800_000, { autostopEnabled: true, ttl: 8 }],
		] as const)("ttlMsToAutostop(%p) returns %p", (ttlMs, autostop) => {
			expect(ttlMsToAutostop(ttlMs)).toEqual(autostop);
		});
	});

	describe("restart confirmation dialog", () => {
		const autostopDisabledWorkspace: Workspace = {
			...MockWorkspace,
			ttl_ms: 0,
		};

		const stoppedAutostopDisabledWorkspace: Workspace = {
			...MockStoppedWorkspace,
			ttl_ms: 0,
		};

		const { RegularWorkspace } = composeStories(stories);

		const renderSchedulePage = (workspace: Workspace) => {
			vi.spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(workspace);
			vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
			vi.spyOn(API, "putWorkspaceAutostart").mockResolvedValue();
			vi.spyOn(API, "putWorkspaceAutostop").mockResolvedValue();

			return renderWithAuth(<RegularWorkspace />, {
				route: `/@${workspace.owner_name}/${workspace.name}/settings/schedule`,
				path: "/:username/:workspace/settings",
				children: [{ path: "schedule", element: <WorkspaceSchedulePage /> }],
				extraRoutes: [
					{
						path: "/:username/:workspace",
						element: <div>Workspace Page</div>,
					},
				],
			});
		};

		afterEach(() => {
			vi.restoreAllMocks();
		});

		const enableAutostopAndOpenRestartDialog = async () => {
			const user = userEvent.setup();
			const restartSpy = vi.spyOn(API, "restartWorkspace").mockResolvedValue();
			const { router } = renderSchedulePage(autostopDisabledWorkspace);

			await user.click(await screen.findByLabelText("Enable autostop"));
			await user.click(screen.getByRole("button", { name: /save/i }));

			const dialog = await screen.findByRole("dialog", {
				name: "Restart workspace?",
			});
			return { user, restartSpy, router, dialog };
		};

		it("closes the restart dialog without restarting or navigating when Apply later is clicked", async () => {
			const { user, restartSpy, router, dialog } =
				await enableAutostopAndOpenRestartDialog();
			await user.click(
				within(dialog).getByRole("button", { name: /apply later/i }),
			);

			expect(API.putWorkspaceAutostop).toHaveBeenCalledWith(MockWorkspace.id, {
				ttl_ms: MockTemplate.default_ttl_ms,
			});
			const autostart = await screen.findByLabelText("Enable autostart");
			await user.click(autostart);
			expect(autostart).not.toBeChecked();
			expect(restartSpy).not.toHaveBeenCalled();
			expect(router.state.location.pathname).toBe(
				`/@${autostopDisabledWorkspace.owner_name}/${autostopDisabledWorkspace.name}/settings/schedule`,
			);
		});

		it("restarts the workspace and returns to its page when Restart is clicked", async () => {
			const { user, restartSpy, router, dialog } =
				await enableAutostopAndOpenRestartDialog();

			await user.click(within(dialog).getByRole("button", { name: "Restart" }));

			await waitFor(() =>
				expect(restartSpy).toHaveBeenCalledWith({
					workspace: autostopDisabledWorkspace,
				}),
			);
			expect(router.state.location.pathname).toBe(
				`/@${autostopDisabledWorkspace.owner_name}/${autostopDisabledWorkspace.name}`,
			);
		});

		const saveAndLeaveSchedule = async (
			workspace: Workspace,
			toggle: string,
		) => {
			const user = userEvent.setup();
			const { router } = renderSchedulePage(workspace);
			await user.click(await screen.findByLabelText(toggle));
			await user.click(screen.getByRole("button", { name: /save/i }));

			// The restart prompt can only open after the save mutation's onSuccess settles.
			await screen.findByText(
				`Schedule for workspace "${workspace.name}" updated successfully.`,
			);
			await user.click(screen.getByRole("button", { name: "Cancel" }));
			await waitFor(() =>
				expect(router.state.location.pathname).toBe(
					`/@${workspace.owner_name}/${workspace.name}`,
				),
			);
		};

		it("skips the restart dialog when disabling autostop", async () => {
			await saveAndLeaveSchedule(MockWorkspace, "Enable autostop");
			expect(API.putWorkspaceAutostop).toHaveBeenCalledWith(MockWorkspace.id, {
				ttl_ms: null,
			});
		});

		it("skips the restart dialog when enabling autostop on a stopped workspace", async () => {
			await saveAndLeaveSchedule(
				stoppedAutostopDisabledWorkspace,
				"Enable autostop",
			);
			expect(API.putWorkspaceAutostop).toHaveBeenCalledWith(
				stoppedAutostopDisabledWorkspace.id,
				{ ttl_ms: MockTemplate.default_ttl_ms },
			);
		});

		it("skips the restart dialog when changing only autostart", async () => {
			await saveAndLeaveSchedule(MockWorkspace, "Enable autostart");
			expect(API.putWorkspaceAutostart).toHaveBeenCalledWith(
				MockWorkspace.id,
				expect.objectContaining({ schedule: "" }),
			);
			expect(API.putWorkspaceAutostop).not.toHaveBeenCalled();
		});
	});
});
