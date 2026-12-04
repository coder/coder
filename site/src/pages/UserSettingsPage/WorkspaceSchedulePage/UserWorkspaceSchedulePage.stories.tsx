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
				data: { autostart_schedule: "" },
			},
		],
	},
};

export const ApplyToExisting: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("checkbox", { name: "Apply to my existing workspaces" }),
		);
	},
};

const changeAndSave: Story["play"] = async ({ canvasElement }) => {
	const canvas = within(canvasElement);
	await userEvent.click(canvas.getByRole("switch", { name: "Auto-stop" }));
	await userEvent.click(canvas.getByRole("button", { name: "Save" }));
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
	play: changeAndSave,
};

export const Submitting: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
		],
	},
	beforeEach: () => {
		spyOn(API, "updateUserDefaultWorkspaceSchedule").mockReturnValue(
			new Promise(() => {}),
		);
	},
	play: changeAndSave,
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
