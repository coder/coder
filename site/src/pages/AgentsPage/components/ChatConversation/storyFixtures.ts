import type * as TypesGen from "#/api/typesGenerated";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { MockChat, MockChatMessage } from "#/testHelpers/chatEntities";
import { MockUserPreferenceSettings } from "#/testHelpers/entities";
import { MockPngBase64 } from "#/testHelpers/files";
import type { AgentChatPageView } from "../../AgentChatPage/AgentChatPageView";
import { type ChatStore, createChatStore } from "./chatStore";
import {
	type DeriveLiveStatusParams,
	deriveLiveStatus,
	type LiveStatusModel,
} from "./liveStatusModel";
import { applyMessagePartToStreamState, buildStreamTools } from "./streamState";
import type {
	MergedTool,
	ReconnectState,
	RetryState,
	StreamState,
} from "./types";
import type { WorkingBlock } from "./workingBlockGrouping";

const loadedStores = new Map<string, ChatStore>();

/**
 * A chat store loaded with page, which loadedChatStore returns until the
 * next call for the chat. A story's chatStoreKey query data calls it, so
 * each render gets a new store.
 */
export const buildLoadedChatStore = (
	chatID: string,
	page: TypesGen.ChatMessagesResponse,
) => {
	const store = createChatStore();
	store.seed(page);
	loadedStores.set(chatID, store);
	return store;
};

/**
 * The store that buildLoadedChatStore last built for the chat, for a play
 * function that delivers what the stream would.
 */
export const loadedChatStore = (chatID: string) => loadedStores.get(chatID);

export type StoryStreamRenderState = {
	streamState: StreamState | null;
	streamTools: readonly MergedTool[];
	liveStatus: LiveStatusModel;
};

export const MockCollapsedStepsPreferences: TypesGen.UserPreferenceSettings = {
	...MockUserPreferenceSettings,
	shell_tool_display_mode: "always_collapsed",
	collapse_assistant_steps: true,
};

/**
 * Generate a long conversation so the scroll container overflows in
 * transcript-scrolling stories.
 */
export const buildLongConversation = (
	chatId: string,
	count: number,
): TypesGen.ChatMessage[] => {
	const messages: TypesGen.ChatMessage[] = [];
	for (let i = 1; i <= count; i++) {
		const role: TypesGen.ChatMessageRole = i % 2 === 1 ? "user" : "assistant";
		const turn = Math.ceil(i / 2);
		messages.push({
			id: i,
			chat_id: chatId,
			created_at: new Date(Date.now() - (count - i) * 60_000).toISOString(),
			role,
			content: [
				{
					type: "text",
					text:
						role === "user"
							? `Question ${turn}: Can you explain concept ${turn} in detail?`
							: `Sure! Here is a detailed explanation of concept ${turn}. `.repeat(
									4,
								),
				},
			],
		});
	}
	return messages;
};

/** Chat ID used by the agent chat view fixture and its route. */
export const agentChatViewFixtureID = "agent-detail-view-1";

/** Selected model for the agent chat view fixture. */
export const defaultModelID = "model-config-1";

/** Model options for the agent chat view fixture. */
export const MockDefaultModelOptions: ModelSelectorOption[] = [
	{
		id: defaultModelID,
		provider: "openai",
		model: "gpt-4o",
		displayName: "GPT-4o",
	},
];

/** Build a chat entity for the agent chat view fixture. */
export const buildAgentChatViewChat = (
	overrides: Partial<TypesGen.Chat> = {},
): TypesGen.Chat => ({
	...MockChat,
	id: agentChatViewFixtureID,
	title: "Help me refactor",
	last_model_config_id: defaultModelID,
	...overrides,
});

type ViewProps = React.ComponentProps<typeof AgentChatPageView>;

type MockFunction = <Args extends unknown[], Result>(
	implementation?: (...args: Args) => Result,
) => (...args: Args) => Result;

