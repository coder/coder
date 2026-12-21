import { composeStories } from "@storybook/react-vite";
import {
	act,
	fireEvent,
	screen,
	waitFor,
	waitForElementToBeRemoved,
	within,
} from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { useLayoutEffect } from "react";
import { QueryClientProvider } from "react-query";
import { MemoryRouter } from "react-router";
import { defaultUrlTransform } from "streamdown";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { preferenceSettingsKey } from "#/api/queries/users";
import type {
	ChatFilePart,
	ChatMessage,
	ChatMessagePart,
} from "#/api/typesGenerated";
import {
	MockChatAttachment,
	MockChatFileMetadata,
	MockChatMessage,
} from "#/testHelpers/chatEntities";
import { createDeferred } from "#/testHelpers/deferred";
import { MockPngBase64 } from "#/testHelpers/files";
import {
	flushLayout,
	latestPromptJump,
	scrollByWheel,
	setupMessageScrollerLayout,
	VisibleRows,
	viewport,
	visibleRowsAfterLayout,
} from "#/testHelpers/messageScrollerLayout";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import { server } from "#/testHelpers/server";
import { MessageScroller } from "#/vendor/message-scroller";
import { ConversationTimeline } from "./ConversationTimeline";
import * as stories from "./ConversationTimeline.stories";
import {
	getPendingToolCallIDs,
	parseMessagesWithMergedTools,
} from "./messageParsing";
import {
	attachmentStepMessages,
	buildLiveStatus,
	buildStreamRenderState,
	MockClearedAttachmentMessages,
	MockCollapsedShellPreferences,
	MockLongTurnPageLoads,
	MockMixedAttachmentMessages,
	MockTextBeforeSecondStepMessage,
	MockWebSearchAnswerMessages,
	MockWorkingMessages,
	pinFixtureClock,
	workingFixtureTime,
	workingStepMessages,
} from "./storyFixtures";
import { createEmptyStreamState } from "./streamState";

// jsdom cannot lay out a real diagram.
vi.mock("mermaid", () => ({
	default: {
		initialize: vi.fn(),
		render: vi.fn(async () => ({ svg: "<svg></svg>" })),
	},
}));

type TimelineStage = {
	messages?: ChatMessage[];
	pendingToolCallIDs?: ReadonlySet<string>;
} & Partial<React.ComponentProps<typeof ConversationTimeline>>;

/**
 * Renders the timeline in a MessageScroller, followed by afterTimeline, whose
 * layout effects run after the timeline's.
 */
function renderTimeline(
	initial: TimelineStage = {},
	afterTimeline?: () => React.ReactNode,
) {
	const queryClient = createTestQueryClient();
	queryClient.setQueryDefaults(preferenceSettingsKey, {
		staleTime: Number.POSITIVE_INFINITY,
	});
	queryClient.setQueryData(
		preferenceSettingsKey,
		MockCollapsedShellPreferences,
	);

	const renderStage = ({
		messages = MockWorkingMessages,
		pendingToolCallIDs,
		...props
	}: TimelineStage) => (
		<QueryClientProvider client={queryClient}>
			<MemoryRouter>
				<MessageScroller.Provider autoScroll defaultScrollPosition="end">
					<MessageScroller.Root>
						<MessageScroller.Viewport>
							<MessageScroller.Content>
								<ConversationTimeline
									organizationId="organization-id"
									urlTransform={defaultUrlTransform}
									mcpServers={[]}
									streamTools={[]}
									liveStatus={buildLiveStatus()}
									subagentStatusOverrides={new Map()}
									subagentTitles={new Map()}
									subagentVariants={new Map()}
									parsedMessages={parseMessagesWithMergedTools(messages, {
										pendingToolCallIDs,
									})}
									chatStatus={null}
									hasMoreMessages={false}
									isChatCompleted
									showDesktopPreviews={false}
									hasActiveStream={false}
									isAwaitingFirstStreamChunk={false}
									onSendAskUserQuestionResponse={vi.fn()}
									{...props}
								/>
								{afterTimeline?.()}
							</MessageScroller.Content>
						</MessageScroller.Viewport>
					</MessageScroller.Root>
				</MessageScroller.Provider>
			</MemoryRouter>
		</QueryClientProvider>
	);

	const { rerender } = renderComponent(renderStage(initial));
	return {
		rerenderStage: (stage: TimelineStage) => rerender(renderStage(stage)),
	};
}

beforeEach(() => pinFixtureClock());

const idleLive = { phase: "idle", hasAccumulatedOutput: false } as const;

const mockAssistantNote: ChatMessage = {
	...MockChatMessage,
	id: 2,
	role: "assistant",
	created_at: workingFixtureTime(1),
	content: [{ type: "text", text: "Looking around first." }],
};

/** Text between MockWorkingMessages' two steps, in a row of its own. */
const mockNote: ChatMessage = {
	...MockChatMessage,
	id: 4,
	role: "assistant",
	created_at: workingFixtureTime(5),
	content: [{ type: "text", text: "Found the config." }],
};

// MockWorkingMessages' second step, its result, and the answer, with IDs above
// mockNote's, as rows persisted after it.
const mockLiveStep: ChatMessage = { ...MockWorkingMessages[3], id: 5 };
const mockLiveStepResult: ChatMessage = { ...MockWorkingMessages[4], id: 6 };
const mockAnswerAfterNote: ChatMessage = { ...MockWorkingMessages[5], id: 7 };

/** MockWorkingMessages' second step, called after text with a link. */
const mockLinkBeforeSecondStep: ChatMessage = {
	...MockWorkingMessages[3],
	content: [
		{ type: "text", text: "See [the trial plan](https://docs.example.com)." },
		...(MockWorkingMessages[3].content ?? []),
	],
};

const mockMarkdownAnswerMessages: ChatMessage[] =
	MockClearedAttachmentMessages.map((message) =>
		message.id === 23
			? {
					...message,
					content: [
						{ type: "text", text: "The dashboard **matches** the spec." },
					],
				}
			: message,
	);

const focusCopyCommand = (messageId: number) => {
	const button = within(
		screen.getByTestId(`chat-message-message:${messageId}`),
	).getByRole("button", { name: "Copy command" });
	button.focus();
	return button;
};

