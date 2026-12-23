import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { experimentsKey } from "#/api/queries/experiments";
import type { WorkspaceAgentLifecycle } from "#/api/typesGenerated";
import {
	MockDeploymentConfig,
	MockExperiments,
	MockUserAppearanceSettings,
	MockUserOwner,
	MockWorkspace,
	MockWorkspaceAgent,
} from "#/testHelpers/entities";
import {
	withDashboardProvider,
	withProxyProvider,
	withWebSocket,
} from "#/testHelpers/storybook";
import { TerminalClientSessionContext } from "../context/TerminalClientSessionContext";
import { TerminalPanel } from "./TerminalPanel";

const terminalQueries = [
	{
		key: ["deployment", "config"],
		data: {
			...MockDeploymentConfig,
			config: {
				...MockDeploymentConfig.config,
				web_terminal_renderer: "canvas",
			},
		},
	},
	{ key: ["me", "appearance"], data: MockUserAppearanceSettings },
];

const createAgent = (lifecycleState: WorkspaceAgentLifecycle) => ({
	...MockWorkspaceAgent,
	lifecycle_state: lifecycleState,
});

const meta = {
	title: "pages/AgentsPage/TerminalPanel",
	component: TerminalPanel,
	args: {
		chatId: "b5a8832c-72db-4679-8393-9a48dff20a20",
		isPending: false,
		canAutoFocus: true,
		onReady: fn(),
		onShellExit: fn(),
		workspace: MockWorkspace,
		workspaceAgent: createAgent("ready"),
	},
	parameters: {
		layout: "centered",
		pixel: { exclude: true },
		queries: terminalQueries,
	},
	decorators: [
		withDashboardProvider,
		withProxyProvider(),
		(Story) => (
			<TerminalClientSessionContext value="0123456789abcdef0123456789abcdef">
				<div style={{ width: 480, height: 600 }}>
					<Story />
				</div>
			</TerminalClientSessionContext>
		),
	],
} satisfies Meta<typeof TerminalPanel>;

export default meta;
type Story = StoryObj<typeof meta>;

const promptMessage =
	"\u001b[H\u001b[2J\u001b[1m\u001b[32m➜  \u001b[36mcoder\u001b[C\u001b[34mgit:(\u001b[31mmain\u001b[34m) \u001b[33m✗";

export const Connected: Story = {
	decorators: [withWebSocket],
	parameters: {
		webSocket: [{ event: "message", data: promptMessage }],
	},
};

const mockGhosttyExperiments = [...MockExperiments, "ghostty-web"];

export const GhosttyConnected: Story = {
	...Connected,
	parameters: {
		...Connected.parameters,
		pixel: { exclude: false },
		queries: [
			...terminalQueries,
			{ key: experimentsKey(MockUserOwner.id), data: mockGhosttyExperiments },
		],
	},
};

export const StartingAgent: Story = {
	args: {
		workspaceAgent: createAgent("starting"),
	},
	decorators: [withWebSocket],
	parameters: {
		webSocket: [{ event: "message", data: promptMessage }],
	},
};

export const StartError: Story = {
	args: {
		workspaceAgent: createAgent("start_error"),
	},
	decorators: [withWebSocket],
	parameters: {
		webSocket: [],
	},
};

export const Disconnected: Story = {
	decorators: [withWebSocket],
	parameters: {
		webSocket: [{ event: "error" }],
	},
};

export const ProcessExited: Story = {
	args: {
		initialCommand: "make test",
	},
	decorators: [withWebSocket],
	parameters: {
		webSocket: [{ event: "close", code: 4000, reason: "0" }],
	},
};