/** Build the default git watcher for an agent chat view fixture. */
export const buildGitWatcher = (
	mock: MockFunction,
): ViewProps["gitWatcher"] => ({
	repositories: new Map(),
	everDirty: new Set(),
	hasReceivedChanges: true,
	refresh: mock(() => true),
});

/** Build fresh view props with callbacks mocked by the caller's test runner. */
export const buildAgentChatViewProps = (
	mock: MockFunction,
	overrides: Omit<Partial<ViewProps>, "editing"> & {
		store: ViewProps["store"];
		editing?: Partial<ViewProps["editing"]>;
	},
): ViewProps => {
	const { editing, ...props } = overrides;
	return {
		chat: buildAgentChatViewChat(),
		persistedError: undefined,
		effectiveSelectedModel: defaultModelID,
		setSelectedModel: mock(),
		modelOptions: MockDefaultModelOptions,
		modelCatalog: undefined,
		modelSelectorPlaceholder: "Select a model",
		hasModelOptions: true,
		isInputDisabled: false,
		isSubmissionPending: false,
		isInterruptPending: false,
		showSidebarPanel: false,
		onSetShowSidebarPanel: mock(),
		debugLoggingEnabled: false,
		openPreviewEnabled: false,
		gitWatcher: buildGitWatcher(mock),
		turnActions: {
			onInterrupt: mock(),
			compaction: { onCompact: mock(), isButtonPending: false },
		},
		handleDeleteQueuedMessage: mock(),
		handlePromoteQueuedMessage: mock(),
		handleEditQueuedMessage: mock(),
		handleEndQueuedMessageEdit: mock(),
		queuedMessageUnderEditID: null,
		hasMoreMessages: false,
		isFetchingMoreMessages: false,
		hasFetchMoreError: false,
		onFetchMoreMessages: mock(async () => {}),
		mcpServers: [],
		selectedMCPServerIds: [],
		onMCPSelectionChange: mock(),
		canConfigureAgentSetup: true,
		providerCount: 1,
		modelCount: 1,
		unsupportedProviderNames: [],
		onReasoningEffortChange: mock(),
		isModelCatalogLoading: false,
		onPlanModeToggle: mock(),
		isWorkspaceLoading: false,
		onImplementPlan: mock(),
		onSendAskUserQuestionResponse: mock(),
		urlTransform: (url) => url,
		...props,
		editing: {
			chatInputRef: { current: null },
			editorInitialValue: "",
			initialEditorState: undefined,
			remountKey: 0,
			editingTarget: null,
			editingFileBlocks: [],
			handleBeginHistoryEdit: mock(),
			handleCancelEdit: mock(),
			handleSendFromInput: mock(),
			handleContentChange: mock(),
			...editing,
		},
	};
};

/** Build a chat store seeded with durable messages and an optional queue. */
export const buildStoreWithMessages = (
	msgs: TypesGen.ChatMessage[],
	status: TypesGen.ChatStatus = "waiting",
	queuedMessages?: TypesGen.ChatQueuedMessage[],
) => {
	const store = createChatStore();
	store.upsertDurableMessages(msgs);
	store.applyServerChatStatus(status);
	if (queuedMessages) {
		store.setQueuedMessages(queuedMessages);
	}
	return store;
};

const DEFAULT_LIVE_STATUS_PARAMS: DeriveLiveStatusParams = {
	streamState: null,
	retryState: null,
	reconnectState: null,
	streamError: null,
	persistedError: null,
	isAwaitingFirstStreamChunk: false,
	chatStatus: null,
};

export const buildLiveStatus = (
	overrides: Partial<DeriveLiveStatusParams> = {},
): LiveStatusModel =>
	deriveLiveStatus({
		...DEFAULT_LIVE_STATUS_PARAMS,
		...overrides,
	});

export const buildStreamRenderState = (
	parts: readonly TypesGen.ChatMessagePart[],
): StoryStreamRenderState => {
	let streamState: StreamState | null = null;
	for (const part of parts) {
		streamState = applyMessagePartToStreamState(streamState, part);
	}

	return {
		streamState,
		streamTools: buildStreamTools(
			streamState?.toolCalls,
			streamState?.toolResults,
		),
		liveStatus: buildLiveStatus({ streamState }),
	};
};

