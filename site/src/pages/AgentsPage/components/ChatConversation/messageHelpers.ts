import type * as TypesGen from "#/api/typesGenerated";
import { getAttachmentHref } from "../../utils/chatAttachments";
import { asRecord } from "../ChatElements/runtimeTypeUtils";
import { shouldRenderTool } from "../ChatElements/tools/toolVisibility";
import { isPendingRowID } from "./chatStore";
import type {
	MergedTool,
	ParsedMessageContent,
	ParsedMessageEntry,
	RenderBlock,
} from "./types";

export type UserInlineRenderBlock =
	| Extract<RenderBlock, { type: "response" }>
	| Extract<RenderBlock, { type: "file-reference" }>
	| Extract<RenderBlock, { type: "skill-invocation" }>;

type FileRenderBlock = Extract<RenderBlock, { type: "file" }>;
type WorkspaceFileReferenceBlock = Extract<
	RenderBlock,
	{ type: "workspace-file-reference" }
>;

export type MessageDisplayState = {
	shouldHide: boolean;
	userInlineContent: UserInlineRenderBlock[];
	userFileBlocks: FileRenderBlock[];
	workspaceFileBlocks: WorkspaceFileReferenceBlock[];
	workspaceFileReferenceCount: number;
	hasUserMessageBody: boolean;
	hasFileBlocks: boolean;
	hasWorkspaceFileReferences: boolean;
	hasCopyableContent: boolean;
	needsAssistantBottomSpacer: boolean;
};

type MessageEntryInput = {
	message: TypesGen.ChatMessage;
	parsed: ParsedMessageContent;
};

type HiddenTimelineEntryReason =
	| "tool-result"
	| "metadata-only"
	| "empty-non-user";

const isUserInlineRenderBlock = (
	block: RenderBlock,
): block is UserInlineRenderBlock =>
	block.type === "response" ||
	block.type === "file-reference" ||
	block.type === "skill-invocation";

const isFileRenderBlock = (block: RenderBlock): block is FileRenderBlock =>
	block.type === "file";

const isWorkspaceFileReferenceBlock = (
	block: RenderBlock,
): block is WorkspaceFileReferenceBlock =>
	block.type === "workspace-file-reference";

const isProviderToolResult = (part: TypesGen.ChatMessagePart): boolean =>
	part.type === "tool-result" && part.provider_executed === true;

const isProviderToolResultOnlyMessage = (
	parts: readonly TypesGen.ChatMessagePart[],
): boolean => parts.length > 0 && parts.every(isProviderToolResult);

const isMetadataOnlyMessage = (
	parts: readonly TypesGen.ChatMessagePart[],
): boolean =>
	parts.length > 0 &&
	parts.every((part) => part.type === "context-file" || part.type === "skill");

export const getVisibleContent = (
	blocks: readonly RenderBlock[],
	tools: readonly MergedTool[],
) => {
	const visibleTools = tools.filter((tool) =>
		shouldRenderTool({
			name: tool.name,
			status: tool.status,
			args: tool.args,
			result: tool.result,
		}),
	);
	const visibleToolIds = new Set(visibleTools.map((tool) => tool.id));
	// Workspace file references render as chips from the display
	// state, not as standalone timeline blocks.
	const visibleBlocks = blocks.filter(
		(block) =>
			block.type !== "workspace-file-reference" &&
			(block.type !== "tool" || visibleToolIds.has(block.id)),
	);

	return { visibleBlocks, visibleTools };
};