describe("ConversationTimeline working blocks", () => {
	it("copies the whole message from the answer that ends a row folded by its work", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();
		renderTimeline({ messages: MockWebSearchAnswerMessages });

		// The row's lead-in text folds into its search's block, and only the
		// answer below the block carries the row's actions.
		await user.click(
			within(screen.getByTestId("chat-message-message:6:1")).getByRole(
				"button",
				{ name: /^Copy message/ },
			),
		);

		expect(writeText).toHaveBeenCalledWith(
			"Looking up the release notes.The workspace runs the latest Coder release.",
		);
	});

	it("copies an answer's Markdown source from the row with its pill", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();
		renderTimeline({ messages: mockMarkdownAnswerMessages });

		await user.click(
			within(screen.getByTestId("chat-message-message:23")).getByRole(
				"button",
				{ name: "Copy message: The dashboard matches the spec." },
			),
		);

		expect(writeText).toHaveBeenCalledWith(
			"The dashboard **matches** the spec.",
		);
	});

	it("keeps an open block mounted as older pages join it", async () => {
		const user = userEvent.setup();
		const { rerenderStage } = renderTimeline({
			messages: MockWorkingMessages.slice(3),
			hasMoreMessages: true,
		});

		await user.click(
			screen.getByRole("button", {
				name: "Worked for at least 8s (1 step or more)",
			}),
		);
		const copyCommand = focusCopyCommand(4);

		rerenderStage({
			messages: MockWorkingMessages.slice(1),
			hasMoreMessages: true,
		});
		expect(copyCommand).toHaveFocus();

		rerenderStage({ messages: MockWorkingMessages });
		expect(copyCommand).toHaveFocus();
	});

	it("keeps an existing step mounted when older rows are prepended", async () => {
		const user = userEvent.setup();
		const { rerenderStage } = renderTimeline({
			messages: MockLongTurnPageLoads[0],
			hasMoreMessages: true,
		});

		await user.click(
			screen.getByRole("button", { name: /Worked for at least/ }),
		);

		rerenderStage({
			messages: MockLongTurnPageLoads[1],
			hasMoreMessages: true,
		});
		const copyCommand = focusCopyCommand(130);

		rerenderStage({ messages: MockLongTurnPageLoads[2] });
		expect(copyCommand).toHaveFocus();
	});

	const textSplitTurn = [
		...MockWorkingMessages.slice(0, 3),
		MockTextBeforeSecondStepMessage,
	];

	it.each([
		[
			"the rest of the turn persists",
			MockWorkingMessages.slice(0, 4),
			MockWorkingMessages,
		],
		[
			"no further messages arrive",
			MockWorkingMessages.slice(0, 4),
			MockWorkingMessages.slice(0, 4),
		],
		[
			"text split the turn's blocks",
			textSplitTurn,
			[...textSplitTurn, ...MockWorkingMessages.slice(4)],
		],
	])(
		"collapses the open block into its turn's one block, keeping its summary focused, at the turn's end when %s",
		async (_, messages, finalMessages) => {
			const user = userEvent.setup();
			const { rerenderStage } = renderTimeline({
				messages,
				pendingToolCallIDs: getPendingToolCallIDs(messages, "running"),
				chatStatus: "running",
				liveStatus: idleLive,
			});

			const summary = screen.getByRole("button", { name: /^Working for/ });
			await user.click(summary);

			rerenderStage({
				messages: finalMessages,
				chatStatus: "waiting",
				liveStatus: idleLive,
			});
			expect(screen.getByRole("button", { name: /^Worked for/ })).toBe(summary);
			expect(summary).toHaveFocus();
			expect(summary).toHaveAttribute("aria-expanded", "false");
		},
	);

	const linkSplitTurn = [
		...MockWorkingMessages.slice(0, 3),
		mockLinkBeforeSecondStep,
	];
	const runningStage = (messages: ChatMessage[]): TimelineStage => ({
		messages,
		pendingToolCallIDs: getPendingToolCallIDs(messages, "running"),
		chatStatus: "running",
		liveStatus: idleLive,
	});

	it.each<
		[string, TimelineStage, (user: UserEvent) => Promise<void>, ChatMessage[]]
	>([
		[
			"a control in an earlier block",
			runningStage(textSplitTurn),
			async (user) => {
				await user.click(screen.getByRole("button", { name: /^Worked for/ }));
				focusCopyCommand(2);
			},
			[...textSplitTurn, ...MockWorkingMessages.slice(4)],
		],
		[
			"a link in text between steps",
			runningStage(linkSplitTurn),
			async () => screen.getByRole("link", { name: "the trial plan" }).focus(),
			[...linkSplitTurn, ...MockWorkingMessages.slice(4)],
		],
		[
			"a control in the turn's last block",
			runningStage(MockWorkingMessages.slice(0, 4)),
			async (user) => {
				await user.click(screen.getByRole("button", { name: /^Working for/ }));
				focusCopyCommand(4);
			},
			MockWorkingMessages,
		],
		[
			"the summary of a block only the stream had",
			{
				messages: [...MockWorkingMessages.slice(0, 3), mockNote],
				chatStatus: "running",
				...buildStreamRenderState(MockWorkingMessages[3].content ?? []),
			},
			async () => screen.getByRole("button", { name: /^Working for/ }).focus(),
			[
				...MockWorkingMessages.slice(0, 3),
				mockNote,
				mockLiveStep,
				mockLiveStepResult,
				mockAnswerAfterNote,
			],
		],
	])(
		"moves focus from %s to its turn's fold at the turn's end",
		async (_, running, focus, finalMessages) => {
			const user = userEvent.setup();
			const { rerenderStage } = renderTimeline(running);
			await focus(user);

			rerenderStage({
				messages: finalMessages,
				chatStatus: "waiting",
				liveStatus: idleLive,
			});
			expect(screen.getByRole("button", { name: /^Worked for/ })).toHaveFocus();
		},
	);

	it("keeps an image the reader opened in a block open as its turn folds", async () => {
		const user = userEvent.setup();
		const mockChart: ChatFilePart = {
			type: "file",
			media_type: "image/png",
			name: "chart.png",
			file_id: "chart-file",
		};
		const [mockCall, mockAttached, mockResult] = attachmentStepMessages({
			id: 2,
			toolCallId: "attach",
			callAt: 1,
			toolName: "attach_file",
			args: { path: "/home/coder/chart.png" },
			file: mockChart,
			result: { name: "chart.png" },
		});
		const messages = [
			MockWorkingMessages[0],
			mockCall,
			// A second image gives the arrow keys a preview to move to.
			{
				...mockAttached,
				content: [
					mockChart,
					{ ...mockChart, name: "trend.png", file_id: "trend-file" },
				],
			},
			mockResult,
		];
		const mockAnswer: ChatMessage = { ...MockWorkingMessages[5], id: 5 };
		const { rerenderStage } = renderTimeline(runningStage(messages));

		await user.click(screen.getByRole("button", { name: /^Working for/ }));
		await user.click(screen.getByRole("button", { name: "View chart.png" }));
		await user.keyboard("{ArrowRight}");
		const lightbox = screen.getByRole("dialog", { name: "Image preview" });
		expect(within(lightbox).getByRole("img")).toHaveAttribute(
			"src",
			expect.stringContaining("trend-file"),
		);

		rerenderStage({
			messages: [...messages, mockAnswer],
			chatStatus: "waiting",
			liveStatus: idleLive,
		});
		expect(screen.getByRole("dialog", { name: "Image preview" })).toBe(
			lightbox,
		);

		// The folded step's other image is unmounted and cannot open.
		await user.keyboard("{ArrowRight}");
		expect(screen.getByRole("dialog", { name: "Image preview" })).toBe(
			lightbox,
		);
	});

	it("keeps focus inside an open live block when its prompt page arrives", async () => {
		const user = userEvent.setup();
		const messages = MockWorkingMessages.slice(1, 4);
		const pendingToolCallIDs = getPendingToolCallIDs(messages, "running");
		const { rerenderStage } = renderTimeline({
			messages,
			pendingToolCallIDs,
			hasMoreMessages: true,
			chatStatus: "running",
			liveStatus: idleLive,
		});

		await user.click(
			screen.getByRole("button", {
				name: "Working for at least 12s (2 steps or more)",
			}),
		);
		const copyCommand = focusCopyCommand(2);

		rerenderStage({
			messages: MockWorkingMessages.slice(0, 4),
			pendingToolCallIDs,
			hasMoreMessages: true,
			chatStatus: "running",
			liveStatus: idleLive,
		});
		expect(copyCommand).toHaveFocus();
	});

	it("keeps an open live-only block mounted when its prompt page arrives", async () => {
		const user = userEvent.setup();
		const stream = buildStreamRenderState([
			{
				type: "reasoning",
				text: "Planning the inspection",
				created_at: workingFixtureTime(2),
			},
		]);
		const { rerenderStage } = renderTimeline({
			messages: [mockAssistantNote],
			hasMoreMessages: true,
			chatStatus: "running",
			...stream,
		});

		const summary = screen.getByRole("button", { name: /^Working/ });
		await user.click(summary);
		expect(summary).toHaveFocus();

		rerenderStage({
			messages: [MockWorkingMessages[0], mockAssistantNote],
			hasMoreMessages: true,
			chatStatus: "running",
			...stream,
		});
		expect(summary).toHaveFocus();
	});

	const mockSecondStepParts = MockWorkingMessages[3].content ?? [];

	it.each<[string, readonly ChatMessagePart[]]>([
		["", mockSecondStepParts],
		[
			" that started after text",
			[
				{
					type: "reasoning",
					text: "Planning the inspection",
					created_at: workingFixtureTime(2),
					completed_at: workingFixtureTime(3),
				},
				{ type: "text", text: "Checking the second step." },
				...mockSecondStepParts,
			],
		],
	])(
		"keeps an open live-only block%s mounted when its prompt page and persisted step arrive together",
		async (_name, content) => {
			const user = userEvent.setup();
			const mockStep: ChatMessage = {
				...MockWorkingMessages[3],
				id: 3,
				content,
			};
			const { rerenderStage } = renderTimeline({
				messages: [mockAssistantNote],
				hasMoreMessages: true,
				chatStatus: "running",
				...buildStreamRenderState(content),
			});

			const summary = screen.getByRole("button", { name: /^Working/ });
			await user.click(summary);

			rerenderStage({
				messages: [MockWorkingMessages[0], mockAssistantNote, mockStep],
				pendingToolCallIDs: new Set(["second"]),
				hasMoreMessages: true,
				chatStatus: "running",
				liveStatus: idleLive,
			});
			expect(summary).toHaveFocus();
		},
	);

	it("keeps an open live block mounted when an older page reveals an earlier block of its turn", async () => {
		const user = userEvent.setup();
		const stage = (messages: ChatMessage[]): TimelineStage => ({
			messages,
			pendingToolCallIDs: new Set(["second"]),
			hasMoreMessages: true,
			chatStatus: "running",
			liveStatus: idleLive,
		});

		const { rerenderStage } = renderTimeline(stage([mockLiveStep]));

		await user.click(
			screen.getByRole("button", {
				name: "Working for at least 8s (1 step or more)",
			}),
		);
		const copyCommand = focusCopyCommand(5);

		// The earlier block takes the head ordinal the live block had.
		rerenderStage(
			stage([...MockWorkingMessages.slice(1, 3), mockNote, mockLiveStep]),
		);
		expect(copyCommand).toHaveFocus();
	});
});

