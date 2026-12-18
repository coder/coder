import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import { preferenceSettingsKey } from "#/api/queries/users";
import type { ChatMessage, ChatMessagePart } from "#/api/typesGenerated";
import { MessageScroller } from "#/vendor/message-scroller";
import { ConversationTimeline } from "./ConversationTimeline";
import {
	getPendingToolCallIDs,
	parseMessagesWithMergedTools,
} from "./messageParsing";
import {
	attachmentStepMessages,
	buildLiveStatus,
	buildStreamRenderState,
	MockAttachedFileMessages,
	MockCollapsedStepsPreferences,
	MockPendingToolMessage,
	MockQuestionCallMessage,
	MockTextBeforeSecondStepMessage,
	MockWorkingMessages,
	pinFixtureClock,
	workingFixtureTime,
	workingStepMessages,
} from "./storyFixtures";

const meta: Meta<typeof ConversationTimeline> = {
	title:
		"pages/AgentsPage/ChatConversation/ConversationTimeline/LiveWorkingBlocks",
	component: ConversationTimeline,
	beforeEach: pinFixtureClock,
	parameters: {
		queries: [
			{ key: preferenceSettingsKey, data: MockCollapsedStepsPreferences },
		],
	},
	args: {
		organizationId: "organization-id",
		subagentTitles: new Map(),
		chatStatus: "running",
		liveStatus: buildLiveStatus(),
		parsedMessages: parseMessagesWithMergedTools(MockWorkingMessages),
	},
	decorators: [
		(Story) => (
			<MessageScroller.Provider autoScroll defaultScrollPosition="end">
				<MessageScroller.Root>
					<MessageScroller.Viewport className="max-h-150 overflow-auto">
						<MessageScroller.Content>
							<Story />
						</MessageScroller.Content>
					</MessageScroller.Viewport>
				</MessageScroller.Root>
			</MessageScroller.Provider>
		),
	],
};
export default meta;
type Story = StoryObj<typeof ConversationTimeline>;

const expandBlock =
	(name: string | RegExp): Story["play"] =>
	async ({ canvasElement }) => {
		await userEvent.click(within(canvasElement).getByRole("button", { name }));
	};

export const StreamingFirstStep: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 1),
		),
		...buildStreamRenderState([
			{
				type: "tool-call",
				tool_call_id: "first",
				tool_name: "execute",
				args: { command: "echo first" },
				created_at: workingFixtureTime(1),
			},
		]),
	},
	play: expandBlock("Working for 12s (1 step)"),
};

const MockBetweenStepsMessages = MockWorkingMessages.slice(0, 4);

// Between persisted steps the stream is cleared while a tool runs, so the
// timeline only knows the turn is active from the chat status.
export const RunningBetweenSteps: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(MockBetweenStepsMessages, {
			pendingToolCallIDs: getPendingToolCallIDs(
				MockBetweenStepsMessages,
				"running",
			),
		}),
		liveStatus: { phase: "idle", hasAccumulatedOutput: false },
	},
	play: expandBlock("Working for 12s (2 steps)"),
};

// The block keeps working while only an attached file follows its last step.
export const AttachmentFoldsIntoLiveBlock: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(MockAttachedFileMessages),
	},
	play: expandBlock("Working for 12s (1 step)"),
};

// After a tool result the stream reopens empty before the next call streams.
// That moment is the same block still working, so no row appears after it.
export const NextStepStartsInsideBlock: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 5),
		),
		streamState: null,
		streamTools: [],
		liveStatus: { phase: "starting", hasAccumulatedOutput: false },
	},
	play: expandBlock("Working for 12s (2 steps)"),
};

export const ReasoningBeforeFirstToolFolds: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 1),
		),
		...buildStreamRenderState([
			{
				type: "reasoning",
				text: "Planning the inspection\n\nList the files before reading any.",
				created_at: workingFixtureTime(1),
			},
		]),
	},
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(
			canvas.getByRole("button", { name: /^Working for 12s/ }),
		);

		// The reasoning text streams in through the smoothing buffer.
		await canvas.findByText(/planning the inspection/i);
	},
};

