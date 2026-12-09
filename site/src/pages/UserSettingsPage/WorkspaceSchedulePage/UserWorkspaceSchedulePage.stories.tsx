import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { userDefaultWorkspaceScheduleKey } from "#/api/queries/settings";
import { workspacesKey } from "#/api/queries/workspaces";
import {
	MockUserDefaultWorkspaceSchedule,
	MockUserOwner,
	MockWorkspace,
	mockApiError,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import UserWorkspaceSchedulePage from "./UserWorkspaceSchedulePage";

const mockPixelGardenWorkspace = {
	...MockWorkspace,
	id: "pixel-garden",
	name: "pixel-garden",
	ttl_ms: 12 * 60 * 60 * 1000,
};

const mockMyWorkspaces = {
	count: 2,
	workspaces: [MockWorkspace, mockPixelGardenWorkspace],
};

const meta = {
	title: "pages/UserSettingsPage/UserWorkspaceSchedulePage",
	component: UserWorkspaceSchedulePage,
	parameters: { user: MockUserOwner },
	decorators: [withAuthProvider, withDashboardProvider],
} satisfies Meta<typeof UserWorkspaceSchedulePage>;

export default meta;
type Story = StoryObj<typeof UserWorkspaceSchedulePage>;

const mockNoSchedule = {
	...MockUserDefaultWorkspaceSchedule,
	autostart_schedule: "",
	ttl_ms: undefined,
};

export const Default: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
		],
	},
};

export const NoSchedule: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: mockNoSchedule,
			},
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
		],
	},
};

export const NoWorkspaces: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
			{
				key: workspacesKey({ q: "owner:me" }),
				data: { count: 0, workspaces: [] },
			},
		],
	},
};

export const ExcludeWorkspaces: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: {
					...MockUserDefaultWorkspaceSchedule,
					apply_to_existing_workspaces: true,
					excluded_workspace_ids: [mockPixelGardenWorkspace.id],
				},
			},
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
		],
	},
};

export const ExcludeWorkspacesPicker: Story = {
	...ExcludeWorkspaces,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("button", { name: "Exclude workspaces" }),
		);
	},
};

export const AllWorkspacesExcluded: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: {
					...MockUserDefaultWorkspaceSchedule,
					apply_to_existing_workspaces: true,
					excluded_workspace_ids: [mockPixelGardenWorkspace.id],
				},
			},
			{
				key: workspacesKey({ q: "owner:me" }),
				data: { count: 1, workspaces: [mockPixelGardenWorkspace] },
			},
		],
	},
};

/** Auto-start on and auto-stop off, so one section is dimmed. */
export const AutostartOnly: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: { ...MockUserDefaultWorkspaceSchedule, ttl_ms: undefined },
			},
		],
	},
};

export const SaveError: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
		],
	},
	beforeEach: () => {
		spyOn(API, "updateUserDefaultWorkspaceSchedule").mockRejectedValue(
			mockApiError({ message: "Failed to save the default schedule." }),
		);
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("switch", { name: "Auto-stop" }));
		// Waits out the autosave delay so the screenshot shows the error.
		await canvas.findByText(
			"Failed to save the default schedule.",
			{},
			{ timeout: 3000 },
		);
	},
};

export const Loading: Story = {
	parameters: {
		queries: [
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
		],
	},
	beforeEach: () => {
		spyOn(API, "getUserDefaultWorkspaceSchedule").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadError: Story = {
	parameters: {
		queries: [
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
		],
	},
	beforeEach: () => {
		spyOn(API, "getUserDefaultWorkspaceSchedule").mockRejectedValue(
			mockApiError({ message: "Failed to load the default schedule." }),
		);
	},
};

export const WorkspacesLoadError: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: {
					...MockUserDefaultWorkspaceSchedule,
					apply_to_existing_workspaces: true,
				},
			},
		],
	},
	beforeEach: () => {
		spyOn(API, "getWorkspaces").mockRejectedValue(
			mockApiError({ message: "Failed to load your workspaces." }),
		);
	},
};
