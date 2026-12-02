import type { Meta, StoryObj } from "@storybook/react-vite";
import { action } from "storybook/actions";
import { screen, userEvent, within } from "storybook/test";
import {
	MockUserDefaultWorkspaceSchedule,
	MockWorkspace,
	mockApiError,
} from "#/testHelpers/entities";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";

const workspaces = [
	MockWorkspace,
	{
		...MockWorkspace,
		id: "docs-workspace",
		name: "docs",
		autostart_schedule: undefined,
		ttl_ms: undefined,
	},
	{
		...MockWorkspace,
		id: "gpu-workspace",
		name: "gpu-training",
		template_name: "docker",
		template_display_name: "Docker",
		template_icon: "/icon/docker.svg",
		autostart_schedule: undefined,
	},
	{
		...MockWorkspace,
		id: "web-workspace",
		name: "web",
		autostart_schedule: "CRON_TZ=UTC 30 8 * * *",
	},
];

const meta: Meta<typeof UserWorkspaceScheduleForm> = {
	title: "pages/UserSettingsPage/UserWorkspaceScheduleForm",
	component: UserWorkspaceScheduleForm,
	args: {
		schedule: MockUserDefaultWorkspaceSchedule,
		workspaces,
		isSubmitting: false,
		submitError: undefined,
		onSubmit: action("onSubmit"),
	},
};

export default meta;
type Story = StoryObj<typeof UserWorkspaceScheduleForm>;

export const Submitting: Story = {
	args: { isSubmitting: true },
};

export const SubmitError: Story = {
	args: {
		submitError: mockApiError({ message: "Failed to update the schedule." }),
	},
};

export const ApplyToExisting: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("checkbox", { name: /Apply this schedule/ }),
		);
	},
};

export const ExcludingWorkspaces: Story = {
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("checkbox", { name: /Apply this schedule/ }),
		);
		await userEvent.click(
			canvas.getByRole("button", { name: "Add workspaces" }),
		);
		await userEvent.click(await screen.findByRole("option", { name: /docs/ }));
		await userEvent.click(screen.getByRole("option", { name: /gpu-training/ }));
	},
};

export const ExcludedWorkspaces: Story = {
	play: async (context) => {
		await ExcludingWorkspaces.play?.(context);
		await userEvent.keyboard("{Escape}");
	},
};
