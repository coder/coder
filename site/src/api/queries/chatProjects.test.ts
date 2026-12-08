import {
	MutationCache,
	MutationObserver,
	QueryClient,
	QueryObserver,
} from "react-query";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { API } from "#/api/api";
import type { ChatProjectRole, ChatProjectSummary } from "#/api/typesGenerated";
import {
	MockChatProject,
	MockChatProjectSummary,
	mockApiError,
} from "#/testHelpers/entities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import {
	chatProject,
	chatProjectACLKey,
	chatProjectInstructionsKey,
	chatProjectSummaries,
	chatProjectSummariesKey,
	chatProjectsKey,
	createChatProject,
	deleteChatProject,
	joinChatProjectSummaries,
	pinChatProject,
	reorderChatProjectPins,
	setChatProjectRole,
	unpinChatProject,
	updateChatProject,
} from "./chatProjects";
import {
	chatEntitiesFamilyKey,
	chatListFamilyKey,
	chatPromptsKey,
	chatSearchFamilyKey,
} from "./chats";

describe("chatProject", () => {
	it("selects the project with the ID, or null when the list lacks it", () => {
		const other = { ...MockChatProject, id: "other-project" };
		const projects = [MockChatProject, other];

		expect(chatProject(other.id).select?.(projects)).toBe(other);
		expect(chatProject("missing").select?.(projects)).toBeNull();
	});
});

describe("chat project mutations", () => {
	const projectKeys = [chatProjectsKey];
	const chatKeys = [
		[...chatListFamilyKey, { q: "" }],
		[...chatSearchFamilyKey, { q: "x" }],
		[...chatEntitiesFamilyKey, "chat-1"],
	];
	const seed = () => {
		const queryClient = createTestQueryClient();
		for (const key of [...projectKeys, ...chatKeys]) {
			queryClient.setQueryData(key, {});
		}
		return queryClient;
	};
	// The callbacks ignore their arguments.
	const settle = (options: { onSettled?: (...args: never[]) => unknown }) =>
		options.onSettled?.();
	const isInvalidated = (
		queryClient: ReturnType<typeof createTestQueryClient>,
		key: readonly unknown[],
	) => queryClient.getQueryState(key)?.isInvalidated;

	it("refreshes only the project list after a create or update", async () => {
		for (const factory of [createChatProject, updateChatProject]) {
			const queryClient = seed();
			await settle(factory(queryClient));
			expect(isInvalidated(queryClient, chatProjectsKey)).toBe(true);
			for (const key of chatKeys) {
				expect(isInvalidated(queryClient, key)).toBe(false);
			}
		}
	});

	it("refreshes chat lists, searches, and entities after a delete", async () => {
		const queryClient = seed();
		const nestedKey = chatPromptsKey("chat-1");
		queryClient.setQueryData(nestedKey, {});
		await settle(deleteChatProject(queryClient));
		for (const key of [...projectKeys, ...chatKeys]) {
			expect(isInvalidated(queryClient, key)).toBe(true);
		}
		// A chat's nested queries do not depend on its project.
		expect(isInvalidated(queryClient, nestedKey)).toBe(false);
	});

	it("refreshes only the summaries after a pin change", async () => {
		for (const factory of [
			pinChatProject,
			reorderChatProjectPins,
			unpinChatProject,
		]) {
			const queryClient = seed();
			queryClient.setQueryData(chatProjectSummariesKey, []);
			await settle(factory(queryClient));
			expect(isInvalidated(queryClient, chatProjectSummariesKey)).toBe(true);
			expect(isInvalidated(queryClient, chatKeys[0])).toBe(false);
			expect(isInvalidated(queryClient, chatProjectsKey)).toBe(false);
			expect(isInvalidated(queryClient, chatKeys[1])).toBe(false);
		}
	});
});