const MockAnswerText: ChatMessagePart = {
	type: "text",
	text: "The workspace looks healthy.",
};

// Once the final step starts its answer, its reasoning stays in the live
// block and the text streams after it.
export const AnswerStreamsAfterBlock: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 5),
		),
		...buildStreamRenderState([
			{
				type: "reasoning",
				text: "Summarizing the inspection",
				created_at: workingFixtureTime(13),
			},
			MockAnswerText,
		]),
	},
	play: expandBlock(/^Working for 12s/),
};

// Text before a web search renders above the live block.
export const SearchAnswerStreamsAfterBlock: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 1),
		),
		...buildStreamRenderState([
			{ type: "text", text: "I'll look up the latest Coder release." },
			{
				type: "tool-call",
				tool_call_id: "search",
				tool_name: "web_search",
				provider_executed: true,
				created_at: workingFixtureTime(1),
			},
			{
				type: "tool-result",
				tool_call_id: "search",
				tool_name: "web_search",
				provider_executed: true,
			},
			{ type: "text", text: "The latest Coder release" },
			{
				type: "source",
				url: "https://releases.example.com",
				title: "Coder releases",
			},
			{ type: "text", text: " is v2.30." },
		]),
	},
	play: expandBlock("Working for 12s (1 step)"),
};

export const TextBetweenStepsOpensNextBlock: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 3),
		),
		...buildStreamRenderState([
			{
				type: "text",
				text: "The first check passed. Running the trials next.",
			},
			...(MockWorkingMessages[3].content ?? []),
		]),
	},
	play: expandBlock("Working for 8s (1 step)"),
};

export const RequiresActionCompletesBlock: Story = {
	args: {
		chatStatus: "requires_action",
		onSendAskUserQuestionResponse: fn(),
		parsedMessages: parseMessagesWithMergedTools(
			[...MockWorkingMessages.slice(0, 3), MockQuestionCallMessage],
			{ pendingToolCallIDs: new Set(["question"]) },
		),
	},
};

export const RequiresActionKeepsPendingToolVisible: Story = {
	args: {
		chatStatus: "requires_action",
		parsedMessages: parseMessagesWithMergedTools(
			[...MockWorkingMessages.slice(0, 3), MockPendingToolMessage],
			{ pendingToolCallIDs: new Set(["editor"]) },
		),
	},
};

const MockLaterPendingToolMessage: ChatMessage = {
	...MockPendingToolMessage,
	id: 6,
	created_at: workingFixtureTime(14),
};

// A parked turn has not ended, so it does not fold.
export const RequiresActionKeepsTextBetweenSteps: Story = {
	args: {
		chatStatus: "requires_action",
		parsedMessages: parseMessagesWithMergedTools(
			[
				...MockWorkingMessages.slice(0, 3),
				MockTextBeforeSecondStepMessage,
				MockWorkingMessages[4],
				MockLaterPendingToolMessage,
			],
			{ pendingToolCallIDs: new Set(["editor"]) },
		),
	},
};

// An active turn longer than the loaded page has no prompt row yet.
export const PromptlessLiveBlock: Story = {
	args: {
		hasMoreMessages: true,
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(1, 4),
			{ pendingToolCallIDs: new Set(["second"]) },
		),
		liveStatus: { phase: "idle", hasAccumulatedOutput: false },
	},
	play: expandBlock("Working for at least 12s (2 steps or more)"),
};

/** The first step appears before the turn has any persisted work. */
export const PeekShowsFirstStep: Story = {
	args: StreamingFirstStep.args,
};

/** Reasoning and its tool call occupy separate lines. */
export const PeekShowsReasoningThenTool: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 1),
		),
		...buildStreamRenderState([
			{
				type: "reasoning",
				text: "Planning the inspection",
				created_at: workingFixtureTime(1),
			},
			{
				type: "tool-call",
				tool_call_id: "list",
				tool_name: "execute",
				args: { command: "ls" },
				created_at: workingFixtureTime(2),
			},
		]),
	},
};

