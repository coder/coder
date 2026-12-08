import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("#/components/Toaster/toast", () => ({
	toast: { info: vi.fn(), error: vi.fn() },
}));

import { API } from "#/api/api";
import {
	chatProjectSummariesKey,
	chatProjectsKey,
} from "#/api/queries/chatProjects";
import { chatListKey, toChatListParams } from "#/api/queries/chats";
import type { ChatProjectSummary } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { MockChat } from "#/testHelpers/chatEntities";
import { createDeferred } from "#/testHelpers/deferred";
import {
	MockChatProject,
	MockChatProjectSummary,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { useMoveChatToProject } from "./MoveToProjectMenuItems";

const MockOtherProject = { ...MockChatProject, id: "other", name: "Other" };

const renderMove = ({
	chatPinned = false,
	projectPinned = false,
	fromUnpinnedProject = false,
	summariesCached = true,
} = {}) => {
	const queryClient = createTestQueryClient();
	queryClient.setDefaultOptions({
		queries: { gcTime: Number.POSITIVE_INFINITY },
	});
	queryClient.setQueryData(chatListKey(toChatListParams()), {
		pages: [
			[
				{
					...MockChat,
					pin_order: chatPinned ? 1 : 0,
					project_id: fromUnpinnedProject ? MockOtherProject.id : undefined,
				},
			],
		],
		pageParams: [0],
	});
	queryClient.setQueryData(chatProjectsKey, [
		MockChatProject,
		MockOtherProject,
	]);
	const summaries = [
		{
			...MockChatProjectSummary,
			pinned: projectPinned,
			pin_order: projectPinned ? 1 : 0,
		},
		{
			...MockChatProjectSummary,
			project_id: MockOtherProject.id,
			pinned: false,
			pin_order: 0,
		},
	];
	if (summariesCached) {
		queryClient.setQueryData(chatProjectSummariesKey, summaries);
	} else {
		vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue(
			summaries,
		);
	}
	return renderHook(() => useMoveChatToProject(), {
		wrapper: ({ children }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		),
	});
};

const moveIntoUnpinnedProject = async ({ summariesCached = true } = {}) => {
	vi.spyOn(API.experimental, "updateChat").mockResolvedValue(undefined);
	const { result } = renderMove({ summariesCached });
	await act(() =>
		result.current.mutateAsync({
			chatId: MockChat.id,
			projectId: MockChatProject.id,
		}),
	);
	await waitFor(() =>
		expect(toast.info).toHaveBeenCalledWith(
			`Chat moved to ${MockChatProject.name}.`,
			expect.objectContaining({
				action: expect.objectContaining({ label: "Pin project" }),
			}),
		),
	);
	const action: unknown = vi.mocked(toast.info).mock.calls[0][1]?.action;
	if (
		action === null ||
		typeof action !== "object" ||
		!("onClick" in action) ||
		typeof action.onClick !== "function"
	) {
		throw new Error("expected the toast to carry a Pin project action");
	}
	return action.onClick;
};

describe("useMoveChatToProject", () => {
	afterEach(() => {
		vi.restoreAllMocks();
		vi.clearAllMocks();
	});

	it("offers to pin the unpinned project a chat moved into", async () => {
		const pin = vi
			.spyOn(API.experimental, "pinChatProject")
			.mockResolvedValue(undefined);
		const pinProject = await moveIntoUnpinnedProject();

		pinProject();

		await waitFor(() =>
			expect(pin).toHaveBeenCalledWith(
				MockChatProject.organization_id,
				MockChatProject.id,
			),
		);
	});

	it("offers to pin once the project summaries load", async () => {
		await moveIntoUnpinnedProject({ summariesCached: false });
	});

	it("reports a failed pin", async () => {
		vi.spyOn(API.experimental, "pinChatProject").mockRejectedValue(
			new Error("pin failed"),
		);
		const pinProject = await moveIntoUnpinnedProject();

		pinProject();

		await waitFor(() => expect(toast.error).toHaveBeenCalledWith("pin failed"));
	});

	it.each([
		{ chatPinned: true },
		{ projectPinned: true },
		{ fromUnpinnedProject: true },
	])(
		"stays quiet when the chat stays in or was already out of the sidebar (%o)",
		async (pins) => {
			vi.spyOn(API.experimental, "updateChat").mockResolvedValue(undefined);
			const { result } = renderMove(pins);

			await act(() =>
				result.current.mutateAsync({
					chatId: MockChat.id,
					projectId: MockChatProject.id,
				}),
			);

			expect(toast.info).not.toHaveBeenCalled();
		},
	);

	it("stays quiet about a move replaced while the project summaries load", async () => {
		const summaries = createDeferred<ChatProjectSummary[]>();
		vi.spyOn(API.experimental, "updateChat").mockResolvedValue(undefined);
		const { result } = renderMove({ summariesCached: false });
		vi.mocked(API.experimental.getChatProjectSummaries).mockReturnValue(
			summaries.promise,
		);

		await act(() =>
			result.current.mutateAsync({
				chatId: MockChat.id,
				projectId: MockChatProject.id,
			}),
		);
		await act(() =>
			result.current.mutateAsync({ chatId: MockChat.id, projectId: null }),
		);
		summaries.resolve([
			{ ...MockChatProjectSummary, pinned: false, pin_order: 0 },
		]);
		await waitFor(() =>
			expect(API.experimental.getChatProjectSummaries).toHaveBeenCalled(),
		);
		await act(() => summaries.promise);

		expect(toast.info).not.toHaveBeenCalled();
	});

	it("stays quiet about a move that a later move of the chat replaced", async () => {
		const first = createDeferred<undefined>();
		const update = vi
			.spyOn(API.experimental, "updateChat")
			.mockImplementation((_id, req) =>
				req.project_id === MockChatProject.id
					? first.promise
					: Promise.resolve(undefined),
			);
		const { result } = renderMove();

		const firstMove = result.current.mutateAsync({
			chatId: MockChat.id,
			projectId: MockChatProject.id,
		});
		await waitFor(() => expect(update).toHaveBeenCalledOnce());
		await act(() =>
			result.current.mutateAsync({
				chatId: MockChat.id,
				projectId: MockOtherProject.id,
			}),
		);
		first.resolve(undefined);
		await act(() => firstMove);

		expect(toast.info).not.toHaveBeenCalled();
	});
});