/**
 * Pinned clock for stories that render countdown timers. Stories
 * should mock `Date.now` to return this value so the countdowns
 * are deterministic across snapshot tests.
 *
 * Set to midnight UTC on the same day as the fixture deadlines,
 * giving reconnect a 1s countdown and retry a 2s countdown.
 */
export const FIXTURE_NOW = new Date("2026-03-10T00:00:00.000Z").getTime();

/**
 * Start of the working-block fixtures. Their tool work begins one second in,
 * so under the pinned clock a live block has been working for 12 seconds.
 */
export const WORKING_FIXTURE_START = FIXTURE_NOW - 13_000;
export const workingFixtureTime = (seconds: number) =>
	new Date(WORKING_FIXTURE_START + seconds * 1000).toISOString();

/** Two completed steps that ran for the twelve seconds before the pinned clock. */
export const MockWorkingBlock: WorkingBlock = {
	key: "working:through:message:4",
	liveKey: "working:live:message:1:0",
	slices: [
		{ rowIndex: 1, pieceRange: { start: 0, end: 1 }, key: "message:2" },
		{ rowIndex: 2, pieceRange: { start: 0, end: 1 }, key: "message:4" },
	],
	memberIds: [2, 4],
	pieceKeys: ["2:0", "4:0"],
	startedAt: FIXTURE_NOW - 12_000,
	endedAt: FIXTURE_NOW,
	stepCount: 2,
	state: "complete",
	isPartial: false,
};

type ToolStep = {
	toolName: string;
	args: NonNullable<TypesGen.ChatToolCallPart["args"]>;
	result: TypesGen.ChatToolResultPart["result"];
};

/** A persisted tool call and its result, timed from the fixture clock. */
export const workingStepMessages = ({
	id,
	toolCallId,
	callAt,
	resultAt,
	toolName = "execute",
	args = { command: `echo ${toolCallId}` },
	result = { output: `${toolCallId} output`, exit_code: "0" },
}: Partial<ToolStep> & {
	id: number;
	toolCallId: string;
	callAt: number;
	resultAt: number;
}) =>
	[
		{
			...MockChatMessage,
			id,
			role: "assistant",
			created_at: workingFixtureTime(callAt),
			content: [
				{
					type: "tool-call",
					tool_call_id: toolCallId,
					tool_name: toolName,
					args,
					created_at: workingFixtureTime(callAt),
				},
			],
		},
		{
			...MockChatMessage,
			id: id + 1,
			role: "tool",
			created_at: workingFixtureTime(resultAt),
			content: [
				{
					type: "tool-result",
					tool_call_id: toolCallId,
					tool_name: toolName,
					result,
					created_at: workingFixtureTime(resultAt),
				},
			],
		},
	] satisfies [TypesGen.ChatMessage, TypesGen.ChatMessage];

/** A tool step that attaches `file`, in the message shape the server stores. */
export const attachmentStepMessages = ({
	file,
	...step
}: ToolStep & {
	id: number;
	toolCallId: string;
	callAt: number;
	file: TypesGen.ChatFilePart;
}): TypesGen.ChatMessage[] => {
	const { id, callAt } = step;
	const [callMessage, resultMessage] = workingStepMessages({
		...step,
		resultAt: callAt + 1,
	});
	return [
		callMessage,
		{
			...MockChatMessage,
			id: id + 1,
			role: "assistant",
			created_at: workingFixtureTime(callAt + 1),
			content: [file],
		},
		{ ...resultMessage, id: id + 2 },
	];
};

/**
 * One completed turn of two shell steps with part timestamps: prompt at 0s,
 * tool work from 1s to 13s, answer at 14s.
 */
