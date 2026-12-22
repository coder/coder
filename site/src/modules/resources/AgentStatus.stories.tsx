import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, userEvent } from "storybook/test";
import { MockWorkspaceAgent } from "#/testHelpers/entities";
import { AgentStatus } from "./AgentStatus";

const meta: Meta<typeof AgentStatus> = {
	title: "modules/resources/AgentStatus",
	component: AgentStatus,
};

export default meta;
type Story = StoryObj<typeof AgentStatus>;

async function openTooltip(ariaLabel: string) {
	const icon = screen.getByRole("button", { name: ariaLabel });
	await userEvent.hover(icon);
	await screen.findByRole("dialog");
}

export const Ready: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "connected",
			lifecycle_state: "ready",
		},
	},
};

// Startup timeouts surface in the per-script logs, not the status dot.
export const StartupScriptTimeout: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "connected",
			lifecycle_state: "start_timeout",
		},
	},
};

export const ShutdownScriptFailed: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "connected",
			lifecycle_state: "shutdown_error",
		},
	},
	play: async () => {
		await openTooltip("Shutdown script failed");
	},
};

export const ShutdownScriptTimeout: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "connected",
			lifecycle_state: "shutdown_timeout",
		},
	},
	play: async () => {
		await openTooltip("Shutdown script timeout");
	},
};

export const ConnectionTimeout: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "timeout",
		},
	},
	play: async () => {
		await openTooltip("Timeout");
	},
};

// start_error renders as Ready regardless of whether a troubleshoot URL is
// provided, because script errors are surfaced in the per-script log tabs.
export const StartupScriptFailedNoTroubleshootURL: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "connected",
			lifecycle_state: "start_error",
			troubleshooting_url: "",
		},
	},
};

export const Disconnected: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "disconnected",
		},
	},
};

export const Connecting: Story = {
	args: {
		agent: {
			...MockWorkspaceAgent,
			status: "connecting",
		},
	},
};
