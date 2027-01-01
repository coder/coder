import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { AgentAlert } from "./AgentAlert";

const meta: Meta<typeof AgentAlert> = {
	title: "pages/WorkspacePage/AgentAlert",
	component: AgentAlert,
	args: {
		title: "Something went wrong",
		detail:
			"A useful description of what happened and what the user can do about it.",
		troubleshootingURL: "https://coder.com/docs/troubleshoot",
	},
};

export default meta;
type Story = StoryObj<typeof AgentAlert>;

export const WarningProminent: Story = {
	args: {
		severity: "warning",
		prominent: true,
	},
};

export const WarningSubtle: Story = {
	args: {
		severity: "warning",
		prominent: false,
	},
};

export const InfoProminent: Story = {
	args: {
		severity: "info",
		prominent: true,
	},
};

export const InfoSubtle: Story = {
	args: {
		severity: "info",
		prominent: false,
	},
};

export const WithoutTroubleshootingURL: Story = {
	args: {
		severity: "warning",
		prominent: true,
		troubleshootingURL: undefined,
	},
};

export const WithRestart: Story = {
	args: {
		title: "Workspace agent has disconnected",
		detail:
			"Check the log output for errors. If agents do not reconnect, try restarting the workspace.",
		severity: "warning",
		prominent: false,
		onRestart: fn(),
	},
};

export const WithRestartWithoutTroubleshootingURL: Story = {
	args: {
		...WithRestart.args,
		troubleshootingURL: undefined,
	},
};