describe("reorderChatProjectPins", () => {
	const setup = () => {
		const queryClient = createTestQueryClient();
		// Keeps the summaries cached without an observer.
		queryClient.setQueryDefaults(chatProjectSummariesKey, {
			gcTime: Number.POSITIVE_INFINITY,
		});
		queryClient.setQueryData(
			chatProjectSummariesKey,
			["launch", "billing", "ops"].map((id, index) => ({
				...MockChatProjectSummary,
				project_id: id,
				pin_order: index + 1,
			})),
		);
		const requests: {
			projectIds: readonly string[];
			settle: (error?: unknown) => void;
		}[] = [];
		vi.spyOn(API.experimental, "reorderChatProjectPins").mockImplementation(
			(req) =>
				new Promise((resolve, reject) => {
					requests.push({
						projectIds: req.project_ids,
						settle: (error) => (error ? reject(error) : resolve()),
					});
				}),
		);
		onTestFinished(() => {
			vi.restoreAllMocks();
		});
		const reorder = (...projectIds: string[]) =>
			new MutationObserver(
				queryClient,
				reorderChatProjectPins(queryClient),
			).mutate(projectIds);
		const pinnedIds = () =>
			(
				queryClient.getQueryData<ChatProjectSummary[]>(
					chatProjectSummariesKey,
				) ?? []
			)
				.toSorted((a, b) => a.pin_order - b.pin_order)
				.map((s) => s.project_id);
		return { requests, reorder, pinnedIds };
	};

	it("shows the new order at once, with unlisted pins last, and restores the old order when the request fails", async () => {
		const { requests, reorder, pinnedIds } = setup();
		const reordered = reorder("ops", "launch");
		await vi.waitFor(() =>
			expect(pinnedIds()).toEqual(["ops", "launch", "billing"]),
		);

		await vi.waitFor(() => expect(requests).toHaveLength(1));
		requests[0].settle(mockApiError({}));
		await expect(reordered).rejects.toBeDefined();
		expect(pinnedIds()).toEqual(["launch", "billing", "ops"]);
	});

	it("sends queued reorders one at a time, in order", async () => {
		const { requests, reorder } = setup();
		const first = reorder("ops", "launch", "billing");
		const second = reorder("billing", "ops", "launch");
		await vi.waitFor(() => expect(requests).toHaveLength(1));
		expect(requests[0].projectIds).toEqual(["ops", "launch", "billing"]);

		requests[0].settle();
		await first;
		await vi.waitFor(() => expect(requests).toHaveLength(2));
		expect(requests[1].projectIds).toEqual(["billing", "ops", "launch"]);
		requests[1].settle();
		await second;
	});

	it("keeps a later queued reorder when an earlier one fails", async () => {
		const { requests, reorder, pinnedIds } = setup();
		const first = reorder("ops", "launch", "billing");
		const second = reorder("billing", "ops", "launch");
		await vi.waitFor(() =>
			expect(pinnedIds()).toEqual(["billing", "ops", "launch"]),
		);

		await vi.waitFor(() => expect(requests.length).toBeGreaterThan(0));
		requests[0].settle(mockApiError({}));
		await expect(first).rejects.toBeDefined();
		expect(pinnedIds()).toEqual(["billing", "ops", "launch"]);
		await vi.waitFor(() => expect(requests).toHaveLength(2));
		requests[1].settle();
		await second;
	});
});

describe("joinChatProjectSummaries", () => {
	it("pairs summaries with their projects in summary order and leaves out a summary whose project is not listed", () => {
		const mockOtherProject = { ...MockChatProject, id: "other-project" };

		const joined = joinChatProjectSummaries(
			[MockChatProject, mockOtherProject],
			[
				{ ...MockChatProjectSummary, project_id: mockOtherProject.id },
				{ ...MockChatProjectSummary, project_id: "unlisted-project" },
				MockChatProjectSummary,
			],
		);

		expect(joined.map((summary) => summary.project)).toEqual([
			mockOtherProject,
			MockChatProject,
		]);
	});
});

