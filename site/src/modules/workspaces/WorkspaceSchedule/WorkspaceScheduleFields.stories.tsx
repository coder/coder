import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { DaysOfWeekToggle } from "./WorkspaceScheduleFields";

const noDays = {
	monday: false,
	tuesday: false,
	wednesday: false,
	thursday: false,
	friday: false,
	saturday: false,
	sunday: false,
};

const meta: Meta<typeof DaysOfWeekToggle> = {
	title: "modules/workspaces/DaysOfWeekToggle",
	component: DaysOfWeekToggle,
	args: {
		value: {
			...noDays,
			monday: true,
			tuesday: true,
			wednesday: true,
			thursday: true,
			friday: true,
		},
		onToggle: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof DaysOfWeekToggle>;

export const Weekdays: Story = {};

export const NoDaysSelected: Story = {
	args: { value: noDays, error: "Select at least one day." },
};