const streamingStage = (
	messages: ChatMessage[],
	toolCallId: string,
	seconds: number,
): TimelineStage => ({
	messages,
	chatStatus: "running",
	...buildStreamRenderState([
		{
			type: "tool-call",
			tool_call_id: toolCallId,
			tool_name: "execute",
			args: { command: `echo ${toolCallId}` },
			created_at: workingFixtureTime(seconds),
		},
	]),
});

const mockRecordedWaitMessages: ChatMessage[] = [
	MockWorkingMessages[0],
	...workingStepMessages({
		id: 2,
		toolCallId: "wait",
		callAt: 1,
		resultAt: 4,
		toolName: "wait_agent",
		args: { chat_id: "computer-use-chat" },
		result: {
			type: "computer_use",
			status: "completed",
			recording_file_id: "recording",
		},
	}),
];

describe("ConversationTimeline live working blocks", () => {
	it("keeps streamed text mounted between the block it closes and the next step's block", () => {
		const messages = MockWorkingMessages.slice(0, 3);
		const note: ChatMessagePart = { type: "text", text: "Trials are running." };
		const { rerenderStage } = renderTimeline({
			messages,
			chatStatus: "running",
			...buildStreamRenderState([note]),
		});

		const summary = screen.getByRole("button", {
			name: "Working for 12s (1 step)",
		});
		summary.focus();
		const liveAssistant = screen.getByTestId("chat-message-live-assistant");

		rerenderStage({
			messages,
			chatStatus: "running",
			...buildStreamRenderState([
				note,
				...(MockWorkingMessages[3].content ?? []),
			]),
		});

		expect(summary).toHaveFocus();
		expect(screen.getByTestId("chat-message-live-assistant")).toBe(
			liveAssistant,
		);
	});

	it("keeps an open block mounted from streaming steps through durable completion", async () => {
		const user = userEvent.setup();
		const { rerenderStage } = renderTimeline(
			streamingStage(MockWorkingMessages.slice(0, 1), "first", 1),
		);

		const summary = screen.getByRole("button", {
			name: "Working for 12s (1 step)",
		});
		await user.click(summary);

		rerenderStage(streamingStage(MockWorkingMessages.slice(0, 3), "second", 5));
		expect(summary).toHaveFocus();

		const copyCommand = focusCopyCommand(2);

		rerenderStage({
			messages: MockWorkingMessages,
			chatStatus: "running",
			streamState: null,
			streamTools: [],
			liveStatus: idleLive,
		});
		expect(copyCommand).toHaveFocus();
	});

	it("keeps the live reasoning mounted in an open block when the answer starts", async () => {
		const user = userEvent.setup();
		const messages = MockWorkingMessages.slice(0, 5);
		const reasoning = {
			type: "reasoning",
			text: "Summarizing the inspection",
			created_at: workingFixtureTime(13),
		} as const;
		const { rerenderStage } = renderTimeline({
			messages,
			chatStatus: "running",
			...buildStreamRenderState([reasoning]),
		});

		await user.click(screen.getByRole("button", { name: /^Working for 12s/ }));
		const thinking = await screen.findByRole("button", {
			name: /Summarizing/,
		});
		thinking.focus();

		rerenderStage({
			messages,
			chatStatus: "running",
			...buildStreamRenderState([
				reasoning,
				{ type: "text", text: "The workspace looks healthy." },
			]),
		});
		expect(thinking).toHaveFocus();
	});

	it("leaves a collapsed block's peek out of the tab order", async () => {
		const user = userEvent.setup();
		renderTimeline({
			messages: mockRecordedWaitMessages,
			chatStatus: "running",
			...buildStreamRenderState([
				{
					type: "tool-call",
					tool_call_id: "next",
					tool_name: "execute",
					args: { command: "echo next" },
					created_at: workingFixtureTime(5),
				},
			]),
		});

		screen.getByRole("button", { name: /^Working for/ }).focus();
		await user.tab();

		expect(document.body).toHaveFocus();
	});

	it.each([
		["focused", (summary: HTMLElement) => summary.focus()],
		// fireEvent.click leaves focus alone, as a Safari click does, so this
		// case tests the toggle alone.
		["expanded", (summary: HTMLElement) => fireEvent.click(summary)],
	])(
		"keeps a block of only reasoning that the reader %s when text follows it",
		(_, engage) => {
			const messages = MockWorkingMessages.slice(0, 5);
			const note: ChatMessagePart = { type: "text", text: "Both passed." };
			const reasoning: ChatMessagePart = {
				type: "reasoning",
				text: "Planning the summary",
				created_at: workingFixtureTime(13),
			};
			const answer: ChatMessagePart = { type: "text", text: "All good." };
			const { rerenderStage } = renderTimeline({
				messages,
				chatStatus: "running",
				...buildStreamRenderState([note, reasoning]),
			});
			const summary = screen.getByRole("button", { name: /^Working for/ });
			engage(summary);

			rerenderStage({
				messages,
				chatStatus: "running",
				...buildStreamRenderState([note, reasoning, answer]),
			});
			expect(screen.getByRole("button", { name: /^Working for/ })).toBe(
				summary,
			);
		},
	);

	it("keeps the live disclosure mounted while the next step starts", () => {
		const messages = MockWorkingMessages.slice(0, 5);
		const { rerenderStage } = renderTimeline({
			messages,
			chatStatus: "running",
			streamState: null,
			streamTools: [],
			liveStatus: { phase: "starting", hasAccumulatedOutput: false },
		});

		const summary = screen.getByRole("button", {
			name: "Working for 12s (2 steps)",
		});
		summary.focus();

		rerenderStage({
			messages,
			chatStatus: "running",
			streamState: createEmptyStreamState(),
			streamTools: [],
			liveStatus: { phase: "streaming", hasAccumulatedOutput: false },
		});
		expect(summary).toHaveFocus();

		rerenderStage({
			messages,
			chatStatus: "running",
			...buildStreamRenderState([
				{
					type: "reasoning",
					text: "Planning the inspection",
					created_at: workingFixtureTime(1),
				},
			]),
		});
		expect(summary).toHaveFocus();
	});

	it("keeps an open promptless block mounted through completion and prompt prepend", async () => {
		const user = userEvent.setup();
		const { rerenderStage } = renderTimeline({
			messages: MockWorkingMessages.slice(1, 4),
			pendingToolCallIDs: new Set(["second"]),
			hasMoreMessages: true,
			chatStatus: "running",
			liveStatus: idleLive,
		});

		const summary = screen.getByRole("button", {
			name: "Working for at least 12s (2 steps or more)",
		});
		await user.click(summary);

		rerenderStage({
			messages: MockWorkingMessages.slice(1),
			hasMoreMessages: true,
			chatStatus: "waiting",
			liveStatus: idleLive,
		});
		expect(summary).toHaveFocus();

		rerenderStage({
			messages: MockWorkingMessages,
			chatStatus: "waiting",
			liveStatus: idleLive,
		});
		expect(summary).toHaveFocus();
	});
});

