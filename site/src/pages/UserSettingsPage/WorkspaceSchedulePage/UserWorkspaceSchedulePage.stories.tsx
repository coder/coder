import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { userDefaultWorkspaceScheduleKey } from "#/api/queries/settings";
import { workspacesKey } from "#/api/queries/workspaces";
import {
	MockUserDefaultWorkspaceSchedule,
	MockUserOwner,
	MockWorkspacesResponse,
	mockApiError,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import UserWorkspaceSchedulePage from "./UserWorkspaceSchedulePage";

const workspacesQuery = {
	key: workspacesKey({ q: "owner:me" }),
	data: MockWorkspacesResponse,
};

const meta = {
	title: "pages/UserSettingsPage/UserWorkspaceSchedulePage",
	component: UserWorkspaceSchedulePage,
	decorators: [withAuthProvider, withDashboardProvider],
	parameters: {
		user: MockUserOwner,
		queries: [
			workspacesQuery,
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
		],
	},
} satisfies Meta<typeof UserWorkspaceSchedulePage>;

export default meta;
type Story = StoryObj<typeof UserWorkspaceSchedulePage>;

export const ScheduleSet: Story = {};

export const NoDefault: Story = {
	parameters: {
		queries: [
			workspacesQuery,
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: { set: false, autostart_schedule: "", linked_workspace_ids: [] },
			},
		],
	},
};

export const TemplateDefaultAutostop: Story = {
	parameters: {
		queries: [
			workspacesQuery,
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: { ...MockUserDefaultWorkspaceSchedule, ttl_ms: undefined },
			},
		],
	},
};

export const AutostopOnly: Story = {
	parameters: {
		queries: [
			workspacesQuery,
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: { ...MockUserDefaultWorkspaceSchedule, autostart_schedule: "" },
			},
		],
	},
};

export const EditingTurnsOnAutostart: Story = {
	parameters: AutostopOnly.parameters,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			await canvas.findByRole("button", { name: "Saturday" }),
		);
	},
};

export const LoadError: Story = {
	parameters: { queries: [] },
	beforeEach: () => {
		spyOn(API, "getUserDefaultWorkspaceSchedule").mockRejectedValue(
			mockApiError({ message: "Failed to load the workspace schedule." }),
		);
	},
};
