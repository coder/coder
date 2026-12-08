import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("#/components/Toaster/toast", () => ({
	toast: {
		info: vi.fn(),
		error: vi.fn(),
	},
}));

import type {
	ChatMessage,
	ChatQueuedMessage,
	ChatStatus,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import type { ModelSelectorOption } from "#/modules/aiModels/ModelSelector";
import {
	MockChatMessage,
	MockChatQueuedMessage,
} from "#/testHelpers/chatEntities";
import { createDeferred } from "#/testHelpers/deferred";
import { BuiltInCommandPendingError } from "../../hooks/useConversationEditingState";
import { NIL_UUID } from "../../utils/modelOptions";
import {
	createChatStore,
	selectMessagesByID,
	selectOrderedMessageIDs,
	selectQueuedMessages,
	selectStreamState,
} from "./chatStore";
import {
	resolveEditModelConfigID,
	type SubmitChatTurnParams,
	submitChatTurn,
} from "./submitChatTurn";

const buildOption = (id: string): ModelSelectorOption => ({
	id,
	provider: "openai",
	model: id,
	displayName: id,
});

const pickerModel = buildOption("picker-model");
const originalModel = buildOption("original-model");

const buildParams = (
	overrides: Partial<SubmitChatTurnParams> = {},
): SubmitChatTurnParams => {
	const store = overrides.store ?? createChatStore();
	return {
		message: "hello",
		isSubmissionPending: false,
		hasModelOptions: true,
		isEditReasoningEffortDirtyRef: { current: false },
		isEditModelDirtyRef: { current: false },
		personalSkills: [],
		organizationSkills: [],
		projectSkills: [],
		workspaceSkills: [],
		compact: vi.fn().mockResolvedValue(undefined),
		clearChatContext: vi.fn().mockResolvedValue(undefined),
		store,
		agentId: "chat-1",
		clearChatErrorReason: vi.fn(),
		effectiveSelectedModel: pickerModel.id,
		modelOptions: [pickerModel],
		effectiveReasoningEffort: undefined,
		effectiveFastMode: false,
		isEditFastModeDirty: false,
		mcpServerIds: ["mcp-1"],
		editMessage: vi.fn().mockResolvedValue(undefined),
		saveQueuedMessage: vi.fn().mockResolvedValue(undefined),
		sendMessage: vi.fn().mockResolvedValue({ queued: false }),
		onRequestError: vi.fn(),
		invalidateChat: vi.fn(),
		scrollToEnd: vi.fn(),
		setCachedChatPlanMode: vi.fn(),
		...overrides,
	};
};

const textMessage = (
	id: number,
	role: ChatMessage["role"],
	text: string,
): ChatMessage => ({
	...MockChatMessage,
	id,
	role,
	content: [{ type: "text", text }],
});

const seededStore = (
	messages: readonly ChatMessage[],
	status: ChatStatus = "waiting",
) => {
	const store = createChatStore();
	store.seed({
		messages,
		queued_messages: [],
		has_more: false,
		snapshot_version: 1,
	});
	store.applyServerChatStatus(status);
	return store;
};

const visibleTexts = (store: ReturnType<typeof createChatStore>) => {
	const state = store.getSnapshot();
	const byID = selectMessagesByID(state);
	return selectOrderedMessageIDs(state).map((id) => {
		const part = byID.get(id)?.content?.[0];
		return part?.type === "text" ? part.text : undefined;
	});
};

describe("resolveEditModelConfigID", () => {
	it("uses the picker when the original model is no longer available", () => {
		expect(
			resolveEditModelConfigID({
				pickerModelConfigID: pickerModel.id,
				originalModelConfigID: "stale-model",
				modelOptions: [pickerModel],
			}),
		).toBe(pickerModel.id);
	});

	it("uses the picker when the user changed a still-selectable model", () => {
		expect(
			resolveEditModelConfigID({
				pickerModelConfigID: pickerModel.id,
				originalModelConfigID: originalModel.id,
				modelOptions: [pickerModel, originalModel],
			}),
		).toBe(pickerModel.id);
	});

	it("omits the model so the backend keeps a selectable original", () => {
		expect(
			resolveEditModelConfigID({
				pickerModelConfigID: originalModel.id,
				originalModelConfigID: originalModel.id,
				modelOptions: [originalModel],
			}),
		).toBeUndefined();
	});

	it("omits blank and unset picker or original references", () => {
		expect(
			resolveEditModelConfigID({
				pickerModelConfigID: undefined,
				originalModelConfigID: originalModel.id,
				modelOptions: [originalModel],
			}),
		).toBeUndefined();
		expect(
			resolveEditModelConfigID({
				pickerModelConfigID: pickerModel.id,
				originalModelConfigID: undefined,
				modelOptions: [pickerModel],
			}),
		).toBeUndefined();
		expect(
			resolveEditModelConfigID({
				pickerModelConfigID: pickerModel.id,
				originalModelConfigID: NIL_UUID,
				modelOptions: [pickerModel],
			}),
		).toBeUndefined();
	});
});

describe("submitChatTurn", () => {
	beforeEach(() => {
		localStorage.clear();
		vi.clearAllMocks();
	});

	it("returns without sending when content, models, or a pending submit block it", async () => {
		const sendMessage = vi.fn();
		await submitChatTurn(buildParams({ message: "   ", sendMessage }));
		await submitChatTurn(buildParams({ hasModelOptions: false, sendMessage }));
		await submitChatTurn(
			buildParams({ isSubmissionPending: true, sendMessage }),
		);
		expect(sendMessage).not.toHaveBeenCalled();
	});

	it.each([
		["compact", "personalSkills"],
		["clear", "organizationSkills"],
		["compact", "projectSkills"],
	] as const)(
		"throws BuiltInCommandPendingError for /%s while %s is unresolved",
		async (command, unknownList) => {
			const compact = vi.fn();
			const clearChatContext = vi.fn();
			const sendMessage = vi.fn();
			await expect(
				submitChatTurn(
					buildParams({
						message: `/${command}`,
						[unknownList]: undefined,
						compact,
						clearChatContext,
						sendMessage,
					}),
				),
			).rejects.toBeInstanceOf(BuiltInCommandPendingError);
			expect(toast.info).toHaveBeenCalledWith(
				`Checking whether /${command} is available. Try again in a moment.`,
			);
			expect(compact).not.toHaveBeenCalled();
			expect(clearChatContext).not.toHaveBeenCalled();
			expect(sendMessage).not.toHaveBeenCalled();
		},
	);

	it("clears instead of sending when every skill list is known", async () => {
		const clearChatContext = vi.fn().mockResolvedValue(undefined);
		const sendMessage = vi.fn();
		await submitChatTurn(
			buildParams({ message: "/clear", clearChatContext, sendMessage }),
		);
		expect(clearChatContext).toHaveBeenCalledTimes(1);
		expect(sendMessage).not.toHaveBeenCalled();
	});

	it("sends /compact as a message when an organization skill owns the name", async () => {
		const compact = vi.fn();
		const sendMessage = vi.fn().mockResolvedValue({ queued: false });
		await submitChatTurn(
			buildParams({
				message: "/compact",
				organizationSkills: [{ name: "compact" }],
				compact,
				sendMessage,
			}),
		);
		expect(compact).not.toHaveBeenCalled();
		expect(sendMessage).toHaveBeenCalledWith(
			expect.objectContaining({
				content: [{ type: "text", text: "/compact" }],
			}),
		);
	});

	it("reports a failed compaction without sending", async () => {
		const store = createChatStore();
		const compact = vi.fn().mockRejectedValue(new Error("compact failed"));
		const sendMessage = vi.fn();

		await expect(
			submitChatTurn(
				buildParams({
					message: "/compact",
					store,
					compact,
					sendMessage,
				}),
			),
		).rejects.toThrow("compact failed");

		expect(compact).toHaveBeenCalledTimes(1);
		expect(sendMessage).not.toHaveBeenCalled();
		expect(toast.error).toHaveBeenCalled();
	});

	it("edits with a recovered model without scrolling", async () => {
		const originalMessage: ChatMessage = {
			...MockChatMessage,
			id: 5,
			model_config_id: "stale-model",
			content: [{ type: "text", text: "old" }],
		};
		const editMessage = vi.fn().mockResolvedValue(undefined);
		const scrollToEnd = vi.fn();
		const sendMessage = vi.fn();

		await submitChatTurn(
			buildParams({
				message: "new text",
				editingTarget: { kind: "history", id: 5 },
				store: seededStore([originalMessage]),
				editMessage,
				scrollToEnd,
				sendMessage,
			}),
		);

		expect(editMessage).toHaveBeenCalledWith({
			messageId: 5,
			req: expect.objectContaining({
				content: [{ type: "text", text: "new text" }],
				model_config_id: pickerModel.id,
				mcp_server_ids: ["mcp-1"],
			}),
		});
		expect(scrollToEnd).not.toHaveBeenCalled();
		expect(sendMessage).not.toHaveBeenCalled();
	});

	it.each([
		{ name: "restores the queue", queueUpdate: false },
		{
			name: "keeps a queue update received during the request",
			queueUpdate: true,
		},
	])("$name when a history edit fails", async ({ queueUpdate }) => {
		const store = createChatStore();
		const queued = { ...MockChatQueuedMessage, id: 7 };
		store.seed({
			messages: [textMessage(5, "user", "first")],
			queued_messages: [queued],
			has_more: false,
			snapshot_version: 1,
		});
		const updated = [{ ...queued, editing_since: "2024-01-01T00:00:01Z" }];
		const editMessage = vi.fn(async () => {
			if (queueUpdate) {
				store.setQueuedMessages(updated);
			}
			throw new Error("edit failed");
		});

		await expect(
			submitChatTurn(
				buildParams({
					message: "new text",
					editingTarget: { kind: "history", id: 5 },
					store,
					editMessage,
				}),
			),
		).rejects.toThrow("edit failed");

		expect(selectQueuedMessages(store.getSnapshot())).toEqual(
			queueUpdate ? updated : [queued],
		);
	});

	it("saves a queued row with its chips and the marker cleared and makes no chat send", async () => {
		const store = createChatStore();
		const queued = {
			...MockChatQueuedMessage,
			id: 7,
			editing_since: "2024-01-01T00:00:01Z",
		};
		store.seed({
			messages: [],
			queued_messages: [queued],
			has_more: false,
			snapshot_version: 1,
		});
		const saveQueuedMessage = vi.fn().mockResolvedValue(undefined);
		const editMessage = vi.fn();
		const sendMessage = vi.fn();

		await submitChatTurn(
			buildParams({
				message: "new text ",
				composerParts: [
					{ type: "text", text: "new text " },
					{ type: "skill-invocation", source: "project", name: "triage" },
					{
						type: "file-reference",
						reference: {
							fileName: "main.go",
							startLine: 3,
							endLine: 5,
							content: "func main() {}",
						},
					},
				],
				editingTarget: { kind: "queued", id: 7 },
				store,
				saveQueuedMessage,
				editMessage,
				sendMessage,
			}),
		);

		expect(saveQueuedMessage).toHaveBeenCalledWith(7, {
			content: [
				{ type: "text", text: "new text " },
				{
					type: "skill-invocation",
					skill_source: "project",
					skill_name: "triage",
				},
				{
					type: "file-reference",
					file_name: "main.go",
					start_line: 3,
					end_line: 5,
					content: "func main() {}",
				},
			],
			model_config_id: undefined,
			reasoning_effort: undefined,
			editing: false,
		});
		// The row shows the saved content, no longer under edit, until the
		// stored queue shows the row no longer under edit.
		expect(selectQueuedMessages(store.getSnapshot())).toEqual([
			{
				...queued,
				content: saveQueuedMessage.mock.calls[0][1].content,
				editing_since: undefined,
			},
		]);
		expect(editMessage).not.toHaveBeenCalled();
		expect(sendMessage).not.toHaveBeenCalled();
	});

	it.each([
		{
			name: "preserves",
			fastDirty: false,
			modelDirty: false,
			value: false,
			want: undefined,
		},
		{
			name: "enables",
			fastDirty: true,
			modelDirty: false,
			value: true,
			want: true,
		},
		{
			name: "disables",
			fastDirty: true,
			modelDirty: false,
			value: false,
			want: false,
		},
		{
			name: "resets on model switch",
			fastDirty: false,
			modelDirty: true,
			value: false,
			want: false,
		},
	])(
		"$name Fast on history edits",
		async ({ fastDirty, modelDirty, value, want }) => {
			const params = buildParams({
				editingTarget: { kind: "history", id: 5 },
				store: seededStore([
					{
						...MockChatMessage,
						id: 5,
						model_config_id: pickerModel.id,
						fast_mode: true,
					},
				]),
				effectiveFastMode: value,
				isEditFastModeDirty: fastDirty,
				isEditModelDirtyRef: { current: modelDirty },
			});
			await submitChatTurn(params);
			expect(params.editMessage).toHaveBeenCalledWith(
				expect.objectContaining({
					req: expect.objectContaining({ fast_mode: want }),
				}),
			);
		},
	);

	it.each([
		{ name: "omits", isDirty: false, want: undefined },
		{ name: "sends", isDirty: true, want: "high" },
	])(
		"$name reasoning effort on edit when the picker dirty flag is $isDirty",
		async ({ isDirty, want }) => {
			const originalMessage = {
				...MockChatMessage,
				id: 5,
				model_config_id: pickerModel.id,
			};
			const editMessage = vi.fn().mockResolvedValue(undefined);
			await submitChatTurn(
				buildParams({
					message: "new text",
					editingTarget: { kind: "history", id: 5 },
					store: seededStore([originalMessage]),
					effectiveReasoningEffort: "high",
					isEditReasoningEffortDirtyRef: { current: isDirty },
					editMessage,
				}),
			);
			expect(editMessage).toHaveBeenCalledWith(
				expect.objectContaining({
					req: expect.objectContaining({
						reasoning_effort: want,
						model_config_id: undefined,
					}),
				}),
			);
		},
	);

	it("reports send failures and invalidates the chat", async () => {
		const store = seededStore([textMessage(1, "user", "first")]);
		const error = new Error("send failed");
		const sendMessage = vi.fn().mockRejectedValue(error);
		const onRequestError = vi.fn();
		const invalidateChat = vi.fn();
		const scrollToEnd = vi.fn(() => {
			expect(visibleTexts(store)).toEqual(["first"]);
		});

		await expect(
			submitChatTurn(
				buildParams({
					store,
					sendMessage,
					onRequestError,
					invalidateChat,
					scrollToEnd,
				}),
			),
		).rejects.toThrow("send failed");

		expect(scrollToEnd).toHaveBeenCalledWith({ behavior: "smooth" });
		expect(visibleTexts(store)).toEqual(["first"]);
		expect(onRequestError).toHaveBeenCalledWith(error);
		expect(invalidateChat).toHaveBeenCalledWith("chat-1");
	});

	it("shows an edit from submit until the stream reaches it", async () => {
		const store = seededStore([
			textMessage(1, "user", "first"),
			textMessage(2, "assistant", "answer"),
			textMessage(3, "user", "old"),
			textMessage(4, "assistant", "old answer"),
		]);
		store.setQueuedMessages([{ ...MockChatQueuedMessage, id: 8 }]);
		store.applyMessagePart({ type: "text", text: "old partial answer" });
		const edit = createDeferred<undefined>();
		const editMessage = vi.fn(() => edit.promise);

		const submitted = submitChatTurn(
			buildParams({
				message: "new",
				editingTarget: { kind: "history", id: 3 },
				store,
				editMessage,
			}),
		);
		const queuedIDs = () =>
			selectQueuedMessages(store.getSnapshot()).map((row) => row.id);
		expect(visibleTexts(store)).toEqual(["first", "answer", "new"]);
		expect(queuedIDs()).toEqual([8]);
		expect(selectStreamState(store.getSnapshot())).toBeNull();

		edit.resolve(undefined);
		await submitted;
		// A status and a history reset do not end the pending edit.
		store.batch(() => {
			store.applyServerChatStatus("running");
			store.resetHistoryFrom(3, 2);
		});
		expect(visibleTexts(store)).toEqual(["first", "answer", "new"]);

		store.batch(() => {
			store.upsertDurableMessages([textMessage(9, "user", "new")]);
			store.setQueuedMessages([]);
		});
		expect(visibleTexts(store)).toEqual(["first", "answer", "new"]);
		expect(selectOrderedMessageIDs(store.getSnapshot())).toEqual([1, 2, 9]);
		expect(queuedIDs()).toEqual([]);
	});

	it("restores the transcript when an edit fails", async () => {
		const store = seededStore([
			textMessage(1, "user", "first"),
			textMessage(2, "assistant", "answer"),
		]);
		const error = new Error("edit failed");
		const onRequestError = vi.fn();
		const scrollToEnd = vi.fn(() => {
			expect(visibleTexts(store)).toEqual(["first", "answer"]);
		});

		await expect(
			submitChatTurn(
				buildParams({
					message: "new",
					editingTarget: { kind: "history", id: 1 },
					store,
					editMessage: vi.fn().mockRejectedValue(error),
					onRequestError,
					scrollToEnd,
				}),
			),
		).rejects.toThrow("edit failed");

		expect(scrollToEnd).toHaveBeenCalledWith({ behavior: "smooth" });
		expect(onRequestError).toHaveBeenCalledWith(error);
		expect(visibleTexts(store)).toEqual(["first", "answer"]);
	});

	it("shows a sent message from submit until the stream reports it", async () => {
		const store = seededStore([textMessage(1, "user", "first")]);
		const send = createDeferred<{ queued: boolean }>();
		const sendMessage = vi.fn(() => send.promise);

		const submitted = submitChatTurn(buildParams({ store, sendMessage }));
		expect(visibleTexts(store)).toEqual(["first", "hello"]);

		send.resolve({ queued: false });
		await submitted;
		expect(sendMessage).toHaveBeenCalledWith(
			expect.objectContaining({
				model_config_id: pickerModel.id,
				mcp_server_ids: ["mcp-1"],
			}),
		);
		expect(visibleTexts(store)).toEqual(["first", "hello"]);

		store.batch(() => {
			store.upsertDurableMessages([textMessage(9, "user", "hello")]);
			store.applyServerChatStatus("running");
		});
		expect(visibleTexts(store)).toEqual(["first", "hello"]);
		expect(selectOrderedMessageIDs(store.getSnapshot())).toEqual([1, 9]);
	});

	it("shows a send once when the stream reports it before the response", async () => {
		const store = seededStore([textMessage(1, "user", "first")]);
		const shown: ReturnType<typeof visibleTexts>[] = [];
		store.subscribe(() => shown.push(visibleTexts(store)));
		const sendMessage = vi.fn(async () => {
			store.batch(() => {
				store.upsertDurableMessages([textMessage(9, "user", "hello")]);
				store.applyServerChatStatus("running");
			});
			return { queued: false };
		});

		await submitChatTurn(buildParams({ store, sendMessage }));

		expect(shown.length).toBeGreaterThan(1);
		expect(shown).toEqual(shown.map(() => ["first", "hello"]));
		expect(selectOrderedMessageIDs(store.getSnapshot())).toEqual([1, 9]);
	});

	it.each([
		{ busyBehavior: undefined, lane: "steer" },
		{ busyBehavior: "queue", lane: "queue" },
	] as const)(
		"shows a send to a running chat in the $lane lane until the stream reports it",
		async ({ busyBehavior, lane }) => {
			const store = seededStore([], "running");
			const queued: ChatQueuedMessage = {
				...MockChatQueuedMessage,
				id: 4,
				busy_behavior: lane,
				content: [{ type: "text", text: "hello" }],
			};

			await submitChatTurn(buildParams({ store, busyBehavior }));
			expect(
				selectQueuedMessages(store.getSnapshot()).map((row) => [
					row.busy_behavior,
					row.content,
				]),
			).toEqual([[lane, queued.content]]);

			store.setQueuedMessages([queued]);
			expect(selectQueuedMessages(store.getSnapshot())).toEqual([queued]);
		},
	);

	it("clears plan mode when implementing the plan", async () => {
		const sendMessage = vi.fn().mockResolvedValue({ queued: false });
		const setCachedChatPlanMode = vi.fn();

		await submitChatTurn(
			buildParams({
				message: "Implement the plan.",
				clearPlanMode: true,
				sendMessage,
				setCachedChatPlanMode,
			}),
		);

		expect(sendMessage).toHaveBeenCalledWith(
			expect.objectContaining({ plan_mode: "" }),
		);
		expect(setCachedChatPlanMode).toHaveBeenCalledWith("chat-1", undefined);
	});

	it("sends the busy behavior only when the caller sets it", async () => {
		const sendMessage = vi.fn().mockResolvedValue({ queued: true });

		await submitChatTurn(buildParams({ sendMessage, busyBehavior: "queue" }));
		await submitChatTurn(buildParams({ sendMessage }));

		expect(sendMessage).toHaveBeenNthCalledWith(
			1,
			expect.objectContaining({ busy_behavior: "queue" }),
		);
		expect(sendMessage).toHaveBeenNthCalledWith(
			2,
			expect.not.objectContaining({ busy_behavior: expect.anything() }),
		);
	});

	it("leaves plan mode untouched on an ordinary send", async () => {
		const sendMessage = vi.fn().mockResolvedValue({ queued: false });
		const setCachedChatPlanMode = vi.fn();

		await submitChatTurn(buildParams({ sendMessage, setCachedChatPlanMode }));

		expect(sendMessage).toHaveBeenCalledWith(
			expect.not.objectContaining({ plan_mode: expect.anything() }),
		);
		expect(setCachedChatPlanMode).not.toHaveBeenCalled();
	});
});
