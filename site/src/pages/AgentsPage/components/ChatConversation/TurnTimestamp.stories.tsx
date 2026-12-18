import type { Meta, StoryObj } from "@storybook/react-vite";
import { MessageActionBar, TurnTimestamp } from "./MessageActions";

const NOW = new Date("2026-03-10T15:00:00.000Z").getTime();
const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;

const meta: Meta<typeof TurnTimestamp> = {
	title: "pages/AgentsPage/ChatConversation/TurnTimestamp",
	component: TurnTimestamp,
	args: {
		now: NOW,
		alwaysVisible: true,
	},
	decorators: [
		(Story) => (
			<div className="group/msg">
				<MessageActionBar>
					<Story />
				</MessageActionBar>
			</div>
		),
	],
};
export default meta;
type Story = StoryObj<typeof TurnTimestamp>;

export const Today: Story = {
	args: { completedAt: new Date(NOW - HOUR).toISOString() },
};

export const ThisWeek: Story = {
	args: { completedAt: new Date(NOW - 3 * DAY).toISOString() },
};

export const Older: Story = {
	args: { completedAt: new Date(NOW - 20 * DAY).toISOString() },
};

export const PreviousYear: Story = {
	args: { completedAt: new Date(NOW - 400 * DAY).toISOString() },
};