const getRenderableContentState = (parsed: ParsedMessageContent) => {
	const { visibleBlocks, visibleTools } = getVisibleContent(
		parsed.blocks,
		parsed.tools,
	);
	const hasRenderableContent =
		visibleBlocks.length > 0 ||
		visibleTools.length > 0 ||
		parsed.sources.length > 0 ||
		parsed.hookNotices.length > 0;
	const hasThinkingOnlyContent =
		visibleBlocks.length > 0 &&
		visibleBlocks.every((block) => block.type === "thinking");
	// The answer's citation row renders after the text it cites, so it
	// does not stop the message from ending with text.
	const lastNonSourceBlock = visibleBlocks.findLast(
		(block) => block.type !== "sources",
	);
	const endsWithResponseBlock = lastNonSourceBlock?.type === "response";

	return {
		hasRenderableContent,
		hasThinkingOnlyContent,
		endsWithResponseBlock,
	};
};

const isToolResultOnlyEntry = ({
	message,
	parsed,
}: MessageEntryInput): boolean =>
	message.role === "tool" &&
	parsed.toolResults.length > 0 &&
	parsed.toolCalls.length === 0 &&
	parsed.markdown === "" &&
	parsed.reasoning === "";

const getHiddenTimelineEntryReason = ({
	message,
	parsed,
}: MessageEntryInput): HiddenTimelineEntryReason | undefined => {
	const parts = message.content ?? [];
	const { hasRenderableContent } = getRenderableContentState(parsed);

	if (
		isToolResultOnlyEntry({ message, parsed }) ||
		isProviderToolResultOnlyMessage(parts)
	) {
		return "tool-result";
	}

	if (isMetadataOnlyMessage(parts)) {
		return "metadata-only";
	}

	if (message.role !== "user" && !hasRenderableContent) {
		return "empty-non-user";
	}

	return undefined;
};

const shouldHideTimelineEntry = (entry: MessageEntryInput): boolean =>
	getHiddenTimelineEntryReason(entry) !== undefined;

export const deriveMessageDisplayState = ({
	message,
	parsed,
	hideActions,
	hasActiveStream,
	isAwaitingFirstStreamChunk,
}: {
	message: TypesGen.ChatMessage;
	parsed: ParsedMessageContent;
	hideActions: boolean;
	hasActiveStream: boolean;
	isAwaitingFirstStreamChunk: boolean;
}): MessageDisplayState => {
	const isUser = message.role === "user";
	const userInlineContent = isUser
		? parsed.blocks.filter(isUserInlineRenderBlock)
		: [];
	const userFileBlocks = isUser ? parsed.blocks.filter(isFileRenderBlock) : [];
	const workspaceFileBlocks = isUser
		? parsed.blocks.filter(isWorkspaceFileReferenceBlock)
		: [];
	const workspaceFileReferenceCount = workspaceFileBlocks.length;
	const hasWorkspaceFileReferences = workspaceFileReferenceCount > 0;
	const hasFileAttachments = parsed.blocks.some(isFileRenderBlock);
	const hasUserMessageBody =
		userInlineContent.length > 0 || Boolean(parsed.markdown.trim());
	const hasFileBlocks = userFileBlocks.length > 0;
	const { hasThinkingOnlyContent, endsWithResponseBlock } =
		getRenderableContentState(parsed);
	// The copy action row renders below the whole message, so assistant
	// messages only get one when the last visible block is text.
	// Otherwise the button would sit under a tool call with nothing
	// copyable directly above it.
	const hasCopyableContent =
		Boolean(parsed.markdown.trim()) &&
		!hasFileAttachments &&
		!hasWorkspaceFileReferences &&
		(isUser || endsWithResponseBlock);
	const needsAssistantBottomSpacer =
		!hideActions &&
		!hasActiveStream &&
		!isAwaitingFirstStreamChunk &&
		!isUser &&
		!hasCopyableContent &&
		(hasThinkingOnlyContent || parsed.sources.length > 0);
	return {
		shouldHide: shouldHideTimelineEntry({ message, parsed }),
		userInlineContent,
		userFileBlocks,
		workspaceFileBlocks,
		workspaceFileReferenceCount,
		hasUserMessageBody,
		hasFileBlocks,
		hasWorkspaceFileReferences,
		hasCopyableContent,
		needsAssistantBottomSpacer,
	};
};

