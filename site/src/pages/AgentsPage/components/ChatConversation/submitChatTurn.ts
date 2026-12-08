import type { CreateChatMessageRequestWithClearablePlanMode } from "#/api/api";
import { getErrorMessage } from "#/api/errors";
import { planModeFieldsForCreateMessage } from "#/api/queries/chats";
import type * as TypesGen from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import { BuiltInCommandPendingError } from "../../hooks/useConversationEditingState";
import {
	buildAttachmentMediaTypes,
	buildChatInputContent,
	type ChatComposerContentPart,
} from "../../utils/chatInputContent";
import { isUnavailableHistoricalModelID } from "../../utils/modelOptions";
import {
	CHAT_SLASH_COMMANDS,
	CLEAR_SLASH_COMMAND,
	COMPACT_SLASH_COMMAND,
	chatSlashCommandTriggerText,
	resolveChatSlashCommandAvailability,
} from "../../utils/slashCommands";
import type {
	PendingAttachment,
	PendingWorkspaceUpload,
} from "../ChatPageContent";
import {
	type ChatStore,
	type PendingAction,
	selectMessagesByID,
	selectQueuedMessages,
} from "./chatStore";
import { buildPendingContent } from "./pendingContent";
import type { EditingTarget } from "./types";

export type SubmitChatTurnParams = {
	message: string;
	attachments?: readonly PendingAttachment[];
	workspaceUploads?: readonly PendingWorkspaceUpload[];
	editingTarget?: EditingTarget;
	composerParts?: readonly ChatComposerContentPart[];
	clearPlanMode?: boolean;
	busyBehavior?: TypesGen.ChatBusyBehavior;
	isSubmissionPending: boolean;
	hasModelOptions: boolean;
	isEditReasoningEffortDirtyRef: { current: boolean };
	isEditModelDirtyRef: { current: boolean };
	personalSkills: readonly { name: string }[] | undefined;
	organizationSkills: readonly { name: string }[] | undefined;
	projectSkills: readonly { name: string }[] | undefined;
	workspaceSkills: readonly { name: string }[] | undefined;
	compact: () => Promise<unknown>;
	clearChatContext: () => Promise<unknown>;
	store: ChatStore;
	agentId: string;
	clearChatErrorReason: (chatId: string) => void;
	effectiveSelectedModel: string;
	modelOptions: readonly ModelSelectorOption[];
	effectiveReasoningEffort: string | undefined;
	effectiveFastMode: boolean;
	isEditFastModeDirty: boolean;
	mcpServerIds: readonly string[];
	editMessage: (args: {
		messageId: number;
		req: TypesGen.EditChatMessageRequest;
	}) => Promise<unknown>;
	saveQueuedMessage: (
		queuedMessageId: number,
		req: TypesGen.EditChatQueuedMessageRequest,
	) => Promise<unknown>;
	sendMessage: (
		req: CreateChatMessageRequestWithClearablePlanMode,
	) => Promise<TypesGen.CreateChatMessageResponse>;
	onRequestError: (error: unknown) => void;
	invalidateChat: (chatId: string) => void;
	scrollToEnd: (options: { behavior: "smooth" }) => void;
	setCachedChatPlanMode: (
		chatId: string,
		planMode?: TypesGen.ChatPlanMode,
	) => void;
};

/**
 * The model and reasoning effort a history edit sends. Each is omitted
 * when the backend keeps the original: the model unless
 * resolveEditModelConfigID picks one, the effort unless the user changed
 * it for this edit.
 */
const buildEditModelOverrides = ({
	pickerModelConfigID,
	originalModelConfigID,
	modelOptions,
	reasoningEffort,
	isReasoningEffortDirty,
}: {
	pickerModelConfigID: string | undefined;
	originalModelConfigID: string | undefined;
	modelOptions: readonly ModelSelectorOption[];
	reasoningEffort: string | undefined;
	isReasoningEffortDirty: boolean;
}): { model_config_id?: string; reasoning_effort?: string } => ({
	model_config_id: resolveEditModelConfigID({
		pickerModelConfigID,
		originalModelConfigID,
		modelOptions,
	}),
	reasoning_effort: isReasoningEffortDirty ? reasoningEffort : undefined,
});