const mockScrollHistory: ChatMessage[] = Array.from(
	{ length: 8 },
	(_, index) => ({
		...MockChatMessage,
		id: index + 1,
		role: index % 2 === 0 ? "user" : "assistant",
		content: [{ type: "text", text: `History ${index + 1}` }],
	}),
);
const mockSplitTurn: ChatMessage[] = [
	...MockWorkingMessages.slice(0, 3),
	MockTextBeforeSecondStepMessage,
	...MockWorkingMessages.slice(4),
].map((message) => ({ ...message, id: message.id + 10 }));
const mockPendingPrompt = { ...mockSplitTurn[0], id: Number.MAX_SAFE_INTEGER };
const mockLongReply = Array.from({ length: 12 }, (_, index) => ({
	...mockAssistantNote,
	id: 20 + index,
}));
const historyRowIds = new Set(
	mockScrollHistory.map((message) => `message:${message.id}`),
);

// message:14 is the reply between the steps.
const scrollRowHeight = (messageId: string) => {
	if (historyRowIds.has(messageId)) {
		return 100;
	}
	return messageId === "message:14" ? 200 : 40;
};

const CommitScrollTop: React.FC<{ onCommit: (scrollTop: number) => void }> = ({
	onCommit,
}) => {
	useLayoutEffect(() => {
		onCommit(viewport().scrollTop);
	});
	return null;
};

const startingStage = (messages: ChatMessage[]): TimelineStage => ({
	messages,
	chatStatus: "running",
	liveStatus: { phase: "starting", hasAccumulatedOutput: false },
});

