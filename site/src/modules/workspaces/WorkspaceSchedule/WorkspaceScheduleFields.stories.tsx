import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import {
	DaysOfWeekToggle,
	ScheduleSwitch,
	StartTimeSelect,
	StopAfterSelect,
	TimezoneSelect,
} from "./WorkspaceScheduleFields";

const noDays = {
	monday: false,
	tuesday: false,
	wednesday: false,
	thursday: false,
	friday: false,
	saturday: false,
	sunday: false,
};

const weekdays = {
	...noDays,
	monday: true,
	tuesday: true,
	wednesday: true,
	thursday: true,
	friday: true,
};

const meta: Meta = {
	title: "modules/workspaces/WorkspaceScheduleFields",
};

export default meta;
type Story = StoryObj;

export const DaysOfWeek: Story = {
	render: () => <DaysOfWeekToggle value={weekdays} onToggle={fn()} />,
};

export const DaysOfWeekNoDaysSelected: Story = {
	render: () => (
		<DaysOfWeekToggle
			value={noDays}
			onToggle={fn()}
			error="Select at least one day."
		/>
	),
};

export const Switches: Story = {
	render: () => (
		<div className="flex flex-col gap-4">
			<ScheduleSwitch
				label="Auto-start"
				description="Start your workspace before you begin your work."
				checked
				onCheckedChange={fn()}
			/>
			<ScheduleSwitch
				label="Auto-stop"
				description="Stop your workspace when you're done to save costs."
				checked={false}
				onCheckedChange={fn()}
			/>
		</div>
	),
};

/** A long zone name shows how the trigger truncates the UTC offset. */
export const Selects: Story = {
	render: () => (
		<div className="flex flex-wrap gap-4">
			<StartTimeSelect value="09:00" onValueChange={fn()} />
			<TimezoneSelect
				value="America/Argentina/ComodRivadavia"
				now={new Date("2026-01-15T12:00:00Z")}
				onValueChange={fn()}
			/>
			<StopAfterSelect value={8} onValueChange={fn()} />
		</div>
	),
};

/** A template that blocks a setting disables its fields. */
export const Disabled: Story = {
	render: () => (
		<div className="flex flex-col gap-4">
			<ScheduleSwitch
				label="Auto-start"
				description="Start your workspace before you begin your work."
				checked
				disabled
				onCheckedChange={fn()}
			/>
			<div className="flex flex-wrap gap-4">
				<StartTimeSelect value="09:00" disabled onValueChange={fn()} />
				<TimezoneSelect
					value="Europe/Berlin"
					now={new Date("2026-01-15T12:00:00Z")}
					disabled
					onValueChange={fn()}
				/>
				<StopAfterSelect value={8} disabled onValueChange={fn()} />
			</div>
			<DaysOfWeekToggle value={weekdays} disabled onToggle={fn()} />
		</div>
	),
};

/** A saved time that is not on a half hour is added to the options. */
export const StartTimeOffList: Story = {
	render: () => <StartTimeSelect value="09:15" onValueChange={fn()} />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		await userEvent.click(canvas.getByRole("combobox", { name: "Start time" }));
		await body.findByRole("option", { name: "9:15 AM" });
	},
};

/** A saved number of hours that is not in the list is added to the options. */
export const StopAfterOffList: Story = {
	render: () => <StopAfterSelect value={11} onValueChange={fn()} />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		const body = within(canvasElement.ownerDocument.body);
		await userEvent.click(canvas.getByRole("combobox", { name: "Stop after" }));
		await body.findByRole("option", { name: "11 hours" });
	},
};
