import type { Meta, StoryObj } from "@storybook/react-vite";
import { preferenceSettingsKey } from "#/api/queries/users";
import { MockUserPreferenceSettings } from "#/testHelpers/entities";
import { chatFullWidthStorageKey } from "../hooks/useChatFullWidth";
import {
	AgentChatPageSkeleton,
	AgentsPageLayoutSkeleton,
} from "./AgentsSkeletons";
import { LEFT_SIDEBAR_DEFAULT_WIDTH } from "./ChatsSidebar/sidebarWidth";
import { EmbedContext } from "./EmbedContext";
import { RIGHT_PANEL_OPEN_KEY } from "./RightPanel/RightPanel";

const meta: Meta<typeof AgentsPageLayoutSkeleton> = {
	title: "pages/AgentsPage/AgentsSkeletons",
	component: AgentsPageLayoutSkeleton,
	parameters: {
		queries: [{ key: preferenceSettingsKey, data: MockUserPreferenceSettings }],
	},
	decorators: [
		(Story) => (
			<div style={{ height: 600, width: "100%" }}>
				<Story />
			</div>
		),
	],
};
export default meta;
type Story = StoryObj<typeof AgentsPageLayoutSkeleton>;

export const Page: Story = {};

export const Detail: Story = {
	render: () => (
		<div style={{ height: 600, width: "100%" }}>
			<AgentChatPageSkeleton />
		</div>
	),
};

const resetChatFullWidthStorage = () => {
	const reset = () => {
		localStorage.removeItem(chatFullWidthStorageKey);
	};
	reset();
	return reset;
};

const OverviewCardReserveFrame: React.FC<React.PropsWithChildren> = ({
	children,
}) => (
	<div style={{ display: "flex", height: 600, width: 72 * 16 }}>{children}</div>
);

export const DetailOverviewCardReservesTranscript: Story = {
	beforeEach: resetChatFullWidthStorage,
	render: () => (
		<OverviewCardReserveFrame>
			<AgentChatPageSkeleton />
		</OverviewCardReserveFrame>
	),
};

/**
 * The open right panel leaves the chat at least 72rem, so the card's
 * skeleton stays beside the transcript.
 */
export const DetailOverviewCardBesideRightPanel: Story = {
	beforeEach: () => {
		const resetChatFullWidth = resetChatFullWidthStorage();
		localStorage.setItem(RIGHT_PANEL_OPEN_KEY, "true");
		return () => {
			resetChatFullWidth();
			localStorage.removeItem(RIGHT_PANEL_OPEN_KEY);
		};
	},
	render: () => (
		<div
			style={{
				display: "flex",
				height: 600,
				width: 2560 - LEFT_SIDEBAR_DEFAULT_WIDTH,
			}}
		>
			<AgentChatPageSkeleton />
		</div>
	),
};

/** An embedded chat never shows the overview card, at any width. */
export const DetailEmbedded: Story = {
	beforeEach: resetChatFullWidthStorage,
	render: () => (
		<EmbedContext value={{ isEmbedded: true }}>
			<OverviewCardReserveFrame>
				<AgentChatPageSkeleton />
			</OverviewCardReserveFrame>
		</EmbedContext>
	),
};