describe("ConversationTimeline in a MessageScroller", () => {
	setupMessageScrollerLayout({ rowHeight: scrollRowHeight });

	const renderWithVisibleRows = (messages = mockScrollHistory) =>
		renderTimeline({ messages }, () => <VisibleRows />);

	const renderReconnectedHistory = async () => {
		const { rerenderStage } = renderWithVisibleRows(
			mockScrollHistory.slice(0, 6),
		);
		await flushLayout();
		rerenderStage({ messages: mockScrollHistory, chatStatus: "waiting" });
		return rerenderStage;
	};

	it("keeps the reader's place when the first reply in an empty chat finishes", async () => {
		const { rerenderStage } = renderWithVisibleRows([]);
		rerenderStage({ messages: [mockPendingPrompt] });
		await flushLayout();
		const messages = [
			mockScrollHistory[0],
			...mockScrollHistory
				.slice(1)
				.map((row) => ({ ...row, role: "assistant" as const })),
		];
		rerenderStage(startingStage(messages));
		await flushLayout();
		scrollByWheel(-200);
		const reading = await visibleRowsAfterLayout();
		expect(reading[0]).toBe("message:4");
		rerenderStage({ messages, chatStatus: "waiting" });
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	it("pins an edited prompt immediately even when the replacement adds more rows than it removes", async () => {
		const { rerenderStage } = renderWithVisibleRows(
			mockScrollHistory.slice(0, 7),
		);
		await flushLayout();
		scrollByWheel(-200);
		await flushLayout();
		const history = mockScrollHistory.slice(0, 6);
		rerenderStage(startingStage([...history, mockPendingPrompt]));
		expect(await visibleRowsAfterLayout()).toEqual([
			`message:${mockPendingPrompt.id}`,
			"live-assistant",
		]);
		scrollByWheel(-400);
		const reading = await visibleRowsAfterLayout();
		rerenderStage({
			messages: [...history, mockSplitTurn[0], mockSplitTurn[5]],
			chatStatus: "waiting",
		});
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	it.each([
		[
			"follows a completed turn received on reconnect",
			"waiting",
			false,
			["message:6", "message:7", "message:8", "message:11", "message:16"],
		],
		[
			"pins a running turn received with its first reply",
			"running",
			false,
			["message:11", "message:16"],
		],
		[
			"keeps a sent prompt pinned when the reply arrives with confirmation",
			"waiting",
			true,
			["message:11", "message:16"],
		],
	] as const)("%s", async (_, chatStatus, sent, expected) => {
		const { rerenderStage } = renderWithVisibleRows();
		await flushLayout();
		if (sent) {
			rerenderStage({ messages: [...mockScrollHistory, mockPendingPrompt] });
			await flushLayout();
		}
		rerenderStage({
			messages: [...mockScrollHistory, mockSplitTurn[0], mockSplitTurn[5]],
			chatStatus,
		});
		expect(await visibleRowsAfterLayout()).toEqual(expected);
	});

	it.each([
		[
			"restores its pin after a failed send",
			mockScrollHistory,
			0,
			["message:7", "message:8"],
		],
		[
			"restores its pin after a failed edit",
			mockScrollHistory.slice(0, 6),
			0,
			["message:7", "message:8"],
		],
		[
			"keeps the reader just above it after a failed send",
			mockScrollHistory,
			-250,
			["message:6", "message:7", "message:8"],
		],
	] as const)(
		"opens on a short completed turn and %s",
		async (_, history, delta, expected) => {
			const completed: TimelineStage = {
				messages: mockScrollHistory,
				chatStatus: "waiting",
			};
			const { rerenderStage } = renderTimeline(completed, () => (
				<VisibleRows />
			));
			expect(await visibleRowsAfterLayout()).toEqual([
				"message:7",
				"message:8",
			]);

			rerenderStage({ messages: [...history, mockPendingPrompt] });
			expect(await visibleRowsAfterLayout()).toEqual([
				`message:${mockPendingPrompt.id}`,
			]);
			if (delta) {
				scrollByWheel(delta);
				await flushLayout();
			}
			rerenderStage(completed);
			expect(await visibleRowsAfterLayout()).toEqual(expected);
		},
	);

	it("opens at the latest output when the last turn already overflows", async () => {
		renderWithVisibleRows([...mockScrollHistory, ...mockLongReply]);
		expect(await visibleRowsAfterLayout()).toContain(
			`message:${mockLongReply.at(-1)?.id}`,
		);
	});

	it("opens on the running prompt without jumping back to it on completion", async () => {
		const messages = [...mockScrollHistory, mockSplitTurn[0], mockSplitTurn[5]];
		const { rerenderStage } = renderTimeline(
			{ messages, chatStatus: "running" },
			() => <VisibleRows />,
		);
		expect(await visibleRowsAfterLayout()).toEqual([
			"message:11",
			"message:16",
		]);

		scrollByWheel(-300);
		const reading = await visibleRowsAfterLayout();
		rerenderStage({
			messages: [...messages, ...mockLongReply],
			chatStatus: "waiting",
		});
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	it("keeps the reader in history when an incoming prompt precedes its running status", async () => {
		const { rerenderStage } = renderWithVisibleRows();
		await flushLayout();
		scrollByWheel(-200);
		const reading = await visibleRowsAfterLayout();
		const messages = [...mockScrollHistory, mockSplitTurn[0]];
		rerenderStage({ messages, chatStatus: "waiting" });
		expect(await visibleRowsAfterLayout()).toEqual(reading);

		rerenderStage(startingStage(messages));
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	it("does not pin a historical prompt exposed by truncating the transcript", async () => {
		const { rerenderStage } = renderWithVisibleRows();
		await flushLayout();
		scrollByWheel(-800);
		const reading = await visibleRowsAfterLayout();
		rerenderStage({ messages: mockScrollHistory.slice(0, 5) });
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	it("restores prior messages and follows new output when a pending send disappears", async () => {
		const rerenderStage = await renderReconnectedHistory();
		const reading = await visibleRowsAfterLayout();
		rerenderStage({ messages: [...mockScrollHistory, mockPendingPrompt] });
		await flushLayout();
		rerenderStage({ messages: mockScrollHistory });
		expect(await visibleRowsAfterLayout()).toEqual(reading);

		// Grow past the space the pending prompt used to reserve.
		rerenderStage({ messages: [...mockScrollHistory, ...mockLongReply] });
		expect(await visibleRowsAfterLayout()).toContain(
			`message:${mockLongReply.at(-1)?.id}`,
		);
	});

	it("does not mistake a restored turn from this session for edit confirmation", async () => {
		const { rerenderStage } = renderWithVisibleRows();
		const messages = [...mockScrollHistory, mockSplitTurn[0], mockSplitTurn[5]];
		rerenderStage({ messages, chatStatus: "waiting" });
		const reading = await visibleRowsAfterLayout();
		rerenderStage({
			messages: [...mockScrollHistory.slice(0, 4), mockPendingPrompt],
		});
		await flushLayout();

		rerenderStage({ messages, chatStatus: "waiting" });
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	it("treats a pending edit as a new send, not confirmation of the previous send", async () => {
		const { rerenderStage } = renderWithVisibleRows();
		rerenderStage({ messages: [...mockScrollHistory, mockPendingPrompt] });
		await flushLayout();
		const history = mockScrollHistory.slice(0, 6);
		const mockPendingEdit = {
			...mockPendingPrompt,
			id: Number.MAX_SAFE_INTEGER - 1,
		};
		rerenderStage({ messages: [...history, mockPendingEdit] });
		await flushLayout();
		scrollByWheel(-800);
		const reading = await visibleRowsAfterLayout();
		rerenderStage({ messages: [...history, mockSplitTurn[0]] });
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	it("keeps the anchored prompt in place in the commit that merges its turn's blocks", async () => {
		const committedScrollTops: number[] = [];
		const { rerenderStage } = renderTimeline(
			{ messages: mockScrollHistory },
			() => (
				<CommitScrollTop onCommit={(top) => committedScrollTops.push(top)} />
			),
		);
		await flushLayout();
		// The prompt arrives with the Thinking row, which anchors it.
		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		await flushLayout();
		const running = [...mockScrollHistory, ...mockSplitTurn.slice(0, 4)];
		rerenderStage({
			messages: running,
			pendingToolCallIDs: getPendingToolCallIDs(running, "running"),
			chatStatus: "running",
			liveStatus: idleLive,
		});
		await flushLayout();
		const anchoredScrollTop = viewport().scrollTop;
		committedScrollTops.length = 0;

		// The turn ends: its blocks and the reply between them fold into one
		// block, and the timeline below the prompt shrinks by 200px.
		rerenderStage({
			messages: [...mockScrollHistory, ...mockSplitTurn],
			chatStatus: "waiting",
			liveStatus: idleLive,
		});

		expect(committedScrollTops).toEqual([anchoredScrollTop]);
	});

	it.each([
		[
			"a prompt that arrives before the running status",
			mockScrollHistory,
			mockSplitTurn[0],
		],
		[
			"an edit that replaces several rows",
			mockScrollHistory.slice(0, 6),
			mockPendingPrompt,
		],
	] as const)("pins %s", async (_, history, message) => {
		const { rerenderStage } = renderWithVisibleRows();
		await flushLayout();
		rerenderStage({ messages: [...history, message] });
		expect(await visibleRowsAfterLayout()).toEqual([`message:${message.id}`]);
	});

	it("does not pull a reader back to the prompt when the first tool replaces Thinking", async () => {
		const { rerenderStage } = renderWithVisibleRows();
		rerenderStage({
			messages: [...mockScrollHistory, mockPendingPrompt],
		});
		await flushLayout();
		scrollByWheel(-400);
		const reading = await visibleRowsAfterLayout();

		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		await flushLayout();
		rerenderStage(
			startingStage([...mockScrollHistory, ...mockSplitTurn.slice(0, 3)]),
		);
		expect(await visibleRowsAfterLayout()).toEqual(reading);
	});

	const pinConfirmedPrompt = async () => {
		const { rerenderStage } = renderWithVisibleRows(
			mockScrollHistory.slice(0, 6),
		);
		await flushLayout();
		rerenderStage(startingStage(mockScrollHistory.slice(0, 7)));
		expect((await visibleRowsAfterLayout())[0]).toBe("message:7");
		return rerenderStage;
	};

	const swipe =
		(...moves: Pick<React.Touch, "clientX" | "clientY">[]) =>
		(messages: HTMLElement) => {
			fireEvent.touchStart(messages, {
				touches: [{ clientX: 200, clientY: 100 }],
			});
			for (const move of moves) {
				fireEvent.touchMove(messages, { touches: [move] });
			}
		};

	it.each([
		["pins the next prompt after a short reply", undefined, "message:11"],
		[
			"pins the next prompt after a wheel down at the bottom",
			(messages: HTMLElement) => fireEvent.wheel(messages, { deltaY: 100 }),
			"message:11",
		],
		[
			"pins the next prompt after a horizontal wheel gesture",
			(messages: HTMLElement) => fireEvent.wheel(messages, { deltaX: 100 }),
			"message:11",
		],
		[
			"pins the next prompt after a horizontal wheel gesture with vertical drift",
			(messages: HTMLElement) =>
				fireEvent.wheel(messages, { deltaX: 100, deltaY: -1 }),
			"message:11",
		],
		[
			"pins the next prompt after a horizontal swipe with vertical drift",
			swipe({ clientX: 150, clientY: 100 }, { clientX: 100, clientY: 102 }),
			"message:11",
		],
		[
			"keeps the reader's place after a partial reversal of an upward swipe",
			swipe({ clientX: 200, clientY: 50 }, { clientX: 200, clientY: 75 }),
			"message:7",
		],
		[
			"keeps the reader's place when the viewport moves before the passive wheel handler",
			(messages: HTMLElement) => {
				fireEvent.scroll(messages);
				messages.scrollTop -= 55;
				fireEvent.wheel(messages, { deltaX: 100, deltaY: -55 });
				fireEvent.scroll(messages);
			},
			"message:6",
		],
	] as const)("%s", async (_, gesture, expected) => {
		const rerenderStage = await pinConfirmedPrompt();
		rerenderStage({ messages: mockScrollHistory, chatStatus: "waiting" });
		expect((await visibleRowsAfterLayout())[0]).toBe("message:7");

		gesture?.(viewport());
		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		expect((await visibleRowsAfterLayout())[0]).toBe(expected);
	});

	it("keeps the reader on a reply that extends below the viewport", async () => {
		const rerenderStage = await pinConfirmedPrompt();
		const messages = [...mockScrollHistory, ...mockLongReply];
		rerenderStage({ messages, chatStatus: "waiting" });
		expect((await visibleRowsAfterLayout())[0]).toBe("message:7");

		const mockNextPrompt = { ...mockSplitTurn[0], id: 32 };
		rerenderStage(startingStage([...messages, mockNextPrompt]));
		expect((await visibleRowsAfterLayout())[0]).toBe("message:7");
	});

	it.each([
		[
			"keeps a jump to an earlier prompt when a new turn starts",
			"previous",
			"message:5",
		],
		[
			"keeps Next selected after panning horizontally in the previous turn",
			"pan-then-next",
			"message:7",
		],
		[
			"resumes following when a wheel back to the bottom interrupts Previous",
			"interrupt-previous",
			"message:11",
		],
		[
			"resumes following after Next and a wheel down at the bottom",
			"next-then-wheel",
			"message:11",
		],
	] as const)("%s", async (_, navigation, expected) => {
		const user = userEvent.setup();
		const rerenderStage = await pinConfirmedPrompt();
		await act(() => user.click(latestPromptJump("previous")));
		expect((await visibleRowsAfterLayout())[0]).toBe("message:5");
		if (navigation === "pan-then-next") {
			fireEvent.wheel(viewport(), { deltaX: 100, deltaY: 1 });
		}
		if (navigation === "interrupt-previous") {
			const messages = viewport();
			fireEvent.wheel(messages, { deltaY: 800 });
			// Firefox can finish the jump before dispatching the wheel's scroll.
			fireEvent(messages, new Event("scrollend"));
			messages.scrollTop += 800;
			fireEvent.scroll(messages);
		} else if (navigation !== "previous") {
			await act(() => user.click(latestPromptJump("next")));
			fireEvent.scroll(viewport());
			expect((await visibleRowsAfterLayout())[0]).toBe("message:7");
		}
		if (navigation === "next-then-wheel") {
			fireEvent.wheel(viewport(), { deltaY: 100 });
		}

		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		expect((await visibleRowsAfterLayout())[0]).toBe(expected);
	});

	it("keeps the confirmed prompt reachable after Previous, Next, then Previous", async () => {
		const user = userEvent.setup();
		await pinConfirmedPrompt();
		await act(() => user.click(latestPromptJump("previous")));
		expect((await visibleRowsAfterLayout())[0]).toBe("message:5");
		await act(() => user.click(latestPromptJump("next")));
		expect((await visibleRowsAfterLayout())[0]).toBe("message:7");
		await act(() => user.click(latestPromptJump("previous")));
		expect((await visibleRowsAfterLayout())[0]).toBe("message:5");

		scrollByWheel(800);
		expect((await visibleRowsAfterLayout())[0]).toBe("message:7");
	});

	it("keeps the edited prompt in view when a completed turn replaces the pinned turn", async () => {
		const rerenderStage = await pinConfirmedPrompt();
		rerenderStage({
			messages: [
				...mockScrollHistory.slice(0, 6),
				mockSplitTurn[0],
				...mockLongReply,
			],
			chatStatus: "waiting",
		});
		expect((await visibleRowsAfterLayout())[0]).toBe("message:11");
	});

	const jumpBackDuringSend = async () => {
		const user = userEvent.setup();
		const rerenderStage = await renderReconnectedHistory();
		rerenderStage({ messages: [...mockScrollHistory, mockPendingPrompt] });
		await flushLayout();
		const pinned = viewport().scrollTop;
		await act(() => user.click(latestPromptJump("previous")));
		expect((await visibleRowsAfterLayout())[0]).toBe("message:7");
		return { rerenderStage, pinned, jumped: viewport().scrollTop };
	};

	it("stays on the previous prompt through confirmation but lets the reader scroll back to the sent prompt", async () => {
		const { rerenderStage, pinned, jumped } = await jumpBackDuringSend();
		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		await flushLayout();
		expect(viewport().scrollTop).toBe(jumped);

		scrollByWheel(800);
		await flushLayout();
		expect(viewport().scrollTop).toBe(pinned);
		rerenderStage(
			startingStage([...mockScrollHistory, ...mockSplitTurn.slice(0, 3)]),
		);
		await flushLayout();
		expect(viewport().scrollTop).toBe(pinned);
	});

	it("scrolls back to the sent prompt when confirmation removes the previous jump target", async () => {
		const { rerenderStage } = await jumpBackDuringSend();
		rerenderStage({
			messages: [...mockScrollHistory.slice(0, 6), ...mockSplitTurn],
			chatStatus: "waiting",
		});
		await flushLayout();
		scrollByWheel(800);
		expect((await visibleRowsAfterLayout())[0]).toBe("message:11");
	});

	it("keeps the sent prompt pinned when the reader scrolls back before confirmation", async () => {
		const { rerenderStage, pinned } = await jumpBackDuringSend();
		scrollByWheel(800);
		await flushLayout();
		expect(viewport().scrollTop).toBe(pinned);

		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		await act(() => Promise.resolve());
		expect(viewport().scrollTop).toBe(pinned);
	});

	it.each([
		["after receiving a completed turn on reconnect", false],
		["after a failed send", true],
	] as const)(
		"releases space for the previous jump %s",
		async (_, failedSend) => {
			const user = userEvent.setup();
			if (failedSend) {
				const { rerenderStage, jumped } = await jumpBackDuringSend();
				rerenderStage({ messages: mockScrollHistory });
				await flushLayout();
				expect(viewport().scrollTop).toBe(jumped);
			} else {
				await renderReconnectedHistory();
				await flushLayout();
				await act(() => user.click(latestPromptJump("next")));
				expect((await visibleRowsAfterLayout())[0]).toBe("message:7");
			}

			await act(() => user.click(latestPromptJump("previous")));
			await flushLayout();
			scrollByWheel(800);
			expect((await visibleRowsAfterLayout())[0]).toBe("message:5");
		},
	);

	it("keeps the reader's place just above a pinned prompt as the reply grows", async () => {
		const { rerenderStage } = renderWithVisibleRows();
		const messages = [...mockScrollHistory, mockSplitTurn[0]];
		rerenderStage(startingStage(messages));
		await flushLayout();
		scrollByWheel(-100);
		rerenderStage({ messages: [...messages, mockSplitTurn[5]] });

		expect((await visibleRowsAfterLayout())[0]).toBe("message:8");
	});

	it("scrolls a prompt sent from the end of the transcript straight to its anchor", async () => {
		const { rerenderStage } = renderTimeline({ messages: mockScrollHistory });
		await flushLayout();
		const scrollTo = vi.mocked(Element.prototype.scrollTo);
		scrollTo.mockClear();

		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		await act(() => Promise.resolve());

		expect(scrollTo.mock.calls).toEqual([
			[expect.objectContaining({ top: viewport().scrollTop })],
		]);
	});
});

describe("ConversationTimeline working block peek in a MessageScroller", () => {
	// The block's summary row, plus its peek's two rows while it shows.
	let blockHeight = 102;
	setupMessageScrollerLayout({
		rowHeight: (messageId) =>
			messageId.startsWith("working:")
				? blockHeight
				: scrollRowHeight(messageId),
	});

	const renderPeekingTurn = async () => {
		const committedScrollTops: number[] = [];
		const { rerenderStage } = renderTimeline(
			{ messages: mockScrollHistory },
			() => (
				<>
					<CommitScrollTop onCommit={(top) => committedScrollTops.push(top)} />
					<VisibleRows />
				</>
			),
		);
		await flushLayout();
		rerenderStage(startingStage([...mockScrollHistory, mockSplitTurn[0]]));
		await flushLayout();
		const messages = [...mockScrollHistory, ...mockSplitTurn.slice(0, 3)];
		blockHeight = 102;
		rerenderStage(streamingStage(messages, "next", 5));
		await flushLayout();
		return { rerenderStage, messages, committedScrollTops };
	};

	it("keeps the anchored prompt in place in the commit where its block's peek ends", async () => {
		const { rerenderStage, messages, committedScrollTops } =
			await renderPeekingTurn();
		const anchoredScrollTop = viewport().scrollTop;
		committedScrollTops.length = 0;

		blockHeight = 40;
		rerenderStage({
			messages,
			chatStatus: "running",
			...buildStreamRenderState([
				{ type: "text", text: "The workspace looks healthy." },
			]),
		});

		expect(committedScrollTops).toEqual([anchoredScrollTop]);
	});

	it("keeps the anchored prompt in place in the commit where its block's peek loses a row", async () => {
		const { rerenderStage, messages, committedScrollTops } =
			await renderPeekingTurn();
		const read = (toolCallId: string, id: number) =>
			workingStepMessages({
				id,
				toolCallId,
				callAt: 6,
				resultAt: 6,
				toolName: "read_file",
				args: { path: `/home/coder/${toolCallId}.ts` },
				result: { content: toolCallId },
			});
		const first = read("one", 30);
		const second = read("two", 32);
		blockHeight = 134;
		rerenderStage({
			messages: [...messages, ...first],
			chatStatus: "running",
			...buildStreamRenderState(second[0].content),
		});
		await flushLayout();
		const anchoredScrollTop = viewport().scrollTop;
		committedScrollTops.length = 0;

		// The persisted read joins the one before it in a group.
		blockHeight = 102;
		rerenderStage({
			messages: [...messages, ...first, ...second],
			chatStatus: "running",
		});

		expect(committedScrollTops).toEqual([anchoredScrollTop]);
	});

	it("reveals the expanded block when the reader toggles its summary", async () => {
		const user = userEvent.setup();
		await renderPeekingTurn();

		blockHeight = 300;
		await user.click(screen.getByRole("button", { name: /^Working for/ }));

		expect(await visibleRowsAfterLayout()).toEqual([
			`message:${mockSplitTurn[0].id}`,
			`working:live:message:${mockSplitTurn[0].id}:0`,
		]);
	});
});

describe("ConversationTimeline lightboxes", () => {
	it("keeps the image open while navigating to remote text and lets Escape cancel navigation", async () => {
		const user = userEvent.setup();
		const response = createDeferred<undefined>();
		server.use(
			http.get("/api/v2/chats/files/notes", async () => {
				await response.promise;
				return HttpResponse.text("Release notes");
			}),
		);
		renderTimeline({
			messages: [
				{
					...MockWorkingMessages[0],
					content: [
						{ type: "file", media_type: "image/png", file_id: "photo" },
						{
							type: "file",
							media_type: "text/plain",
							file_id: "notes",
							name: "notes.txt",
						},
					],
				},
			],
		});
		const image = screen.getByRole("button", { name: "View Attached image" });
		await user.click(image);
		await user.keyboard("{ArrowRight}");
		const loading = await screen.findByText("Loading attachment preview…");
		expect(screen.getByRole("dialog", { name: "Image preview" })).toHaveFocus();
		await user.keyboard("{Escape}");
		await waitFor(() => expect(loading).not.toBeInTheDocument());
		response.resolve(undefined);
		await waitFor(() => expect(image).toHaveFocus());
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("keeps the open lightbox and its focus return when a text attachment preview loads after it opened", async () => {
		const user = userEvent.setup();
		const notesResponse = createDeferred<undefined>();
		server.use(
			http.get("/api/v2/chats/files/notes", async () => {
				await notesResponse.promise;
				return HttpResponse.text("Release notes");
			}),
		);
		const mockNotesPrompt: ChatMessage = {
			...MockWorkingMessages[0],
			content: [
				{
					type: "file",
					media_type: "text/plain",
					file_id: "notes",
					name: "notes.txt",
				},
				{ type: "file", media_type: "image/png", file_id: "photo" },
			],
		};
		renderTimeline({ messages: [mockNotesPrompt] });

		await user.click(screen.getByRole("button", { name: "View notes.txt" }));
		const loading = screen.getByText("Loading attachment preview…");
		const image = screen.getByRole("button", { name: "View Attached image" });
		await user.click(image);
		const lightbox = screen.getByRole("dialog", { name: "Image preview" });

		notesResponse.resolve(undefined);
		await waitForElementToBeRemoved(loading);
		expect(screen.getByRole("dialog")).toBe(lightbox);
		await user.keyboard("{Escape}");
		await waitFor(() => expect(image).toHaveFocus());
	});

	it("opens a diagram in a Markdown attachment's preview over that preview", async () => {
		const user = userEvent.setup();
		server.use(
			http.get("/api/v2/chats/files/plan", () =>
				HttpResponse.text("```mermaid\ngraph TD\n  A --> B\n```"),
			),
		);
		const mockPlanPrompt: ChatMessage = {
			...MockWorkingMessages[0],
			content: [
				{
					type: "file",
					media_type: "text/markdown",
					file_id: "plan",
					name: "plan.md",
				},
			],
		};
		renderTimeline({ messages: [mockPlanPrompt] });

		await user.click(screen.getByRole("button", { name: "View plan.md" }));
		await user.click(
			await screen.findByRole("button", { name: "View diagram full size" }),
		);
		expect(
			screen.getByRole("dialog", { name: "Diagram preview" }),
		).toHaveFocus();
	});
});

const mockImageMessage: ChatMessage = {
	...MockChatMessage,
	content: [{ type: "file", media_type: "image/png", data: MockPngBase64 }],
};

const mockInlineTextMessage: ChatMessage = {
	...MockChatMessage,
	content: [{ type: "file", media_type: "text/plain", data: btoa("hello") }],
};

const mockTextFilesMessage: ChatMessage = {
	...MockChatMessage,
	content: [
		{
			type: "file",
			media_type: "text/plain",
			name: "first.txt",
			data: btoa("first"),
		},
		{
			type: "file",
			media_type: "text/plain",
			name: "second.txt",
			data: btoa("second"),
		},
	],
};

const mockStoredTextMessage: ChatMessage = {
	...MockChatMessage,
	content: [MockChatAttachment.file],
};

const mockNewerUploadMessages: ChatMessage[] = [
	...MockMixedAttachmentMessages,
	{
		...MockChatMessage,
		id: 30,
		content: [{ type: "file", media_type: "image/png", file_id: "newer-file" }],
	},
];

const mockLinkedSpecAndNewerFiles = ["spec-file", "newer-file"].map((id) => ({
	...MockChatFileMetadata,
	id,
}));

const mockLiveReportFile: ChatFilePart = {
	...MockChatAttachment.file,
	name: "report.txt",
	file_id: "report",
};
const mockAttachReportCall: ChatMessagePart = {
	type: "tool-call",
	tool_call_id: "attach-report",
	tool_name: "attach_file",
	args: { path: "/home/coder/report.txt" },
	created_at: workingFixtureTime(1),
};
const mockAttachNotesCall: ChatMessagePart = {
	...mockAttachReportCall,
	tool_call_id: "attach-notes",
	args: { path: "/home/coder/notes.txt" },
	created_at: workingFixtureTime(3),
};

describe("ConversationTimeline attachment previews", () => {
	it("fetches a live file attached where an earlier one just persisted", async () => {
		const user = userEvent.setup();
		const requestedFileIds: string[] = [];
		server.use(
			http.get("/api/v2/chats/files/:fileId", ({ params }) => {
				requestedFileIds.push(String(params.fileId));
				return HttpResponse.text(`${params.fileId} contents`);
			}),
		);
		const prompt = MockWorkingMessages.slice(0, 1);
		const { rerenderStage } = renderTimeline({
			messages: prompt,
			chatStatus: "running",
			...buildStreamRenderState([mockAttachReportCall, mockLiveReportFile]),
		});
		await user.click(screen.getByRole("button", { name: /^Working for/ }));
		await user.click(screen.getByRole("button", { name: "View report.txt" }));
		await screen.findByRole("dialog");
		await user.keyboard("{Escape}");

		rerenderStage({
			messages: [
				...prompt,
				...attachmentStepMessages({
					id: 2,
					toolCallId: "attach-report",
					callAt: 1,
					toolName: "attach_file",
					args: { path: "/home/coder/report.txt" },
					file: mockLiveReportFile,
					result: { name: "report.txt" },
				}),
			],
			chatStatus: "running",
			...buildStreamRenderState([mockAttachNotesCall, MockChatAttachment.file]),
		});
		await user.click(screen.getByRole("button", { name: "View notes.txt" }));
		await screen.findByRole("dialog");

		expect(requestedFileIds).toEqual([
			"report",
			MockChatAttachment.file.file_id,
		]);
	});

	it.each([
		["an image", mockImageMessage, "View Attached image"],
		["a text file", mockInlineTextMessage, "View text attachment"],
	])(
		"returns keyboard focus to %s attachment once its preview closes",
		async (_, message, name) => {
			const user = userEvent.setup();
			renderTimeline({ messages: [message] });

			const attachment = screen.getByRole("button", { name });
			attachment.focus();
			await user.keyboard("{Enter}");
			await screen.findByRole("dialog");
			await user.keyboard("{Escape}");

			await waitFor(() => expect(attachment).toHaveFocus());
		},
	);

	it("opens the next text file in a new preview", async () => {
		const user = userEvent.setup();
		renderTimeline({ messages: [mockTextFilesMessage] });
		await user.click(screen.getByRole("button", { name: "View first.txt" }));
		const first = screen.getByRole("dialog", { name: "first.txt" });

		await user.keyboard("{ArrowRight}");

		// A reused dialog would keep the first file's scroll position.
		expect(screen.getByRole("dialog", { name: "second.txt" })).not.toBe(first);
	});

	it("marks a text file expired for the timeline once the turn pill's view finds it deleted", async () => {
		const user = userEvent.setup();
		const requestedFileIds: string[] = [];
		server.use(
			http.get("/api/v2/chats/files/:fileId", ({ params }) => {
				requestedFileIds.push(String(params.fileId));
				return new HttpResponse(null, { status: 404 });
			}),
		);
		renderTimeline({ messages: MockMixedAttachmentMessages });

		await user.click(screen.getByRole("button", { name: "Attachments (4)" }));
		await user.click(
			screen.getByRole("button", { name: "findings.md View file" }),
		);

		expect(
			await screen.findByRole("button", {
				name: "findings.md Attachment expired",
			}),
		).toHaveFocus();

		await user.keyboard("{Escape}");
		const blocks = screen.getAllByRole("button", { name: /^Worked for/ });
		await user.click(blocks[blocks.length - 1]);

		// A view the timeline's copy still offers would request the file again.
		for (const view of screen.queryAllByRole("button", {
			name: "View findings.md",
		})) {
			await user.click(view);
		}
		expect(requestedFileIds).toEqual(["findings-file"]);
	});

	it("keeps focus on a download card in the turn pill when its file expires", async () => {
		const user = userEvent.setup();
		const { rerenderStage } = renderTimeline({
			messages: mockNewerUploadMessages,
			chatFiles: mockLinkedSpecAndNewerFiles,
		});
		await user.click(screen.getByRole("button", { name: "Attachments (4)" }));
		screen.getByRole("link", { name: /spec\.pdf/ }).focus();

		rerenderStage({
			messages: mockNewerUploadMessages,
			chatFiles: mockLinkedSpecAndNewerFiles.slice(1),
		});

		expect(
			await screen.findByRole("button", {
				name: "spec.pdf Attachment expired",
			}),
		).toHaveFocus();
	});

	it("returns keyboard focus to a text file that loads after focus moves on", async () => {
		const user = userEvent.setup();
		const download = createDeferred<string>();
		server.use(
			http.get("/api/v2/chats/files/:fileId", async () =>
				HttpResponse.text(await download.promise),
			),
		);
		renderTimeline({ messages: [mockStoredTextMessage] });

		const attachment = screen.getByRole("button", { name: "View notes.txt" });
		attachment.focus();
		await user.keyboard("{Enter}");
		await user.tab();
		expect(attachment).not.toHaveFocus();
		download.resolve("hello");
		await screen.findByRole("dialog");
		await user.keyboard("{Escape}");

		await waitFor(() => expect(attachment).toHaveFocus());
	});

	it("probes each failed image file ID once across repeated messages", async () => {
		const requestedFileIds: string[] = [];
		server.use(
			http.get("/api/v2/chats/files/:fileId", ({ params }) => {
				requestedFileIds.push(String(params.fileId));
				return new HttpResponse(null, {
					status: params.fileId === "expired" ? 404 : 500,
				});
			}),
		);
		renderTimeline({
			messages: [1, 2].map(
				(id): ChatMessage => ({
					...MockChatMessage,
					id,
					content: [
						{
							type: "file",
							media_type: "image/png",
							file_id: "expired",
							name: `expired-${id}.png`,
						},
						{
							type: "file",
							media_type: "image/png",
							file_id: "failed",
							name: `failed-${id}.png`,
						},
					],
				}),
			),
		});

		for (const name of [
			"expired-1.png",
			"failed-1.png",
			"expired-2.png",
			"failed-2.png",
		]) {
			fireEvent.error(screen.getByRole("img", { name }));
		}
		await waitFor(() =>
			expect(requestedFileIds.toSorted()).toEqual(["expired", "failed"]),
		);
	});
});

describe("ConversationTimeline attachment targets", () => {
	const {
		AssistantMessageWithImage,
		AssistantMessageWithMismatchedExtensionFile,
		AssistantMessageWithUnnamedDownloadableFile,
		UserMessageWithDownloadableFile,
	} = composeStories(stories);

	it.each([
		{
			contract: "downloads the user attachment from its file endpoint",
			Story: UserMessageWithDownloadableFile,
			name: "Download deployment-report.pdf",
			attribute: "href",
			value: "/api/v2/chats/files/storybook-user-deployment-report",
		},
		{
			contract: "downloads the assistant image from its inline data",
			Story: AssistantMessageWithImage,
			name: "Download generated-image.png",
			attribute: "href",
			value: `data:image/png;base64,${MockPngBase64}`,
		},
		{
			contract: "downloads an unnamed assistant PDF as attachment.pdf",
			Story: AssistantMessageWithUnnamedDownloadableFile,
			name: "Download Attached file",
			attribute: "download",
			value: "attachment.pdf",
		},
		{
			contract:
				"keeps the supplied filename when its extension differs from the media type",
			Story: AssistantMessageWithMismatchedExtensionFile,
			name: "Download release-notes.txt",
			attribute: "download",
			value: "release-notes.txt",
		},
	])("$contract", async ({ Story, name, attribute, value }) => {
		const user = userEvent.setup();
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<Story />
			</QueryClientProvider>,
		);
		if (Story !== UserMessageWithDownloadableFile) {
			await user.click(screen.getByRole("button", { name: "Attachments (1)" }));
		}
		expect(screen.getByRole("link", { name })).toHaveAttribute(
			attribute,
			value,
		);
	});
});

describe("ConversationTimeline user message actions", () => {
	it("offers no edit for a row a pending action shows", async () => {
		const user = userEvent.setup();
		const userMessage = (id: number, text: string): ChatMessage => ({
			...MockChatMessage,
			id,
			role: "user",
			content: [{ type: "text", text }],
		});
		const onEditUserMessage = vi.fn();
		renderTimeline({
			messages: [
				userMessage(1, "stored"),
				userMessage(Number.MAX_SAFE_INTEGER - 1, "pending"),
			],
			onEditUserMessage,
		});

		for (const edit of screen.getAllByRole("button", {
			name: /^Edit message/,
		})) {
			await user.click(edit);
		}
		expect(onEditUserMessage.mock.calls.map(([id]) => id)).toEqual([1]);
	});

	it("copies a user message's raw text to the clipboard", async () => {
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();
		const { UserMessageCopyButton } = composeStories(stories);
		renderComponent(
			<QueryClientProvider client={createTestQueryClient()}>
				<UserMessageCopyButton />
			</QueryClientProvider>,
		);

		await user.click(screen.getByRole("button", { name: /^Copy message/ }));

		expect(writeText).toHaveBeenCalledWith("Can you fix this bug?");
	});
});

const mockDeployLogsMessage: ChatMessage = {
	...MockChatMessage,
	id: 1,
	role: "user",
	created_at: workingFixtureTime(1),
	content: [{ type: "text", text: "Check the deploy logs" }],
};

const mockLoginBugMessage: ChatMessage = {
	...MockChatMessage,
	id: 2,
	role: "user",
	created_at: workingFixtureTime(2),
	content: [
		{ type: "text", text: "Fix the [login](https://example.com) bug\nnow" },
	],
};

describe("ConversationTimeline message actions", () => {
	it("names each message's actions after the message they act on", async () => {
		const user = userEvent.setup();
		const onEditUserMessage = vi.fn();
		renderTimeline({
			messages: [mockDeployLogsMessage, mockLoginBugMessage],
			onEditUserMessage,
		});

		await user.click(
			screen.getByRole("button", {
				name: "Edit message: Fix the login bug now",
			}),
		);

		expect(onEditUserMessage).toHaveBeenCalledWith(2);
	});
});
