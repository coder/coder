import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent } from "storybook/test";
import { MockAIBridgeSessionNetworkCalls } from "#/testHelpers/entities";
import { NetworkCallsTable } from "./NetworkCallsTable";

const meta: Meta<typeof NetworkCallsTable> = {
	title: "pages/AIBridgePage/NetworkCallsTable",
	component: NetworkCallsTable,
	args: {
		summary: { total: 4, blocked: 2 },
		calls: MockAIBridgeSessionNetworkCalls,
	},
};

export default meta;
type Story = StoryObj<typeof NetworkCallsTable>;

export const Default: Story = {
	play: async ({ canvas }) => {
		await canvas.findByText("Network calls (4)");
		await expect(canvas.getAllByText("Allowed")).toHaveLength(2);
		await expect(canvas.getAllByText("Blocked")).toHaveLength(2);
	},
};

// The header badge counts every blocked call in the session, so it can exceed
// the number of blocked rows on screen once the list is capped.
export const BlockedBadge: Story = {
	args: {
		summary: { total: 4, blocked: 9 },
	},
	play: async ({ canvas }) => {
		await expect(canvas.getAllByText("Blocked")).toHaveLength(2);
	},
};

export const NoBlockedCalls: Story = {
	args: {
		summary: { total: 1, blocked: 0 },
		calls: [MockAIBridgeSessionNetworkCalls[0]],
	},
	play: async ({ canvas }) => {
		await canvas.findByText("Network calls (1)");
	},
};

export const ExpandRow: Story = {
	play: async ({ canvas }) => {
		await userEvent.click(
			canvas.getByRole("button", {
				name: /https:\/\/api\.github\.com\/repos\/coder\/coder/,
			}),
		);
	},
};

export const CollapsePanel: Story = {
	play: async ({ canvas }) => {
		await expect(
			canvas.getByText("https://api.github.com/repos/coder/coder"),
		).toBeVisible();

		await userEvent.click(canvas.getByText("Network calls (4)"));
	},
};

export const Empty: Story = {
	args: {
		summary: { total: 0, blocked: 0 },
		calls: [],
	},
	play: async ({ canvas }) => {
		await canvas.findByText("Network calls (0)");
	},
};

// A summary total with no rows to show is not a state the server produces. The
// panel still shows a single message rather than claiming both that nothing was
// recorded and that the list was capped.
export const EmptyListWithSummaryTotal: Story = {
	args: {
		summary: { total: 4, blocked: 2 },
		calls: [],
	},
};

// When the session has more calls than the server returns, the panel notes
// how many are shown.
export const Truncated: Story = {
	args: {
		summary: { total: 150, blocked: 2 },
		calls: MockAIBridgeSessionNetworkCalls,
	},
	play: async ({ canvas }) => {
		await canvas.findByText("Network calls (150)");
	},
};

export const SearchTruncated: Story = {
	args: {
		summary: { total: 150, blocked: 2 },
		calls: [MockAIBridgeSessionNetworkCalls[0]],
		search: { loaded: 4, query: "npmjs.org" },
	},
	play: async ({ canvas }) => {
		await canvas.findByText("1 match");
	},
};

// The panel must render on zero matches so the truncation caveat is not lost.
export const SearchTruncatedNoMatches: Story = {
	args: {
		summary: { total: 150, blocked: 2 },
		calls: [],
		search: { loaded: 4, query: "npmjs.org" },
	},
};

// A blocked row among the matches reports the match-scoped blocked count.
export const SearchBlockedMatches: Story = {
	args: {
		summary: { total: 4, blocked: 2 },
		calls: [MockAIBridgeSessionNetworkCalls[1]],
		search: { loaded: 4, query: "npmjs.org" },
	},
	play: async ({ canvas }) => {
		await canvas.findByText("1 match");
	},
};

// The matched substring in the URL renders bold in the primary color.
export const SearchHighlightsMatch: Story = {
	args: {
		summary: { total: 4, blocked: 2 },
		calls: [MockAIBridgeSessionNetworkCalls[1]],
		search: { loaded: 4, query: "npmjs.org" },
	},
	play: async ({ canvas }) => {
		await canvas.findByText("1 match");
		await expect(canvas.getByText("npmjs.org")).toBeVisible();
	},
};
