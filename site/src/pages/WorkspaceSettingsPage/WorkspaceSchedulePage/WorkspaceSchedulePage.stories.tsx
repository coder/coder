import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, spyOn, userEvent, waitFor, within } from "storybook/test";
import {
	reactRouterOutlet,
	reactRouterParameters,
} from "storybook-addon-remix-react-router";
import { API } from "#/api/api";
import { userDefaultWorkspaceScheduleKey } from "#/api/queries/settings";
import { templateByNameKey } from "#/api/queries/templates";
import { workspaceByOwnerAndNameKey } from "#/api/queries/workspaces";
import type {
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import type { WorkspacePermissions } from "#/modules/workspaces/permissions";
import {
	MockPrebuiltWorkspace,
	MockTemplate,
	MockUserDefaultWorkspaceSchedule,
	MockUserOwner,
	MockWorkspace,
	MockWorkspaceBuild,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
	withToaster,
} from "#/testHelpers/storybook";
import { WorkspaceSettingsLayout } from "../WorkspaceSettingsLayout";
import WorkspaceSchedulePage from "./WorkspaceSchedulePage";

const meta = {
	title: "pages/WorkspaceSchedulePage",
	component: WorkspaceSettingsLayout,
	decorators: [withToaster, withAuthProvider, withDashboardProvider],
	parameters: {
		layout: "fullscreen",
		user: MockUserOwner,
	},
	beforeEach: () => {
		spyOn(API, "putWorkspaceAutostart").mockResolvedValue();
		spyOn(API, "putWorkspaceAutostop").mockResolvedValue();
	},
} satisfies Meta<typeof WorkspaceSchedulePage>;

export default meta;
type Story = StoryObj<typeof WorkspaceSchedulePage>;

export const RegularWorkspace: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(MockWorkspace),
		queries: workspaceQueries(MockWorkspace),
	},
};

export const FollowingAccountDefault: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(MockWorkspace),
		queries: workspaceQueries(MockWorkspace, {
			...MockUserDefaultWorkspaceSchedule,
			linked_workspace_ids: [MockWorkspace.id],
		}),
	},
};

export const NoAccountDefault: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(MockWorkspace),
		queries: workspaceQueries(MockWorkspace, {
			set: false,
			autostart_schedule: "",
			linked_workspace_ids: [],
		}),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const link = await canvas.findByRole("link", {
			name: "Save a default in your account settings",
		});
		await expect(link).toHaveAttribute("href", "/settings/workspace-schedule");
	},
};

export const PrebuiltWorkspace: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(MockPrebuiltWorkspace),
		queries: workspaceQueries(MockPrebuiltWorkspace),
	},
};

const autostopDisabledWorkspace: Workspace = { ...MockWorkspace, ttl_ms: 0 };

export const EnablingAutostopUsesTemplateDefault: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(autostopDisabledWorkspace),
		queries: workspaceQueries(autostopDisabledWorkspace),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const user = userEvent.setup();
		const autostopToggle = await canvas.findByLabelText("Enable autostop");
		await user.click(autostopToggle);
	},
};

export const EnablingAutostopShowsRestartDialog: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(autostopDisabledWorkspace),
		queries: workspaceQueries(autostopDisabledWorkspace),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(
			autostopDisabledWorkspace,
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const user = userEvent.setup();
		await user.click(await canvas.findByLabelText("Enable autostop"));
		await user.click(await canvas.findByRole("button", { name: /save/i }));
		await body.findByText(
			`Schedule for workspace "${MockWorkspace.name}" updated successfully.`,
		);
		await body.findByText("Restart workspace?");
	},
};

export const ApplyLaterKeepsUserOnSchedulePage: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(autostopDisabledWorkspace),
		queries: workspaceQueries(autostopDisabledWorkspace),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(
			autostopDisabledWorkspace,
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const user = userEvent.setup();
		const restartSpy = spyOn(API, "restartWorkspace");
		await user.click(await canvas.findByLabelText("Enable autostop"));
		await user.click(await canvas.findByRole("button", { name: /save/i }));
		await body.findByText("Restart workspace?");
		await user.click(await body.findByRole("button", { name: /apply later/i }));
		// The dialog closes without restarting or leaving the schedule page.
		await waitFor(() =>
			expect(body.queryByText("Restart workspace?")).not.toBeInTheDocument(),
		);
		expect(restartSpy).not.toHaveBeenCalled();
		await canvas.findByLabelText("Enable autostop");
	},
};