/** @internal Exported for testing. */
export const resolveEditModelConfigID = ({
	pickerModelConfigID,
	originalModelConfigID,
	modelOptions,
}: {
	pickerModelConfigID: string | undefined;
	originalModelConfigID: string | undefined;
	modelOptions: readonly ModelSelectorOption[];
}): string | undefined => {
	if (!pickerModelConfigID) {
		return undefined;
	}
	const originalIsSelectable =
		originalModelConfigID !== undefined &&
		modelOptions.some((option) => option.id === originalModelConfigID);
	const originalIsUnavailable = isUnavailableHistoricalModelID(
		originalModelConfigID,
		modelOptions,
	);
	// Use the picker fallback for an unavailable historical model.
	// Override a selectable model only after the user changes it.
	// Omit blank and nil references so the backend preserves the original.
	if (
		originalIsUnavailable ||
		(originalIsSelectable && pickerModelConfigID !== originalModelConfigID)
	) {
		return pickerModelConfigID;
	}
	return undefined;
};

const findBuiltInChatCommand = (
	content: readonly TypesGen.ChatInputPart[],
	editingTarget: EditingTarget | undefined,
): (typeof CHAT_SLASH_COMMANDS)[number] | undefined => {
	// Built-ins only intercept new, text-only sends. A skill with the same
	// name takes precedence at availability resolution.
	if (editingTarget !== undefined || content.length !== 1) {
		return undefined;
	}
	const [part] = content;
	if (part.type !== "text") {
		return undefined;
	}
	const trigger = part.text?.trim();
	return CHAT_SLASH_COMMANDS.find(
		(command) => trigger === chatSlashCommandTriggerText(command),
	);
};

const runBuiltInChatCommand = async ({
	command,
	store,
	agentId,
	clearChatErrorReason,
	compact,
	clearChatContext,
}: {
	command: (typeof CHAT_SLASH_COMMANDS)[number];
	store: ChatStore;
	agentId: string;
	clearChatErrorReason: (chatId: string) => void;
	compact: () => Promise<unknown>;
	clearChatContext: () => Promise<unknown>;
}): Promise<void> => {
	switch (command.name) {
		case COMPACT_SLASH_COMMAND.name: {
			clearChatErrorReason(agentId);
			store.clearClientError();
			try {
				await compact();
			} catch (error) {
				toast.error(getErrorMessage(error, "Failed to compact chat."));
				throw error;
			}
			return;
		}
		case CLEAR_SLASH_COMMAND.name:
			try {
				await clearChatContext();
			} catch (error) {
				toast.error(getErrorMessage(error, "Failed to clear chat."));
				throw error;
			}
	}
};