/** A running step shares the window with two persisted steps. */
export const PeekShowsNewestSteps: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 5),
		),
		...buildStreamRenderState([
			{
				type: "tool-call",
				tool_call_id: "third",
				tool_name: "execute",
				args: { command: "echo third" },
				created_at: workingFixtureTime(14),
			},
		]),
	},
};

/** Thinking fills the last slot while the next step starts. */
export const PeekShowsThinking: Story = {
	args: NextStepStartsInsideBlock.args,
};

const MockRewrittenSecondStepMessage: ChatMessage = {
	...MockWorkingMessages[3],
	content: MockWorkingMessages[3].content?.map((part) => ({
		...part,
		hook_rewritten: true,
	})),
};

/** Policy attribution stays on the same line as the step. */
export const PeekMarksRewrittenStep: Story = {
	args: {
		...PeekShowsNewestSteps.args,
		parsedMessages: parseMessagesWithMergedTools([
			...MockWorkingMessages.slice(0, 3),
			MockRewrittenSecondStepMessage,
			MockWorkingMessages[4],
		]),
	},
};

const MockCanceledSecondResultMessage: ChatMessage = {
	...MockWorkingMessages[4],
	content: MockWorkingMessages[4].content?.map((part) =>
		part.type === "tool-result"
			? { ...part, result: { output: "second output", canceled: true } }
			: part,
	),
};

/** A canceled command keeps its signal badge in the preview. */
export const PeekShowsStepBadges: Story = {
	args: {
		...PeekShowsNewestSteps.args,
		parsedMessages: parseMessagesWithMergedTools([
			...MockWorkingMessages.slice(0, 4),
			MockCanceledSecondResultMessage,
		]),
	},
};

/** Attachment-only slices take no space in the preview. */
export const PeekShowsStepsThatAttachFiles: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools([
			...MockAttachedFileMessages,
			...[1, 2, 3].flatMap((step) =>
				attachmentStepMessages({
					id: 2 + step * 3,
					toolCallId: `attach-${step}`,
					callAt: 1 + step * 3,
					toolName: "attach_file",
					args: { path: `/home/coder/report-${step}.md` },
					file: {
						type: "file",
						media_type: "text/markdown",
						name: `report-${step}.md`,
						file_id: `report-${step}`,
					},
					result: { name: `report-${step}.md` },
				}),
			),
		]),
		...buildStreamRenderState([
			{
				type: "reasoning",
				text: "Checking the reports",
				created_at: workingFixtureTime(11),
			},
		]),
	},
};

/** An answer without preceding live work leaves the block collapsed without a peek. */
export const TextAnswerKeepsPeekFromStarting: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools(
			MockWorkingMessages.slice(0, 5),
		),
		...buildStreamRenderState([MockAnswerText]),
	},
};

/** Consecutive persisted reads render as one group row. */
export const PeekShowsReadGroup: Story = {
	args: {
		parsedMessages: parseMessagesWithMergedTools([
			...MockWorkingMessages.slice(0, 3),
			...["one", "two"].flatMap((toolCallId, index) =>
				workingStepMessages({
					id: 10 + index * 2,
					toolCallId,
					callAt: 14,
					resultAt: 15,
					toolName: "read_file",
					args: { path: `/home/coder/${toolCallId}.ts` },
					result: { content: toolCallId },
				}),
			),
		]),
	},
};

/** Clicking a preview row expands the block through the summary's hit area. */
export const ExpandsFromPeek: Story = {
	args: PeekShowsNewestSteps.args,
	play: async ({ canvasElement }) => {
		const rect = within(canvasElement)
			.getByText("Running echo third…")
			.getBoundingClientRect();
		const target = document.elementFromPoint(
			rect.left + rect.width / 2,
			rect.top + rect.height / 2,
		);
		if (target instanceof HTMLElement) {
			await userEvent.click(target);
		}
	},
};