export const ChangingAutostopValueShowsRestartDialog: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(MockWorkspace),
		queries: workspaceQueries(MockWorkspace),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(MockWorkspace);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const user = userEvent.setup();
		await user.click(await canvas.findByLabelText("Time until shutdown"));
		await user.click(await body.findByRole("option", { name: "4" }));
		await user.click(await canvas.findByRole("button", { name: /save/i }));
		await body.findByText(
			`Schedule for workspace "${MockWorkspace.name}" updated successfully.`,
		);
		await body.findByText("Restart workspace?");
	},
};

export const DisablingAutostopSkipsRestartDialog: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(MockWorkspace),
		queries: workspaceQueries(MockWorkspace),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(MockWorkspace);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const user = userEvent.setup();
		// MockWorkspace has autostop enabled, so clicking the toggle disables it.
		await user.click(await canvas.findByLabelText("Enable autostop"));
		await user.click(await canvas.findByRole("button", { name: /save/i }));
		await body.findByText(
			`Schedule for workspace "${MockWorkspace.name}" updated successfully.`,
		);
		expect(body.queryByText("Restart workspace?")).not.toBeInTheDocument();
	},
};

const stoppedAutostopDisabledWorkspace: Workspace = {
	...autostopDisabledWorkspace,
	latest_build: { ...MockWorkspaceBuild, status: "stopped" },
};

export const EnablingAutostopWhileStoppedSkipsDialog: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(stoppedAutostopDisabledWorkspace),
		queries: workspaceQueries(stoppedAutostopDisabledWorkspace),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(
			stoppedAutostopDisabledWorkspace,
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const user = userEvent.setup();
		await user.click(await canvas.findByLabelText("Enable autostop"));
		await user.click(await canvas.findByRole("button", { name: /save/i }));
		await body.findByText(
			`Schedule for workspace "${MockWorkspace.name}" updated successfully.`,
		);
		expect(body.queryByText("Restart workspace?")).not.toBeInTheDocument();
	},
};

export const ChangingOnlyAutostartSkipsDialog: Story = {
	parameters: {
		reactRouter: workspaceRouterParameters(MockWorkspace),
		queries: workspaceQueries(MockWorkspace),
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaceByOwnerAndName").mockResolvedValue(MockWorkspace);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(document.body);
		const user = userEvent.setup();
		await user.click(await canvas.findByLabelText("Enable autostart"));
		await user.click(await canvas.findByRole("button", { name: /save/i }));
		await body.findByText(
			`Schedule for workspace "${MockWorkspace.name}" updated successfully.`,
		);
		expect(body.queryByText("Restart workspace?")).not.toBeInTheDocument();
	},
};

function workspaceRouterParameters(workspace: Workspace) {
	return reactRouterParameters({
		location: {
			pathParams: {
				username: `@${workspace.owner_name}`,
				workspace: workspace.name,
			},
		},
		routing: reactRouterOutlet(
			{
				path: "/:username/:workspace/settings/schedule",
			},
			<WorkspaceSchedulePage />,
		),
	});
}

function workspaceQueries(
	workspace: Workspace,
	accountDefault: UserDefaultWorkspaceSchedule = MockUserDefaultWorkspaceSchedule,
) {
	return [
		{
			key: userDefaultWorkspaceScheduleKey(workspace.owner_id),
			data: accountDefault,
		},
		{
			key: workspaceByOwnerAndNameKey(workspace.owner_name, workspace.name),
			data: workspace,
		},
		{
			key: ["workspaces", workspace.id, "permissions"],
			data: {
				readWorkspace: true,
				shareWorkspace: true,
				updateWorkspace: true,
				updateWorkspaceVersion: true,
				deleteFailedWorkspace: true,
			} satisfies WorkspacePermissions,
		},
		{
			key: templateByNameKey(
				MockWorkspace.organization_id,
				MockWorkspace.template_name,
			),
			data: MockTemplate,
		},
	];
}
