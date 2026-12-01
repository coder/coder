import type { Meta, StoryObj } from "@storybook/react-vite";
import { action } from "storybook/actions";
import { userEvent, within } from "storybook/test";
import type { Workspace } from "#/api/typesGenerated";
import { MockWorkspace, mockApiError } from "#/testHelpers/entities";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";

const workspace = (
	name: string,
	template: string,
	schedule: Pick<Workspace, "autostart_schedule" | "ttl_ms">,
): Workspace => ({
	...MockWorkspace,
	id: name,
	name,
	template_name: template,
	template_display_name: template,
	...schedule,
});

const workspaces: Workspace[] = [
	workspace("api-gateway", "go-backend", {
		autostart_schedule: "CRON_TZ=Europe/Berlin 0 9 * * 1-5",
		ttl_ms: undefined,
	}),
	workspace("data-pipeline", "python-etl", {
		autostart_schedule: undefined,
		ttl_ms: 12 * 60 * 60 * 1000,
	}),
	workspace("gpu-training", "pytorch-gpu", {
		autostart_schedule: "CRON_TZ=Europe/Berlin 0 8 * * 1-5",
		ttl_ms: undefined,
	}),
	workspace("legacy-api", "go-backend", {
		autostart_schedule: undefined,
		ttl_ms: undefined,
	}),
];

const allOff = {
	autostartEnabled: false,
	sunday: false,
	monday: true,
	tuesday: true,
	wednesday: true,
	thursday: true,
	friday: true,
	saturday: false,
	startTime: "09:00",
	timezone: "Europe/Berlin",
	autostopEnabled: false,
	ttl: 8,
};

const meta: Meta<typeof UserWorkspaceScheduleForm> = {
	title: "pages/UserSettingsPage/UserWorkspaceScheduleForm",
	component: UserWorkspaceScheduleForm,
	args: {
		initialValues: allOff,
		workspaces,
		isSubmitting: false,
		submitError: undefined,
		onSubmit: action("onSubmit"),
	},
};
export default meta;

type Story = StoryObj<typeof UserWorkspaceScheduleForm>;

export const NoSchedule: Story = {};

export const ScheduleSet: Story = {
	args: {
		initialValues: { ...allOff, autostartEnabled: true, autostopEnabled: true },
	},
};

export const ExcludingWorkspaces: Story = {
	args: {
		initialValues: { ...allOff, autostartEnabled: true, autostopEnabled: true },
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const user = userEvent.setup();
		await user.click(
			canvas.getByRole("checkbox", {
				name: "Also apply to my existing workspaces",
			}),
		);
		await user.click(
			canvas.getByRole("button", { name: "Exclude workspaces" }),
		);
		const body = within(canvasElement.ownerDocument.body);
		await user.click(await body.findByRole("option", { name: /gpu-training/ }));
		await user.click(body.getByRole("option", { name: /legacy-api/ }));
	},
};

export const Submitting: Story = {
	args: {
		initialValues: { ...allOff, autostartEnabled: true, autostopEnabled: true },
		isSubmitting: true,
	},
};

export const SubmitError: Story = {
	args: {
		submitError: mockApiError({ message: "Failed to update the schedule." }),
	},
};