const isReadFileOnlyMessage = (entry: ParsedMessageEntry): boolean => {
	if (entry.message.role !== "assistant") {
		return false;
	}
	if (
		entry.parsed.blocks.length === 0 ||
		entry.parsed.markdown.trim() ||
		entry.parsed.reasoning.trim() ||
		entry.parsed.sources.length > 0
	) {
		return false;
	}

	const toolByID = new Map(entry.parsed.tools.map((tool) => [tool.id, tool]));
	return entry.parsed.blocks.every(
		(block) =>
			block.type === "tool" && toolByID.get(block.id)?.name === "read_file",
	);
};

const mergeReadFileMessageGroup = (
	group: readonly ParsedMessageEntry[],
): ParsedMessageEntry => {
	const [first] = group;
	return {
		message: first.message,
		// Singletons carry mergedFrom too: a prepend can extend the run, and
		// the row key must not change when it does.
		mergedFrom: group.map((entry) => entry.message.id),
		latestCreatedAt: group[group.length - 1].message.created_at,
		parsed: {
			markdown: "",
			reasoning: "",
			toolCalls: group.flatMap((entry) => entry.parsed.toolCalls),
			toolResults: group.flatMap((entry) => entry.parsed.toolResults),
			tools: group.flatMap((entry) => entry.parsed.tools),
			blocks: group.flatMap((entry) => entry.parsed.blocks),
			// The merged entry keeps the first message, whose blocks lead the list.
			partBlockIndices: first.parsed.partBlockIndices,
			sources: [],
			hookNotices: [],
		},
	};
};

/** Stable identity shared by a queued prompt and its delivered user row. */
export const queuedPromptKey = (id: number) => `queued-message:${id}`;

/**
 * Returns the row identity used for rendering and scrolling. Merged groups
 * use their newest member so prepending history preserves the scroll target,
 * at the cost of remounting the group when live reads extend it.
 */
export const getDisplayMessageKey = (
	entry: Pick<ParsedMessageEntry, "message" | "mergedFrom">,
): string => {
	if (entry.mergedFrom === undefined) {
		const { id, role, queued_message_id } = entry.message;
		// A pending edit can still carry the original prompt's queue ID.
		if (
			role === "user" &&
			queued_message_id !== undefined &&
			!isPendingRowID(id)
		) {
			return queuedPromptKey(queued_message_id);
		}
		return `message:${id}`;
	}
	return `read-file-group:through:${entry.mergedFrom[entry.mergedFrom.length - 1]}`;
};

// Real transcripts place hidden tool-result-only messages between
// sequential read_file assistant messages. Those hidden entries stay
// transparent so the visible timeline reflects one file-reading run instead
// of one row per persisted message. Synthetic grouped entries deliberately
// render from merged parsed fields because their raw message payload still
// belongs to the first persisted message.
export const buildDisplayMessages = (
	entries: readonly ParsedMessageEntry[],
): ParsedMessageEntry[] => {
	const grouped: ParsedMessageEntry[] = [];
	let currentReadFileEntries: ParsedMessageEntry[] = [];

	const flushReadFileEntries = () => {
		if (currentReadFileEntries.length === 0) {
			return;
		}
		grouped.push(mergeReadFileMessageGroup(currentReadFileEntries));
		currentReadFileEntries = [];
	};

	for (const entry of entries) {
		if (shouldHideTimelineEntry(entry)) {
			continue;
		}
		if (isReadFileOnlyMessage(entry)) {
			currentReadFileEntries.push(entry);
			continue;
		}

		flushReadFileEntries();
		grouped.push(entry);
	}

	flushReadFileEntries();
	return grouped;
};

const NO_FILE_IDS: ReadonlySet<string> = new Set();

/**
 * Chat files a message part references, in the order the server linked
 * them. A wait_agent result stores its recording before its thumbnail.
 */