export const MockWorkingMessages: TypesGen.ChatMessage[] = [
	{
		...MockChatMessage,
		id: 1,
		created_at: workingFixtureTime(0),
		content: [{ type: "text", text: "Inspect the workspace" }],
	},
	...workingStepMessages({
		id: 2,
		toolCallId: "first",
		callAt: 1,
		resultAt: 4,
	}),
	...workingStepMessages({
		id: 4,
		toolCallId: "second",
		callAt: 5,
		resultAt: 13,
	}),
	{
		...MockChatMessage,
		id: 6,
		role: "assistant",
		created_at: workingFixtureTime(14),
		content: [{ type: "text", text: "Workspace inspection complete." }],
	},
];

/** MockWorkingMessages' second step, called after text about the first. */
export const MockTextBeforeSecondStepMessage: TypesGen.ChatMessage = {
	...MockWorkingMessages[3],
	content: [
		{ type: "text", text: "The first check passed. Running the trials next." },
		...(MockWorkingMessages[3].content ?? []),
	],
};

/**
 * MockWorkingMessages whose final answer also reasoned, narrated, and searched
 * the web from 13s to 16s before writing its text.
 */
export const MockWebSearchAnswerMessages: TypesGen.ChatMessage[] = [
	...MockWorkingMessages.slice(0, 5),
	{
		...MockChatMessage,
		id: 6,
		role: "assistant",
		created_at: workingFixtureTime(16),
		content: [
			{
				type: "reasoning",
				text: "Checking the release notes",
				created_at: workingFixtureTime(13),
				completed_at: workingFixtureTime(14),
			},
			{ type: "text", text: "Looking up the release notes." },
			{
				type: "tool-call",
				tool_call_id: "search",
				tool_name: "web_search",
				args: { query: "coder release notes" },
				provider_executed: true,
				created_at: workingFixtureTime(14),
			},
			{
				type: "tool-result",
				tool_call_id: "search",
				tool_name: "web_search",
				result: {},
				provider_executed: true,
				created_at: workingFixtureTime(15),
			},
			{
				type: "source",
				url: "https://changelog.example.com",
				title: "Coder changelog",
			},
			{
				type: "source",
				url: "https://releases.example.com",
				title: "Coder releases",
			},
			{
				type: "reasoning",
				text: "Comparing the two sources",
				created_at: workingFixtureTime(15),
				completed_at: workingFixtureTime(16),
			},
			{
				type: "text",
				text: "The workspace runs the latest Coder release.",
			},
		],
	},
];

/**
 * MockWorkingMessages whose final answer searched the web from 14s to 15s and
 * cited nothing.
 */
export const MockUncitedSearchAnswerMessages: TypesGen.ChatMessage[] = [
	...MockWorkingMessages.slice(0, 5),
	{
		...MockChatMessage,
		id: 6,
		role: "assistant",
		created_at: workingFixtureTime(16),
		content: [
			{
				type: "tool-call",
				tool_call_id: "search",
				tool_name: "web_search",
				args: { query: "coder release notes" },
				provider_executed: true,
				created_at: workingFixtureTime(14),
			},
			{
				type: "tool-result",
				tool_call_id: "search",
				tool_name: "web_search",
				result: {},
				provider_executed: true,
				created_at: workingFixtureTime(15),
			},
			{ type: "text", text: "No release notes mention the workspace." },
		],
	},
];

/** A turn whose first step attached a report from 1s to 2s. */
export const MockAttachedFileMessages: TypesGen.ChatMessage[] = [
	MockWorkingMessages[0],
	...attachmentStepMessages({
		id: 2,
		toolCallId: "attach",
		callAt: 1,
		toolName: "attach_file",
		args: { path: "/home/coder/report.md" },
		file: {
			type: "file",
			media_type: "text/markdown",
			name: "report.md",
			file_id: "storybook-report",
		},
		result: { name: "report.md" },
	}),
];

/**
 * A history page that starts at MockAttachedFileMessages' file, then runs a
 * shell step from 5s to 13s and answers at 14s.
 */
