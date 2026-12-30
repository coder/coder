import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { OverviewErrorAlert } from "./OverviewErrorAlert";

const meta: Meta<typeof OverviewErrorAlert> = {
	title: "pages/AgentsPage/OverviewErrorAlert",
	component: OverviewErrorAlert,
	args: {
		error: "Failed to get attachments",
		isRetrying: false,
		onRetry: fn(),
	},
};

export default meta;
type Story = StoryObj<typeof OverviewErrorAlert>;

const overviewCardWidth = (Story: React.FC) => (
	<div className="w-75 p-1.5">
		<Story />
	</div>
);

export const OverviewCard: Story = {
	decorators: [overviewCardWidth],
};

export const OverviewCardRetrying: Story = {
	args: { isRetrying: true },
	decorators: [overviewCardWidth],
};
