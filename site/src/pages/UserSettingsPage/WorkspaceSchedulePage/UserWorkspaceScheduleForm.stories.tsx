import type { Meta, StoryObj } from "@storybook/react-vite";
import { action } from "storybook/actions";
import { userEvent, within } from "storybook/test";
import {
	MockUserDefaultWorkspaceSchedule,
	mockApiError,
} from "#/testHelpers/entities";
import { UserWorkspaceScheduleForm } from "./UserWorkspaceScheduleForm";

const meta: Meta<typeof UserWorkspaceScheduleForm> = {
	title: "pages/UserSettingsPage/UserWorkspaceScheduleForm",
	component: UserWorkspaceScheduleForm,
	args: {
		schedule: MockUserDefaultWorkspaceSchedule,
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
