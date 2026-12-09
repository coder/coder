import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn, userEvent, within } from "storybook/test";
import { API } from "#/api/api";
import { userDefaultWorkspaceScheduleKey } from "#/api/queries/settings";
import {
	MockUserDefaultWorkspaceSchedule,
	MockUserOwner,
	mockApiError,
} from "#/testHelpers/entities";
import {
	withAuthProvider,
	withDashboardProvider,
} from "#/testHelpers/storybook";
import UserWorkspaceSchedulePage from "./UserWorkspaceSchedulePage";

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

export const ApplyToExisting: Story = {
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
};

export const SaveError: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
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
	beforeEach: () => {
		spyOn(API, "getUserDefaultWorkspaceSchedule").mockReturnValue(
			new Promise(() => {}),
		);
	},
};

export const LoadError: Story = {
	beforeEach: () => {
		spyOn(API, "getUserDefaultWorkspaceSchedule").mockRejectedValue(
			mockApiError({ message: "Failed to load the default schedule." }),
		);
	},
};
