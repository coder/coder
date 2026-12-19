import type { Meta, StoryObj } from "@storybook/react-vite";
import { screen, userEvent } from "storybook/test";
import type {
	WorkspaceAgentMetadataDescription,
	WorkspaceAgentMetadataResult,
} from "#/api/typesGenerated";
import { AgentMetadataView } from "./AgentMetadata";

const meta: Meta<typeof AgentMetadataView> = {
	title: "modules/resources/AgentMetadataView",
	component: AgentMetadataView,
};

export default meta;
type Story = StoryObj<typeof AgentMetadataView>;

const resultDefaults: WorkspaceAgentMetadataResult = {
	collected_at: "2021-05-05T00:00:00Z",
	error: "",
	value: "defvalue",
	age: 5,
};

const descriptionDefaults: WorkspaceAgentMetadataDescription = {
	display_name: "DisPlay",
	key: "defkey",
	interval: 10,
	timeout: 10,
	script: "some command",
};

const Example: Story = {
	args: {
		metadata: [
			{
				result: {
					...resultDefaults,
					value: "110%",
				},
				description: {
					...descriptionDefaults,
					display_name: "CPU",
					key: "CPU",
				},
			},
			{
				result: {
					...resultDefaults,
					value: "50GB",
				},
				description: {
					...descriptionDefaults,
					display_name: "Memory",
					key: "Memory",
				},
			},
			{
				result: {
					...resultDefaults,
					value: "stale value",
					age: 300,
				},
				description: {
					...descriptionDefaults,
					interval: 5,
					display_name: "Stale",
					key: "stale",
				},
			},
			{
				result: {
					...resultDefaults,
					value: "oops",
					error: "fatal error",
				},
				description: {
					...descriptionDefaults,
					display_name: "Error",
					key: "error",
				},
			},
			{
				result: {
					...resultDefaults,
					value: "",
					collected_at: "0001-01-01T00:00:00Z",
					age: 1000000,
				},
				description: {
					...descriptionDefaults,
					display_name: "Never loads",
					key: "nloads",
				},
			},
			{
				result: {
					...resultDefaults,
					value: "r".repeat(1000),
				},
				description: {
					...descriptionDefaults,
					display_name: "Really, really big",
					key: "big",
				},
			},
		],
	},
};

export { Example as AgentMetadata };

/** The initial connection has not yet delivered a snapshot or failed. */
export const Loading: Story = {
	args: { metadata: undefined },
};

/** Retained periodic metrics are stale until the next snapshot arrives. */
export const Reconnecting: Story = {
	args: { ...Example.args, reconnecting: true },
};

/** Keyboard users can inspect the stale reading without hovering. */
export const StaleReadingFocused: Story = {
	args: Reconnecting.args,
	play: async () => {
		await userEvent.tab();
		await screen.findByRole("tooltip");
	},
};

/** A rollout can interrupt the initial handshake before any metrics arrive. */
export const ReconnectingBeforeFirstSnapshot: Story = {
	args: { metadata: undefined, reconnecting: true },
};