export async function submitChatTurn(
	params: SubmitChatTurnParams,
): Promise<void> {
	const {
		message,
		attachments,
		workspaceUploads,
		editingTarget,
		composerParts,
		clearPlanMode = false,
		busyBehavior,
		isSubmissionPending,
		hasModelOptions,
		personalSkills,
		organizationSkills,
		projectSkills,
		workspaceSkills,
		compact,
		clearChatContext,
		store,
		agentId,
		clearChatErrorReason,
		effectiveSelectedModel,
		modelOptions,
		effectiveReasoningEffort,
		effectiveFastMode,
		isEditFastModeDirty,
		isEditReasoningEffortDirtyRef,
		isEditModelDirtyRef,
		mcpServerIds,
		editMessage,
		saveQueuedMessage,
		sendMessage,
		onRequestError,
		invalidateChat,
		scrollToEnd,
		setCachedChatPlanMode,
	} = params;

	// A failed send or edit removes what its pending action showed at the
	// click, so the transcript scrolls to the end, where the latest state is.
	const runTurnRequest = async (
		action: PendingAction,
		request: () => Promise<unknown>,
	) => {
		clearChatErrorReason(agentId);
		store.clearClientError();
		try {
			await store.runPendingAction(action, request);
		} catch (error) {
			scrollToEnd({ behavior: "smooth" });
			onRequestError(error);
			invalidateChat(agentId);
			throw error;
		}
	};

	const { content, hasContent } = buildChatInputContent({
		message,
		attachments,
		workspaceUploads,
		composerParts,
	});
	if (!hasContent || isSubmissionPending || !hasModelOptions) {
		return;
	}

	const builtInCommand = findBuiltInChatCommand(content, editingTarget);
	const builtInCommandResolution = builtInCommand
		? resolveChatSlashCommandAvailability(builtInCommand, [
				{ source: "personal", skills: personalSkills },
				{ source: "org", skills: organizationSkills },
				{ source: "project", skills: projectSkills },
				{ source: "workspace", skills: workspaceSkills },
			])
		: undefined;
	if (builtInCommandResolution === "pending" && builtInCommand) {
		const triggerText = chatSlashCommandTriggerText(builtInCommand);
		toast.info(
			`Checking whether ${triggerText} is available. Try again in a moment.`,
		);
		throw new BuiltInCommandPendingError();
	}
	if (builtInCommandResolution === "available" && builtInCommand) {
		await runBuiltInChatCommand({
			command: builtInCommand,
			store,
			agentId,
			clearChatErrorReason,
			compact,
			clearChatContext,
		});
		return;
	}

	if (editingTarget?.kind === "queued") {
		const queuedMessageID = editingTarget.id;
		const row = selectQueuedMessages(store.getSnapshot()).find(
			(queued) => queued.id === queuedMessageID,
		);
		// Preserve untouched per-turn options. An unavailable original model
		// takes the picker's fallback, as a history edit does.
		const request: TypesGen.EditChatQueuedMessageRequest = {
			content,
			model_config_id:
				isEditModelDirtyRef.current ||
				isUnavailableHistoricalModelID(row?.model_config_id, modelOptions)
					? effectiveSelectedModel || undefined
					: undefined,
			reasoning_effort: isEditReasoningEffortDirtyRef.current
				? effectiveReasoningEffort
				: undefined,
			fast_mode:
				isEditFastModeDirty ||
				isEditModelDirtyRef.current ||
				isUnavailableHistoricalModelID(row?.model_config_id, modelOptions)
					? effectiveFastMode
					: undefined,
			editing: false,
		};
		await store.runPendingAction(
			{
				kind: "editQueued",
				queuedMessageID,
				editing: false,
				content: buildPendingContent({
					requestContent: content,
					originalContent: row?.content,
					attachmentMediaTypes: buildAttachmentMediaTypes(attachments),
				}),
			},
			() => saveQueuedMessage(queuedMessageID, request),
		);
		return;
	}

	if (editingTarget?.kind === "history") {
		const editedMessageID = editingTarget.id;
		const originalEditedMessage = selectMessagesByID(store.getSnapshot()).get(
			editedMessageID,
		);
		const request: TypesGen.EditChatMessageRequest = {
			content,
			...buildEditModelOverrides({
				pickerModelConfigID: effectiveSelectedModel || undefined,
				originalModelConfigID: originalEditedMessage?.model_config_id,
				modelOptions,
				reasoningEffort: effectiveReasoningEffort,
				isReasoningEffortDirty: isEditReasoningEffortDirtyRef.current,
			}),
			fast_mode:
				isEditFastModeDirty ||
				isEditModelDirtyRef.current ||
				isUnavailableHistoricalModelID(
					originalEditedMessage?.model_config_id,
					modelOptions,
				)
					? effectiveFastMode
					: undefined,
			mcp_server_ids: [...mcpServerIds],
		};
		await runTurnRequest(
			{
				kind: "edit",
				editedMessageID,
				content: buildPendingContent({
					requestContent: content,
					originalContent: originalEditedMessage?.content,
					attachmentMediaTypes: buildAttachmentMediaTypes(attachments),
				}),
			},
			() => editMessage({ messageId: editedMessageID, req: request }),
		);
		return;
	}

	const selectedModelConfigID = effectiveSelectedModel || undefined;
	const request: CreateChatMessageRequestWithClearablePlanMode = {
		content,
		model_config_id: selectedModelConfigID,
		reasoning_effort: effectiveReasoningEffort,
		fast_mode: effectiveFastMode,
		mcp_server_ids: [...mcpServerIds],
		...planModeFieldsForCreateMessage(clearPlanMode),
		busy_behavior: busyBehavior,
	};
	await runTurnRequest(
		{
			kind: "send",
			// The server steers a send that names no lane.
			busyBehavior: busyBehavior ?? "steer",
			chatID: agentId,
			content: buildPendingContent({
				requestContent: content,
				attachmentMediaTypes: buildAttachmentMediaTypes(attachments),
			}),
			modelConfigID: selectedModelConfigID,
		},
		() => sendMessage(request),
	);
	if (clearPlanMode) {
		setCachedChatPlanMode(agentId, undefined);
	}
}
