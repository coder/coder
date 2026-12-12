import type { Meta, StoryObj } from "@storybook/react-vite";
import { spyOn } from "storybook/test";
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