export const MockPageFromAttachedFileMessages: TypesGen.ChatMessage[] = [
	...MockAttachedFileMessages.slice(2),
	...workingStepMessages({
		id: 5,
		toolCallId: "verify",
		callAt: 5,
		resultAt: 13,
	}),
	{
		...MockChatMessage,
		id: 7,
		role: "assistant",
		created_at: workingFixtureTime(14),
		content: [{ type: "text", text: "The inspection report is attached." }],
	},
];

/**
 * A turn without tools whose answer narrates, then searches the web from 1s to
 * 3s before writing its text, with no reasoning.
 */
export const MockLeadInSearchMessages: TypesGen.ChatMessage[] = [
	MockWorkingMessages[0],
	{
		...MockChatMessage,
		id: 2,
		role: "assistant",
		created_at: workingFixtureTime(4),
		content: [
			{ type: "text", text: "I'll look up the latest Coder release." },
			{
				type: "tool-call",
				tool_call_id: "search",
				tool_name: "web_search",
				args: { query: "latest coder release" },
				provider_executed: true,
				created_at: workingFixtureTime(1),
			},
			{
				type: "source",
				url: "https://releases.example.com",
				title: "Coder releases",
			},
			{
				type: "tool-result",
				tool_call_id: "search",
				tool_name: "web_search",
				result: {},
				provider_executed: true,
				created_at: workingFixtureTime(3),
			},
			{ type: "text", text: "The latest Coder release is v2.30." },
		],
	},
];

/** MockWorkingMessages with an attach_file step between its two shell steps. */
export const MockAttachmentWorkingMessages: TypesGen.ChatMessage[] = [
	...MockWorkingMessages.slice(0, 3),
	...attachmentStepMessages({
		id: 4,
		toolCallId: "attach",
		callAt: 5,
		toolName: "attach_file",
		args: { path: "/home/coder/report.pdf" },
		file: {
			type: "file",
			media_type: "application/pdf",
			name: "report.pdf",
			file_id: "report-file",
		},
		result: { name: "report.pdf" },
	}),
	...workingStepMessages({
		id: 7,
		toolCallId: "second",
		callAt: 7,
		resultAt: 13,
	}),
	{
		...MockChatMessage,
		id: 9,
		role: "assistant",
		created_at: workingFixtureTime(14),
		content: [{ type: "text", text: "Workspace inspection complete." }],
	},
];

/** Base64 1x1 amber PNG, so stacked thumbnails differ from MockPngBase64. */
const MockAmberPngData =
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4Oo8bAAQqAZ9sWGBkAAAAAElFTkSuQmCC";

export const MockMixedAttachmentMessages: TypesGen.ChatMessage[] = [
	...MockAttachmentWorkingMessages,
	{
		...MockChatMessage,
		id: 10,
		created_at: workingFixtureTime(20),
		content: [{ type: "text", text: "Compare the dashboard with the spec" }],
	},
	...(
		[
			{
				type: "file",
				media_type: "image/png",
				name: "dashboard-before.png",
				data: MockPngBase64,
			},
			{
				type: "file",
				media_type: "image/png",
				name: "dashboard-after.png",
				data: MockAmberPngData,
			},
			{
				type: "file",
				media_type: "text/markdown",
				name: "findings.md",
				file_id: "findings-file",
			},
			{
				type: "file",
				media_type: "application/pdf",
				name: "spec.pdf",
				file_id: "spec-file",
			},
		] satisfies TypesGen.ChatFilePart[]
	).flatMap((file, index) =>
		attachmentStepMessages({
			id: 11 + index * 3,
			toolCallId: `attach-${index}`,
			callAt: 21 + index * 2,
			toolName: "attach_file",
			args: { path: `/home/coder/${file.name}` },
			file,
			result: { name: file.name },
		}),
	),
	{
		...MockChatMessage,
		id: 23,
		role: "assistant",
		created_at: workingFixtureTime(30),
		content: [{ type: "text", text: "The dashboard matches the spec." }],
	},
];

export const MockUnansweredAttachmentMessages: TypesGen.ChatMessage[] =
	MockMixedAttachmentMessages.slice(0, -1);

