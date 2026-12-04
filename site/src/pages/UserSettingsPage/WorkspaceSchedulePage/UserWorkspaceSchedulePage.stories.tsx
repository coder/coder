import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, spyOn, userEvent, within } from "storybook/test";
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
				data: { autostart_schedule: "" },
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
				data: MockUserDefaultWorkspaceSchedule,
			},
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("checkbox", { name: "Apply to my existing workspaces" }),
		);
		await userEvent.click(
			canvas.getByRole("button", { name: "Exclude workspaces" }),
		);
		await userEvent.click(screen.getByRole("option", { name: /pixel-garden/ }));
	},
};

export const AllWorkspacesExcluded: Story = {
	parameters: {
		queries: [
			{
				key: userDefaultWorkspaceScheduleKey(MockUserOwner.id),
				data: MockUserDefaultWorkspaceSchedule,
			},
			{
				key: workspacesKey({ q: "owner:me" }),
				data: { count: 1, workspaces: [mockPixelGardenWorkspace] },
			},
		],
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("checkbox", { name: "Apply to my existing workspaces" }),
		);
		await userEvent.click(
			canvas.getByRole("button", { name: "Exclude workspaces" }),
		);
		await userEvent.click(screen.getByRole("option", { name: /pixel-garden/ }));
		await userEvent.click(canvas.getByRole("button", { name: "Save" }));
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
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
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
			{ key: workspacesKey({ q: "owner:me" }), data: mockMyWorkspaces },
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
