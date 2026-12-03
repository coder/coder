import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "react-query";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("#/components/Toaster/toast", () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn() }),
}));

import { API } from "#/api/api";
import {
	chatProjectSummariesKey,
	chatProjectsKey,
} from "#/api/queries/chatProjects";
import { chatEntityKey } from "#/api/queries/chats";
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
} = {}) => {
	const queryClient = createTestQueryClient();
	queryClient.setDefaultOptions({
		queries: { gcTime: Number.POSITIVE_INFINITY },
	});
	queryClient.setQueryData(chatEntityKey(MockChat.id), {
		...MockChat,
		pin_order: chatPinned ? 1 : 0,
		project_id: fromUnpinnedProject ? MockOtherProject.id : undefined,
	});
	queryClient.setQueryData(chatProjectsKey, [
		MockChatProject,
		MockOtherProject,
	]);
	queryClient.setQueryData(chatProjectSummariesKey, [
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
	]);
	return renderHook(() => useMoveChatToProject(), {
		wrapper: ({ children }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		),
	});
};

describe("useMoveChatToProject", () => {
	afterEach(() => {
		vi.restoreAllMocks();
		vi.mocked(toast).mockClear();
	});

	it("offers to pin the unpinned project a chat moved into", async () => {
		vi.spyOn(API.experimental, "updateChat").mockResolvedValue(undefined);
		const pin = vi
			.spyOn(API.experimental, "pinChatProject")
			.mockResolvedValue(undefined);
		const { result } = renderMove();

		await act(() =>
			result.current.mutateAsync({
				chatId: MockChat.id,
				projectId: MockChatProject.id,
			}),
		);

		expect(toast).toHaveBeenCalledWith(
			`Chat moved to ${MockChatProject.name}`,
			expect.anything(),
		);
		const action: unknown = vi.mocked(toast).mock.calls[0][1]?.action;
		if (
			action === null ||
			typeof action !== "object" ||
			!("onClick" in action) ||
			typeof action.onClick !== "function"
		) {
			throw new Error("expected the toast to carry a Pin project action");
		}
		action.onClick();
		await waitFor(() =>
			expect(pin).toHaveBeenCalledWith(
				MockChatProject.organization_id,
				MockChatProject.id,
			),
		);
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

			expect(toast).not.toHaveBeenCalled();
		},
	);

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

		expect(toast).not.toHaveBeenCalled();
	});
});