export const MockClearedAttachmentMessages: TypesGen.ChatMessage[] = [
	...MockMixedAttachmentMessages,
	...workingStepMessages({
		id: 24,
		toolCallId: "clear",
		callAt: 31,
		resultAt: 31,
		toolName: "chat_cleared",
		args: { source: "manual" },
		result: { source: "manual" },
	}),
];

export const MockSearchAnswerAttachmentMessages: TypesGen.ChatMessage[] =
	MockAttachmentWorkingMessages.map((message) =>
		message.id === 9
			? {
					...MockWebSearchAnswerMessages[
						MockWebSearchAnswerMessages.length - 1
					],
					id: message.id,
				}
			: message,
	);

export const MockBrokenImageAttachmentMessages: TypesGen.ChatMessage[] =
	MockMixedAttachmentMessages.map((message) => ({
		...message,
		content: message.content?.map((part) =>
			part.type === "file" && part.name === "dashboard-after.png"
				? { ...part, data: "not-valid-base64" }
				: part,
		),
	}));

const planPath = "/home/coder/.coder/plans/PLAN.md";

/** A turn that proposes a plan file after the first step of MockWorkingMessages. */
export const MockPlanAttachmentMessages: TypesGen.ChatMessage[] = [
	...MockWorkingMessages.slice(0, 3),
	...attachmentStepMessages({
		id: 4,
		toolCallId: "plan",
		callAt: 5,
		toolName: "propose_plan",
		args: { path: planPath },
		file: {
			type: "file",
			media_type: "text/markdown",
			name: "PLAN.md",
			file_id: "plan-file",
		},
		result: {
			ok: true,
			path: planPath,
			kind: "plan",
			file_id: "plan-file",
			media_type: "text/markdown",
		},
	}),
];

/** A question the agent asks after the first step of MockWorkingMessages. */
export const MockQuestionCallMessage: TypesGen.ChatMessage = {
	...MockChatMessage,
	id: 4,
	role: "assistant",
	created_at: workingFixtureTime(5),
	content: [
		{
			type: "tool-call",
			tool_call_id: "question",
			tool_name: "ask_user_question",
			args: {},
			created_at: workingFixtureTime(5),
		},
	],
};

/** A client tool call after the first step of MockWorkingMessages. */
export const MockPendingToolMessage: TypesGen.ChatMessage = {
	...MockChatMessage,
	id: 4,
	role: "assistant",
	created_at: workingFixtureTime(5),
	content: [
		{
			type: "tool-call",
			tool_call_id: "editor",
			tool_name: "open_editor",
			args: { path: "README.md" },
			created_at: workingFixtureTime(5),
		},
	],
};

export const buildReconnectState = (
	overrides: Partial<ReconnectState> = {},
): ReconnectState => ({
	attempt: 1,
	delayMs: 1000,
	retryingAt: "2026-03-10T00:00:01.000Z",
	...overrides,
});

const MockLongTurn = Array.from({ length: 60 }, (_, index) =>
	workingStepMessages({
		id: 100 + index * 2,
		toolCallId: `step-${index}`,
		callAt: index,
		resultAt: index,
	}),
).flat();

/**
 * The loaded transcript of a 60-step turn after each of its three history
 * pages, newest first, so the prompt row only arrives with the final page.
 */
export const MockLongTurnPageLoads: TypesGen.ChatMessage[][] = [
	MockLongTurn.slice(60),
	MockLongTurn.slice(30),
	[
		{
			...MockChatMessage,
			id: 99,
			created_at: workingFixtureTime(-1),
			content: [{ type: "text", text: "Run every step" }],
		},
		...MockLongTurn,
	],
];

export const buildRetryState = (
	overrides: Partial<RetryState> = {},
): RetryState => ({
	attempt: 1,
	error: "Anthropic returned an unexpected error.",
	kind: "generic",
	provider: "anthropic",
	retryingAt: "2026-03-10T00:00:02.000Z",
	...overrides,
});

export const pinFixtureClock = () => {
	const real = Date.now;
	Date.now = () => FIXTURE_NOW;
	return () => {
		Date.now = real;
	};
};