export const partFileIds = (part: TypesGen.ChatMessagePart): string[] => {
	switch (part.type) {
		case "file":
			return part.file_id ? [part.file_id] : [];
		case "tool-result": {
			const result = asRecord(part.result);
			return [result?.recording_file_id, result?.thumbnail_file_id].filter(
				(fileId): fileId is string =>
					typeof fileId === "string" && fileId.length > 0,
			);
		}
		default:
			return [];
	}
};

/**
 * Eviction removes a chat's oldest attachments first, and the chat record
 * lists the attachments that remain. An attachment referenced before the
 * newest remaining one but absent from the record has been evicted. Later
 * references are newer than the record, so a message that lands before the
 * next chat refetch is never mistaken for an evicted one. `earlierFileIds`
 * predate the record, so one the record lacks has been evicted.
 */
export const deriveEvictedFileIds = (
	entries: readonly Pick<ParsedMessageEntry, "message">[],
	chatFiles: readonly TypesGen.ChatFileMetadata[] | undefined,
	earlierFileIds: readonly string[] = [],
): ReadonlySet<string> => {
	if (!chatFiles) {
		return NO_FILE_IDS;
	}
	const linkedFileIds = new Set(chatFiles.map((file) => file.id));
	const referencedFileIds = entries.flatMap(({ message }) =>
		(message.content ?? []).flatMap(partFileIds),
	);
	const newestLinkedIndex = referencedFileIds.findLastIndex((fileId) =>
		linkedFileIds.has(fileId),
	);
	return new Set(
		[
			...earlierFileIds,
			...referencedFileIds.slice(0, Math.max(newestLinkedIndex, 0)),
		].filter((fileId) => !linkedFileIds.has(fileId)),
	);
};

/** A downloadable file in a chat message, keyed by message and part. */
export type MessageAttachment = {
	key: string;
	role: TypesGen.ChatMessageRole;
	/** The user who posted the message. Absent when it has no author. */
	createdBy?: string;
	file: TypesGen.ChatFilePart;
	href: string;
};

/** Whether eviction removed the attachment's stored file. An inline file has none. */
export const isEvictedAttachment = (
	{ file }: MessageAttachment,
	evictedFileIds: ReadonlySet<string>,
): boolean => file.file_id !== undefined && evictedFileIds.has(file.file_id);

const toMessageAttachments = (
	{
		id,
		role,
		created_by: createdBy,
	}: Pick<TypesGen.ChatMessage, "id" | "role" | "created_by">,
	partIndex: number,
	file: TypesGen.ChatFilePart,
): MessageAttachment[] => {
	const href = getAttachmentHref(file);
	return href
		? [{ key: `${id}:${partIndex}`, role, createdBy, file, href }]
		: [];
};

/** The message's downloadable files, in part order. */
export const getMessageFileAttachments = ({
	content = [],
	...message
}: TypesGen.ChatMessage): MessageAttachment[] =>
	content.flatMap((part, partIndex) => {
		if (part.type !== "file") {
			return [];
		}
		return toMessageAttachments(message, partIndex, part);
	});

/**
 * Downloadable files the user uploaded and the agent attached, newest first.
 */
export const getMessageAttachments = (
	messages: readonly TypesGen.ChatMessage[],
): MessageAttachment[] =>
	messages
		.filter(
			(message) => message.role === "user" || message.role === "assistant",
		)
		.flatMap(getMessageFileAttachments)
		.reverse();

/**
 * The server's attachments from messages before the loaded ones, newest
 * first, keyed like loaded attachments.
 */
export const getEarlierMessageAttachments = (
	attachments: readonly TypesGen.ChatAttachment[],
): MessageAttachment[] =>
	attachments.flatMap(({ message_id, part_index, file, ...message }) =>
		toMessageAttachments({ ...message, id: message_id }, part_index, file),
	);