describe("unpinChatProject", () => {
	it("unpins the project in the cached summaries at once, through refetches, and restores it when the unpin fails", async () => {
		const queryClient = createTestQueryClient();
		queryClient.setQueryData(chatProjectSummariesKey, [MockChatProjectSummary]);
		// The server keeps the pin until the unpin commits.
		vi.spyOn(API.experimental, "getChatProjectSummaries").mockResolvedValue([
			MockChatProjectSummary,
		]);
		// An active observer, like the sidebar, so invalidations refetch.
		const unsubscribe = new QueryObserver(queryClient, {
			...chatProjectSummaries(),
			staleTime: Number.POSITIVE_INFINITY,
		}).subscribe(() => {});
		const isPinned = () =>
			queryClient.getQueryData<ChatProjectSummary[]>(
				chatProjectSummariesKey,
			)?.[0].pinned;
		let rejectUnpin: (error: unknown) => void = () => {};
		vi.spyOn(API.experimental, "unpinChatProject").mockReturnValue(
			new Promise((_resolve, reject) => {
				rejectUnpin = reject;
			}),
		);
		onTestFinished(() => {
			unsubscribe();
			vi.restoreAllMocks();
		});

		const unpin = new MutationObserver(
			queryClient,
			unpinChatProject(queryClient),
		).mutate(MockChatProject);
		await vi.waitFor(() => expect(isPinned()).toBe(false));

		await queryClient.refetchQueries({ queryKey: chatProjectSummariesKey });
		expect(isPinned()).toBe(false);

		rejectUnpin(mockApiError({}));
		await expect(unpin).rejects.toBeDefined();
		await vi.waitFor(() => expect(queryClient.isFetching()).toBe(0));
		expect(isPinned()).toBe(true);
	});

	it("keeps the restored pin when a summaries fetch lands while a failed unpin settles", async () => {
		let landFetch = () => {};
		const queryClient = new QueryClient({
			// Runs after the mutation's onError, while it still counts as pending.
			mutationCache: new MutationCache({
				onSettled: async () => {
					landFetch();
					await new Promise((resolve) => setTimeout(resolve, 0));
				},
			}),
			defaultOptions: { queries: { retry: false, gcTime: 0 } },
		});
		queryClient.setQueryData(chatProjectSummariesKey, [MockChatProjectSummary]);
		const unsubscribe = new QueryObserver(queryClient, {
			...chatProjectSummaries(),
			staleTime: Number.POSITIVE_INFINITY,
		}).subscribe(() => {});
		let rejectUnpin: (error: unknown) => void = () => {};
		vi.spyOn(API.experimental, "unpinChatProject").mockReturnValue(
			new Promise((_resolve, reject) => {
				rejectUnpin = reject;
			}),
		);
		vi.spyOn(API.experimental, "getChatProjectSummaries").mockReturnValue(
			new Promise((resolve) => {
				landFetch = () => resolve([MockChatProjectSummary]);
			}),
		);
		onTestFinished(() => {
			unsubscribe();
			vi.restoreAllMocks();
		});

		const unpin = new MutationObserver(
			queryClient,
			unpinChatProject(queryClient),
		).mutate(MockChatProject);
		await vi.waitFor(() =>
			expect(API.experimental.unpinChatProject).toHaveBeenCalled(),
		);
		void queryClient.refetchQueries({ queryKey: chatProjectSummariesKey });
		rejectUnpin(mockApiError({}));
		await expect(unpin).rejects.toBeDefined();
		await vi.waitFor(() => expect(queryClient.isFetching()).toBe(0));

		expect(
			queryClient.getQueryData<ChatProjectSummary[]>(
				chatProjectSummariesKey,
			)?.[0].pinned,
		).toBe(true);
	});
});

type Principal = { kind: "user" | "group"; id: string };

describe("setChatProjectRole", () => {
	const refreshedKeys = [
		chatProjectsKey,
		chatProjectACLKey(MockChatProject.id),
	];
	const otherKeys = [
		chatProjectInstructionsKey(MockChatProject.id),
		chatProjectACLKey("other-project"),
		chatProjectSummariesKey,
	];
	const setup = () => {
		const queryClient = createTestQueryClient();
		for (const key of [...refreshedKeys, ...otherKeys]) {
			queryClient.setQueryData(key, {});
		}
		const updateACL = vi
			.spyOn(API.experimental, "updateChatProjectACL")
			.mockResolvedValue();
		const mutate = (principal: Principal, role: ChatProjectRole) =>
			new MutationObserver(queryClient, setChatProjectRole(queryClient)).mutate(
				{ project: MockChatProject, principal, role },
			);
		return { queryClient, updateACL, mutate };
	};

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("sends user and group role changes", async () => {
		const { updateACL, mutate } = setup();

		await mutate({ kind: "user", id: "user-1" }, "admin");
		await mutate({ kind: "group", id: "group-1" }, "");

		const { organization_id, id } = MockChatProject;
		expect(updateACL.mock.calls).toEqual([
			[organization_id, id, { user_roles: { "user-1": "admin" } }],
			[organization_id, id, { group_roles: { "group-1": "" } }],
		]);
	});

	it("refreshes the project and its access after a change, even a forbidden one", async () => {
		for (const forbidden of [false, true]) {
			const { queryClient, updateACL, mutate } = setup();
			if (forbidden) {
				updateACL.mockRejectedValue({ ...mockApiError({}), status: 403 });
			}

			await mutate({ kind: "user", id: "user-1" }, "use").catch((error) =>
				expect(error).toMatchObject({ status: 403 }),
			);

			for (const key of refreshedKeys) {
				expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
			}
			for (const key of otherKeys) {
				expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
			}
		}
	});
});
