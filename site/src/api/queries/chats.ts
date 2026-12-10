import {
	type InfiniteData,
	infiniteQueryOptions,
	type QueryClient,
	type QueryKey,
	queryOptions,
	skipToken,
} from "react-query";
import {
	API,
	type ChatPlanModeOrClear,
	type CreateChatMessageRequestWithClearablePlanMode,
} from "#/api/api";
import { getErrorStatus, isWorkspaceNotFound } from "#/api/errors";
import type * as TypesGen from "#/api/typesGenerated";
import { ChatListSources } from "#/api/typesGenerated";
import { authorizationKey } from "./authCheck";
import { organizationsPermissions } from "./organizations";
import { workspaceQuotaKey } from "./workspaceQuota";
import { invalidateWorkspaceListQueries } from "./workspaces";

const chatCollectionsKey = ["chats", "collections"] as const;

export const chatListFamilyKey = [...chatCollectionsKey, "list"] as const;

export const chatSearchFamilyKey = [...chatCollectionsKey, "search"] as const;

/**
 * Chat lists scoped to one project. Kept outside chatListFamilyKey because
 * the sidebar cache helpers assume every key in that family is a sidebar list
 * built by chatListKey.
 */
export const chatProjectListFamilyKey = [
	...chatCollectionsKey,
	"project-list",
] as const;

const chatsByWorkspaceFamilyKey = [
	...chatCollectionsKey,
	"by-workspace",
] as const;

export const chatEntitiesFamilyKey = ["chats", "entities"] as const;

export const chatEntityKey = (chatId: string) =>
	[...chatEntitiesFamilyKey, chatId] as const;

export const chatFilesKey = ["chats", "files"] as const;

const chatAnalyticsKey = ["chats", "analytics"] as const;

const chatConfigKey = ["chats", "config"] as const;

export type ChatListPRStatusFilter =
	| "draft"
	| "open"
	| "merged"
	| "closed"
	| "none";
type ChatListStatusFilter = "read" | "unread";
// Interrupting is a brief stop-in-progress state, so it is not its own
// filter. Selecting Working includes it.
export const CHAT_STATUS_FILTER_ORDER = [
	"requires_action",
	"error",
	"running",
	"waiting",
	"paused",
] as const satisfies readonly Exclude<TypesGen.ChatStatus, "interrupting">[];
export const CHAT_STATUS_GROUP_ORDER = [
	"requires_action",
	"error",
	"running",
	"interrupting",
	"waiting",
	"paused",
] as const satisfies readonly TypesGen.ChatStatus[];
type _Assert<T extends true> = T;
type _ChatStatusFilterCovers = _Assert<
	Exclude<
		TypesGen.ChatStatus,
		"interrupting"
	> extends (typeof CHAT_STATUS_FILTER_ORDER)[number]
		? true
		: false
>;
type _ChatStatusGroupCovers = _Assert<
	TypesGen.ChatStatus extends (typeof CHAT_STATUS_GROUP_ORDER)[number]
		? true
		: false
>;

type ChatListParams = Readonly<{
	archived: boolean;
	prStatuses: readonly ChatListPRStatusFilter[];
	status: ChatListStatusFilter | "all";
	statuses: readonly TypesGen.ChatStatus[];
	sources: readonly TypesGen.ChatListSource[];
	excludeOwnProjectChats: boolean;
}>;

export type ChatListInput = Readonly<{
	archived?: boolean;
	prStatuses?: readonly ChatListPRStatusFilter[];
	chatStatus?: ChatListStatusFilter;
	statuses?: readonly TypesGen.ChatStatus[];
	sources?: readonly TypesGen.ChatListSource[];
	/** Leaves out the user's own unpinned chats in projects the user can use. */
	excludeOwnProjectChats?: boolean;
}>;

type ChatSearchParams = Readonly<{ q: string }>;

const chatsByWorkspaceKey = (workspaceIds: readonly string[]) =>
	[...chatsByWorkspaceFamilyKey, workspaceIds] as const;

export const CHAT_LIST_PR_STATUS_ORDER = [
	"draft",
	"open",
	"merged",
	"closed",
	"none",
] as const satisfies readonly ChatListPRStatusFilter[];

const chatListPRStatusSet = new Set<ChatListPRStatusFilter>(
	CHAT_LIST_PR_STATUS_ORDER,
);
const chatStatusFilterSet = new Set<TypesGen.ChatStatus>(
	CHAT_STATUS_FILTER_ORDER,
);

type InfiniteChatsCacheData = InfiniteData<TypesGen.Chat[]>;

/** Shared ordering keeps URL serialization stable. */
export const canonicalizeChatListPRStatuses = (
	prStatuses: Iterable<unknown>,
): readonly ChatListPRStatusFilter[] => {
	const selected = new Set<ChatListPRStatusFilter>();
	for (const prStatus of prStatuses) {
		if (
			typeof prStatus === "string" &&
			chatListPRStatusSet.has(prStatus as ChatListPRStatusFilter)
		) {
			selected.add(prStatus as ChatListPRStatusFilter);
		}
	}

	return CHAT_LIST_PR_STATUS_ORDER.filter((status) => selected.has(status));
};

/** Shared ordering keeps URL serialization stable. */
const canonicalizeChatListStatuses = (
	statuses: Iterable<unknown>,
): readonly TypesGen.ChatStatus[] => {
	const selected = new Set<TypesGen.ChatStatus>();
	for (const status of statuses) {
		if (
			typeof status === "string" &&
			chatStatusFilterSet.has(status as TypesGen.ChatStatus)
		) {
			selected.add(status as TypesGen.ChatStatus);
		}
	}

	return CHAT_STATUS_FILTER_ORDER.filter((status) => selected.has(status));
};

const canonicalWorkspaceIds = (
	workspaceIds: readonly string[],
): readonly string[] => {
	return [...new Set(workspaceIds)].sort();
};

export const chatsByWorkspace = (workspaceIds: readonly string[]) => {
	const sorted = canonicalWorkspaceIds(workspaceIds);
	return queryOptions({
		queryKey: chatsByWorkspaceKey(sorted),
		queryFn: ({ signal }) =>
			API.experimental.getChatsByWorkspace(sorted, signal),
		enabled: sorted.length > 0,
	});
};

/**
 * Writes an updater across every cached chat list entry by targeting the
 * list family prefix. Each filter combination is a separate query whose
 * key starts with that prefix, so setQueriesData hits them all at once;
 * setQueryData on a single key would silently miss the sibling variants.
 */
export const updateInfiniteChatsCache = (
	queryClient: QueryClient,
	updater: (chats: TypesGen.Chat[]) => TypesGen.Chat[],
) => {
	for (const queryKey of [chatListFamilyKey, chatProjectListFamilyKey]) {
		queryClient.setQueriesData<InfiniteChatsCacheData>({ queryKey }, (prev) => {
			if (!prev?.pages) return prev;
			const nextPages = prev.pages.map((page) => updater(page));
			// Only return a new reference if something actually changed.
			const changed = nextPages.some((page, i) => page !== prev.pages[i]);
			return changed ? { ...prev, pages: nextPages } : prev;
		});
	}
};

/**
 * Prepends a new chat to the first page of every infinite chats query
 * in the cache, but only if the chat doesn't already exist in any
 * page. This avoids the per-page duplication that would occur if
 * a prepend updater were passed to updateInfiniteChatsCache, which
 * runs independently on each page. Lists whose archive or status
 * filters exclude the chat are skipped, and so are lists that exclude own
 * project chats when the caller knows the chat is one.
 */
export const prependToInfiniteChatsCache = (
	queryClient: QueryClient,
	chat: TypesGen.Chat,
	{ isOwnProjectChat = false }: { isOwnProjectChat?: boolean } = {},
) => {
	const queries = queryClient.getQueriesData<InfiniteChatsCacheData>({
		queryKey: chatListFamilyKey,
	});
	for (const [queryKey] of queries) {
		const archivedFilter = archivedFilterForChatListKey(queryKey);
		if (archivedFilter !== undefined && archivedFilter !== chat.archived) {
			continue;
		}
		const params = chatListMembershipOf(queryKey)?.params;
		if (params && !statusFilterAdmits(params.statuses, chat.status)) {
			continue;
		}
		if (isOwnProjectChat && params?.excludeOwnProjectChats) {
			continue;
		}
		queryClient.setQueryData<InfiniteChatsCacheData>(queryKey, (prev) => {
			if (!prev?.pages) return prev;
			// Check across ALL pages to avoid duplicates.
			const exists = prev.pages.some((page) =>
				page.some((c) => c.id === chat.id),
			);
			if (exists) return prev;
			// Only prepend to the first page.
			const nextPages = prev.pages.map((page, i) =>
				i === 0 ? [chat, ...page] : page,
			);
			return { ...prev, pages: nextPages };
		});
	}
	// Growing the first page of a project list would shift its offset
	// pagination and duplicate a row on the next page, so refetch it instead.
	if (chat.project_id && !chat.archived && !chat.parent_chat_id) {
		void queryClient.invalidateQueries({
			queryKey: projectChatsKey(chat.project_id),
		});
	}
};

/**
 * A list's filters, read from its cache key. Project page lists have none
 * but their project.
 */
type ChatListMembership = {
	readonly params: ChatListParams | undefined;
	readonly projectId: string | undefined;
};

const isChatListParams = (params: unknown): params is ChatListParams =>
	params !== null &&
	typeof params === "object" &&
	"archived" in params &&
	typeof params.archived === "boolean" &&
	"status" in params &&
	typeof params.status === "string" &&
	"statuses" in params &&
	Array.isArray(params.statuses) &&
	"prStatuses" in params &&
	Array.isArray(params.prStatuses) &&
	"sources" in params &&
	Array.isArray(params.sources) &&
	"excludeOwnProjectChats" in params &&
	typeof params.excludeOwnProjectChats === "boolean";

// Inverse of chatListKey, projectChatsKey and projectFolderChatsKey.
const chatListMembershipOf = (
	queryKey: readonly unknown[],
): ChatListMembership | undefined => {
	if (
		queryKey.length === chatListFamilyKey.length + 1 &&
		chatListFamilyKey.every((part, i) => queryKey[i] === part)
	) {
		const params = queryKey[chatListFamilyKey.length];
		return isChatListParams(params)
			? { params, projectId: undefined }
			: undefined;
	}
	if (!chatProjectListFamilyKey.every((part, i) => queryKey[i] === part)) {
		return undefined;
	}
	const projectId = queryKey[chatProjectListFamilyKey.length];
	if (typeof projectId !== "string") {
		return undefined;
	}
	if (queryKey.length === chatProjectListFamilyKey.length + 1) {
		return { params: undefined, projectId };
	}
	const params = queryKey[chatProjectListFamilyKey.length + 1];
	return queryKey.length === chatProjectListFamilyKey.length + 2 &&
		isChatListParams(params)
		? { params, projectId }
		: undefined;
};

/**
 * Reports whether a chat status filter admits a status. Running includes
 * interrupting, as in getChatListQueryString.
 */
const statusFilterAdmits = (
	filterStatuses: readonly TypesGen.ChatStatus[],
	status: TypesGen.ChatStatus,
): boolean => {
	const statuses = canonicalizeChatListStatuses(filterStatuses);
	return (
		statuses.length === 0 ||
		statuses.length === CHAT_STATUS_FILTER_ORDER.length ||
		statuses.includes(status === "interrupting" ? "running" : status)
	);
};

/**
 * Whether a list would list a chat: "unknown" when the client cannot tell,
 * as for a PR status filter, so the caller refetches that list instead.
 */
type ChatListAdmission = "admits" | "rejects" | "unknown";

type MoveChatToTopOptions = {
	readonly currentUserId: string;
	/**
	 * Whether the sidebar list leaves the chat out as one of the user's own
	 * project chats, or undefined when the client cannot tell, as before the
	 * project summaries load.
	 */
	readonly isOwnProjectChat: boolean | undefined;
};

/** Checks a chat that a list has not loaded against the list's filters. */
const chatListAdmissionOf = (
	{ params, projectId }: ChatListMembership,
	chat: TypesGen.Chat,
	{ currentUserId, isOwnProjectChat }: MoveChatToTopOptions,
): ChatListAdmission => {
	if (projectId !== undefined && chat.project_id !== projectId) {
		return "rejects";
	}
	if (params === undefined) {
		return chat.archived ? "rejects" : "admits";
	}
	const sources = new Set(params.sources);
	if (
		params.archived !== chat.archived ||
		!statusFilterAdmits(params.statuses, chat.status) ||
		(sources.size === 1 &&
			!sources.has(
				chat.owner_id === currentUserId ? "created_by_me" : "shared_with_me",
			))
	) {
		return "rejects";
	}
	// Folders list their own project's chats, so only the sidebar list
	// leaves them out.
	const excludesOwnProjectChat =
		projectId === undefined && params.excludeOwnProjectChats;
	if (excludesOwnProjectChat && isOwnProjectChat === true) {
		return "rejects";
	}
	// The client cannot evaluate PR status, the unread state (watch events
	// do not carry it), or the own-project rule without the summaries.
	if (
		params.prStatuses.length > 0 ||
		params.status !== "all" ||
		(excludesOwnProjectChat && isOwnProjectChat === undefined)
	) {
		return "unknown";
	}
	return "admits";
};

/**
 * Moves a chat that started a turn to the top of every cached chat list
 * whose filters admit it, below the user's pinned chats, where the server
 * now lists it. A list that has not loaded the chat fetches the complete root,
 * and a list whose filters the client cannot evaluate is refetched. The
 * rows in between shift one place across page boundaries, so pages before
 * the last keep their length. The last page keeps the row pushed off its
 * end; {@link nextChatPageOffset} keeps the next page from repeating it.
 */
export const moveChatToTopOfChatLists = (
	queryClient: QueryClient,
	chat: TypesGen.Chat,
	options: MoveChatToTopOptions,
) => {
	if (chat.parent_chat_id) {
		return;
	}
	const isOwnPinned = (c: TypesGen.Chat) =>
		c.owner_id === options.currentUserId && c.pin_order > 0;
	const queries = [chatListFamilyKey, chatProjectListFamilyKey].flatMap(
		(queryKey) =>
			queryClient.getQueriesData<InfiniteChatsCacheData>({ queryKey }),
	);
	let rootRequest: Promise<TypesGen.Chat> | undefined;
	return Promise.all(
		queries.map(async ([queryKey, data]) => {
			const membership = chatListMembershipOf(queryKey);
			if (
				!membership ||
				!isInfiniteChatsCacheData(data) ||
				data.pages.length === 0
			) {
				return;
			}
			const rows = data.pages.flat();
			const cachedIndex = rows.findIndex((c) => c.id === chat.id);
			let listedChat = cachedIndex === -1 ? chat : rows[cachedIndex];
			if (isOwnPinned(listedChat)) {
				return;
			}
			// A listed chat still matches every filter but its status, and keeps
			// its cached unread state.
			const admission: ChatListAdmission =
				cachedIndex === -1
					? chatListAdmissionOf(membership, chat, options)
					: membership.params === undefined ||
							statusFilterAdmits(membership.params.statuses, chat.status)
						? "admits"
						: "rejects";
			if (admission === "unknown") {
				void queryClient.invalidateQueries({ queryKey, exact: true });
				return;
			}
			if (admission === "rejects") {
				return;
			}
			if (cachedIndex === -1) {
				// Watch payloads omit children. Share one detail request across lists
				// rather than inserting a partial root or refetching every page.
				try {
					rootRequest ??= API.experimental.getChat(chat.id);
					listedChat = await rootRequest;
				} catch {
					void queryClient.invalidateQueries({ queryKey, exact: true });
					return;
				}
				// Do not overwrite a concurrent list change or insert a chat whose
				// membership changed while the request was in flight.
				if (
					queryClient.getQueryData(queryKey) !== data ||
					listedChat.updated_at !== chat.updated_at ||
					listedChat.archived !== chat.archived ||
					listedChat.project_id !== chat.project_id ||
					listedChat.pin_order !== chat.pin_order ||
					listedChat.status !== chat.status
				) {
					void queryClient.invalidateQueries({ queryKey, exact: true });
					return;
				}
			}
			const topIndex = data.pages[0].findIndex((c) => !isOwnPinned(c));
			const insertAt = topIndex === -1 ? data.pages[0].length : topIndex;
			if (cachedIndex === insertAt) {
				return;
			}
			const nextRows = rows.filter((c) => c.id !== chat.id);
			nextRows.splice(insertAt, 0, listedChat);
			let start = 0;
			const pages = data.pages.map((page, i) => {
				const end =
					i === data.pages.length - 1 ? nextRows.length : start + page.length;
				const nextPage = nextRows.slice(start, end);
				start = end;
				return nextPage;
			});
			queryClient.setQueryData<InfiniteChatsCacheData>(queryKey, {
				...data,
				pages,
			});
		}),
	);
};

/**
 * A pin or move takes a folder-only chat out of its folder, so it needs a
 * copy in the sidebar list whose filters fetched it, or it vanishes until the
 * lists refetch. Call it after the optimistic update so the copy carries it.
 */
const copyFolderChatToSidebarList = (
	queryClient: QueryClient,
	chatId: string,
) => {
	const folderQueries = queryClient.getQueriesData<InfiniteChatsCacheData>({
		queryKey: chatProjectListFamilyKey,
	});
	for (const [queryKey, data] of folderQueries) {
		// projectFolderChatsKey ends with the sidebar's list params.
		if (queryKey.length !== chatProjectListFamilyKey.length + 2) {
			continue;
		}
		const chat = data?.pages.flat().find((c) => c.id === chatId);
		if (!chat) {
			continue;
		}
		const params = queryKey[chatProjectListFamilyKey.length + 1];
		queryClient.setQueryData<InfiniteChatsCacheData>(
			[...chatListFamilyKey, params],
			(prev) => {
				if (
					!prev?.pages ||
					prev.pages.some((page) => page.some((c) => c.id === chatId))
				) {
					return prev;
				}
				return {
					...prev,
					pages: prev.pages.map((page, i) =>
						i === 0 ? [chat, ...page] : page,
					),
				};
			},
		);
	}
};

/**
 * Reads the flat list of chats from the first matching infinite query
 * in the cache. Returns undefined when no data is cached yet.
 */
const readInfiniteChatsCache = (
	queryClient: QueryClient,
): TypesGen.Chat[] | undefined => {
	const queries = queryClient.getQueriesData<InfiniteChatsCacheData>({
		queryKey: chatListFamilyKey,
	});
	for (const [, data] of queries) {
		if (data?.pages) {
			return data.pages.flat();
		}
	}
	return undefined;
};

/**
 * Finds a root chat in any cached sidebar or project chat list. A chat shown
 * on a project page can be missing from every sidebar list, for example when
 * the sidebar filters exclude it.
 */
export const findChatInListCaches = (
	queryClient: QueryClient,
	chatId: string,
): TypesGen.Chat | undefined => {
	for (const queryKey of [chatListFamilyKey, chatProjectListFamilyKey]) {
		const queries = queryClient.getQueriesData<InfiniteChatsCacheData>({
			queryKey,
		});
		for (const [, data] of queries) {
			for (const page of data?.pages ?? []) {
				const chat = page.find((c) => c.id === chatId);
				if (chat) {
					return chat;
				}
			}
		}
	}
	return undefined;
};

/**
 * Adds a child chat to its parent's `children` array across all
 * infinite chat query caches. If the parent is not in any loaded page,
 * the child is silently dropped (it will appear when the parent loads).
 */
export const addChildToParentInCache = (
	queryClient: QueryClient,
	child: TypesGen.Chat,
	parentId: string,
) => {
	updateInfiniteChatsCache(queryClient, (chats) => {
		let changed = false;
		const next = chats.map((c) => {
			if (c.id !== parentId) return c;
			// Avoid duplicates.
			if (c.children?.some((ch) => ch.id === child.id)) return c;
			changed = true;
			return { ...c, children: [child, ...(c.children ?? [])] };
		});
		return changed ? next : chats;
	});
};

/**
 * Updates a child chat within its parent's `children` array across all
 * infinite chat query caches. Returns true if the child was found and
 * updated, false otherwise.
 */
export const updateChildInParentCache = (
	queryClient: QueryClient,
	updater: (child: TypesGen.Chat) => TypesGen.Chat,
	childId: string,
) => {
	let found = false;
	updateInfiniteChatsCache(queryClient, (chats) => {
		let changed = false;
		const next = chats.map((c) => {
			if (!c.children?.length) return c;
			let childChanged = false;
			const nextChildren = c.children.map((ch) => {
				if (ch.id !== childId) return ch;
				const updated = updater(ch);
				if (updated !== ch) {
					childChanged = true;
					found = true;
				}
				return updated;
			});
			if (!childChanged) return c;
			changed = true;
			return { ...c, children: nextChildren };
		});
		return changed ? next : chats;
	});
	return found;
};

/**
 * Removes a child chat from its parent's `children` array across all
 * infinite chat query caches. Returns true if the child was found and
 * removed, false otherwise. Used when a child is archived individually
 * (the sidebar hides children whose archive state differs from the
 * parent) and when a `deleted` pubsub event arrives for a child chat.
 */
export const removeChildFromParentInCache = (
	queryClient: QueryClient,
	childId: string,
) => {
	let found = false;
	updateInfiniteChatsCache(queryClient, (chats) => {
		let changed = false;
		const next = chats.map((c) => {
			if (!c.children?.length) return c;
			const filtered = c.children.filter((ch) => ch.id !== childId);
			if (filtered.length === c.children.length) return c;
			found = true;
			changed = true;
			return { ...c, children: filtered };
		});
		return changed ? next : chats;
	});
	return found;
};

// Inverse of chatListKey, which builds keys as [...chatListFamilyKey, params].
// The params object lives in the slot immediately after the list family
// prefix, so derive both the expected length and the params index from
// chatListFamilyKey. If chatListKey's shape changes, this must change with
// it; the "chatListKey shape" test in chats.test.ts guards that contract.
const archivedFilterForChatListKey = (
	queryKey: readonly unknown[],
): boolean | undefined => {
	if (queryKey.length !== chatListFamilyKey.length + 1) {
		return undefined;
	}
	return readArchivedParam(queryKey[chatListFamilyKey.length]);
};

// Inverse of projectFolderChatsKey, which builds keys as
// [...chatProjectListFamilyKey, projectId, params]. Project page lists, keyed
// without params, only hold unarchived chats.
const archivedFilterForProjectListKey = (
	queryKey: readonly unknown[],
): boolean => {
	if (queryKey.length !== chatProjectListFamilyKey.length + 2) {
		return false;
	}
	return (
		readArchivedParam(queryKey[chatProjectListFamilyKey.length + 1]) ?? false
	);
};

const readArchivedParam = (params: unknown): boolean | undefined => {
	if (!params || typeof params !== "object" || !("archived" in params)) {
		return undefined;
	}
	return typeof params.archived === "boolean" ? params.archived : undefined;
};

const isInfiniteChatsCacheData = (
	data: unknown,
): data is InfiniteChatsCacheData => {
	if (!data || typeof data !== "object") {
		return false;
	}
	const maybeData = data as { pages?: unknown; pageParams?: unknown };
	return Array.isArray(maybeData.pages) && Array.isArray(maybeData.pageParams);
};

const patchChatArchiveState = (
	chat: TypesGen.Chat,
	archived: boolean,
): TypesGen.Chat => {
	const pinOrder = archived ? 0 : chat.pin_order;
	if (chat.archived === archived && chat.pin_order === pinOrder) {
		return chat;
	}
	return { ...chat, archived, pin_order: pinOrder };
};

/**
 * Applies an accepted archive state to loaded sidebar, search, and
 * detail caches. Removes the chat from any filtered list whose archived
 * filter conflicts with the new state, and resets pin_order to 0 when
 * archiving.
 *
 * Search rows are removed rather than patched: a cached row matched its
 * query's archived filter before the change, so after the change it
 * belongs to a different result set. Search invalidations issued by the
 * callers repopulate any result set that still matches.
 */
export const applyChatArchiveStateToCaches = (
	queryClient: QueryClient,
	chatId: string,
	archived: boolean,
) => {
	queryClient.setQueryData<TypesGen.Chat | undefined>(
		chatEntityKey(chatId),
		(chat) => (chat ? patchChatArchiveState(chat, archived) : chat),
	);

	if (archived) {
		removeChildFromParentInCache(queryClient, chatId);
	} else {
		updateChildInParentCache(
			queryClient,
			(child) => patchChatArchiveState(child, archived),
			chatId,
		);
	}

	const queries = [
		...queryClient
			.getQueriesData<InfiniteChatsCacheData>({ queryKey: chatListFamilyKey })
			.map(
				([queryKey, data]) =>
					[queryKey, data, archivedFilterForChatListKey(queryKey)] as const,
			),
		...queryClient
			.getQueriesData<InfiniteChatsCacheData>({
				queryKey: chatProjectListFamilyKey,
			})
			.map(
				([queryKey, data]) =>
					[queryKey, data, archivedFilterForProjectListKey(queryKey)] as const,
			),
	];

	for (const [queryKey, data, archivedFilter] of queries) {
		if (!isInfiniteChatsCacheData(data)) {
			continue;
		}
		queryClient.setQueryData<InfiniteChatsCacheData>(queryKey, (prev) => {
			if (!isInfiniteChatsCacheData(prev)) {
				return prev;
			}

			let changed = false;
			const pages = prev.pages.map((page) => {
				let pageChanged = false;
				const nextPage: TypesGen.Chat[] = [];
				for (const chat of page) {
					if (chat.id !== chatId) {
						nextPage.push(chat);
						continue;
					}

					if (archivedFilter !== undefined && archivedFilter !== archived) {
						pageChanged = true;
						continue;
					}

					const updatedChat = patchChatArchiveState(chat, archived);
					if (updatedChat !== chat) {
						pageChanged = true;
					}
					nextPage.push(updatedChat);
				}
				if (pageChanged) {
					changed = true;
					return nextPage;
				}
				return page;
			});

			return changed ? { ...prev, pages } : prev;
		});
	}

	const searchQueries = queryClient.getQueriesData<TypesGen.Chat[]>({
		queryKey: chatSearchFamilyKey,
	});
	for (const [queryKey] of searchQueries) {
		queryClient.setQueryData<TypesGen.Chat[]>(queryKey, (prev) => {
			if (!prev) {
				return prev;
			}
			const next = prev.filter((row) => row.id !== chatId);
			return next.length === prev.length ? prev : next;
		});
	}
};

/**
 * Watch-event effect for the `deleted` kind, which the server publishes
 * once per family member when a chat family is archived. Archive is a
 * patch, never an eviction: the entity and its sub-resources stay
 * cached so an open route flips to the archived read-only state without
 * a loading flash or a zombie render.
 */
export const applyWatchedChatArchived = (
	queryClient: QueryClient,
	chat: TypesGen.Chat,
) => {
	void cancelChatListRefetches(queryClient);
	if (queryClient.getQueryData(chatEntityKey(chat.id)) === undefined) {
		void resetUnloadedChatEntity(queryClient, chat.id);
	} else {
		void cancelLoadedChatEntityRefetch(queryClient, chat.id);
	}
	applyChatArchiveStateToCaches(queryClient, chat.id, true);
	removeChatFromChatsByWorkspace(queryClient, chat.id);
	void invalidateChatListQueries(queryClient);
	void invalidateChatsByWorkspace(queryClient);
	void invalidateChatSearches(queryClient);
};

/**
 * Watch-event effect for a root `created` event, which the server
 * publishes both for new chats and for unarchive transitions (one event
 * per family member). A cached entity marked archived identifies the
 * unarchive case; a truly new chat only needs the family invalidations
 * and never gets a speculative entity entry. The caller remains
 * responsible for list prepend and child insertion.
 */
export const applyWatchedChatCreatedOrUnarchived = (
	queryClient: QueryClient,
	chat: TypesGen.Chat,
) => {
	const cachedChat = queryClient.getQueryData<TypesGen.Chat>(
		chatEntityKey(chat.id),
	);
	if (cachedChat === undefined) {
		void resetUnloadedChatEntity(queryClient, chat.id);
	} else if (cachedChat.archived) {
		applyChatArchiveStateToCaches(queryClient, chat.id, false);
	}
	void invalidateChatListQueries(queryClient);
	void invalidateChatsByWorkspace(queryClient);
	void invalidateChatSearches(queryClient);
};

const parseUpdatedAtInstant = (updatedAt: string) => {
	const match = updatedAt.match(/^(.*?)(?:\.(\d+))?(Z|[+-]\d\d:\d\d)$/);
	if (!match) {
		const epochMs = Date.parse(updatedAt);
		return Number.isNaN(epochMs) ? undefined : { epochMs, fractionalNanos: 0 };
	}

	const [, timestampWithoutFraction, fractionalSeconds = "", timezone] = match;
	const epochMs = Date.parse(`${timestampWithoutFraction}${timezone}`);
	if (Number.isNaN(epochMs)) {
		return undefined;
	}
	return {
		epochMs,
		fractionalNanos: Number(fractionalSeconds.slice(0, 9).padEnd(9, "0")),
	};
};

const compareUpdatedAtInstants = (a: string, b: string): number => {
	const parsedA = parseUpdatedAtInstant(a);
	const parsedB = parseUpdatedAtInstant(b);
	if (!parsedA || !parsedB) {
		return a.localeCompare(b);
	}
	if (parsedA.epochMs !== parsedB.epochMs) {
		return parsedA.epochMs - parsedB.epochMs;
	}
	return parsedA.fractionalNanos - parsedB.fractionalNanos;
};

type MergeWatchedChatOptions = {
	readonly eventKind: TypesGen.ChatWatchEventKind;
	readonly activeChatId?: string;
	readonly changedDiffStatus?: TypesGen.ChangedDiffStatus;
};

// Do not compare refreshed_at and stale_at: they change on every
// poll. If they were compared, the cache would update every time.
const diffStatusEqual = (
	a: TypesGen.ChatDiffStatus | undefined,
	b: TypesGen.ChatDiffStatus | undefined,
): boolean => {
	if (a === b) {
		return true;
	}
	if (!a || !b) {
		return false;
	}
	return (
		a.remote_origin === b.remote_origin &&
		a.git_branch === b.git_branch &&
		a.url === b.url &&
		a.pull_request_state === b.pull_request_state &&
		a.pull_request_title === b.pull_request_title &&
		a.pull_request_draft === b.pull_request_draft &&
		a.changes_requested === b.changes_requested &&
		a.additions === b.additions &&
		a.deletions === b.deletions &&
		a.changed_files === b.changed_files &&
		a.base_branch === b.base_branch &&
		a.head_branch === b.head_branch &&
		a.pr_number === b.pr_number &&
		a.approved === b.approved &&
		a.commits === b.commits &&
		a.reviewer_count === b.reviewer_count &&
		a.author_login === b.author_login &&
		a.author_avatar_url === b.author_avatar_url
	);
};

const diffStatusRefKey = (
	status: TypesGen.ChatDiffStatus | TypesGen.DiffStatusRef,
): string => `${status.remote_origin ?? ""}\u0000${status.git_branch ?? ""}`;

// The server sends a status without ref fields when the ref has no
// row anymore. It carries only chat_id, with no URL or PR data.
const isDiffStatusTombstone = (status: TypesGen.ChatDiffStatus): boolean =>
	!status.remote_origin &&
	!status.git_branch &&
	!status.url &&
	!status.pr_number &&
	!status.pull_request_state &&
	!status.pull_request_title;

const diffStatusesEqual = (
	cached: readonly TypesGen.ChatDiffStatus[] | undefined,
	incoming: readonly TypesGen.ChatDiffStatus[] | undefined,
): boolean => {
	if (cached === incoming) {
		return true;
	}
	if (!cached || !incoming || cached.length !== incoming.length) {
		return false;
	}
	return cached.every((status, index) =>
		diffStatusEqual(status, incoming[index]),
	);
};

const mergeDiffStatuses = (
	cached: readonly TypesGen.ChatDiffStatus[] = [],
	incoming: readonly TypesGen.ChatDiffStatus[],
	primary?: TypesGen.ChatDiffStatus,
	removedRef?: TypesGen.DiffStatusRef,
): TypesGen.ChatDiffStatus[] | undefined => {
	const merged = new Map(
		cached.map((status) => [diffStatusRefKey(status), status]),
	);

	for (const status of incoming) {
		merged.set(diffStatusRefKey(status), status);
	}

	// The embedded primary can be older than cached rows by
	// delivery delay; only adopt it when the merge missed its row.
	const primaryKey = primary ? diffStatusRefKey(primary) : undefined;
	if (primary && primaryKey && !merged.has(primaryKey)) {
		merged.set(primaryKey, primary);
	}

	// The delete runs after the adoption so a removed primary
	// cannot come back through the embedded snapshot.
	if (removedRef) {
		merged.delete(diffStatusRefKey(removedRef));
	}
	const statuses = [...merged.values()];
	return statuses.length > 0 ? statuses : undefined;
};

/**
 * Statuses in which a turn is in progress and can still add assistant
 * messages.
 */
const TURN_IN_PROGRESS_STATUSES: ReadonlySet<TypesGen.ChatStatus> = new Set([
	"running",
	"interrupting",
]);

/**
 * Reports whether a status change ends a turn. The server counts a chat as
 * unread only once an assistant message lands past the read cursor, so
 * other changes, such as paused to waiting after the last queued message is
 * deleted, leave the cached unread state as it was. A turn that ends without
 * assistant output still reads as unread until the list refetches.
 */
const endsTurn = (
	from: TypesGen.ChatStatus,
	to: TypesGen.ChatStatus,
): boolean =>
	TURN_IN_PROGRESS_STATUSES.has(from) && !TURN_IN_PROGRESS_STATUSES.has(to);

/**
 * Merges event-scoped chat fields into a cached summary. Row fields,
 * including the model config, are ordered by updated_at. Title fields come
 * only from title_change events and are ordered by title_updated_at.
 */
export const mergeWatchedChatSummary = (
	cachedChat: TypesGen.Chat,
	watchedChat: TypesGen.Chat,
	{ eventKind, activeChatId, changedDiffStatus }: MergeWatchedChatOptions,
): TypesGen.Chat => {
	const isTitleEvent = eventKind === "title_change";
	const isStatusEvent = eventKind === "status_change";
	const isSummaryEvent = eventKind === "summary_change";
	const isChatSummaryEvent = eventKind === "chat_summary_change";
	const isDiffStatusEvent = eventKind === "diff_status_change";
	const isContextDirtyEvent = eventKind === "context_dirty";
	const isProjectEvent = eventKind === "project_change";
	const updatedAtComparison = compareUpdatedAtInstants(
		cachedChat.updated_at,
		watchedChat.updated_at,
	);
	const isFreshEnough = updatedAtComparison <= 0;
	// A title event's row can be newer than a status_change that has not
	// arrived yet, so a title event changes only the title fields, ordered
	// by title_updated_at because title writes do not change updated_at.
	const adoptsRowFields = !isTitleEvent && isFreshEnough;
	const nextStatus =
		adoptsRowFields && isStatusEvent ? watchedChat.status : cachedChat.status;
	// Servers from before title_updated_at existed omit it; apply their
	// title events unordered.
	const hasNewerTitle =
		isTitleEvent &&
		(!cachedChat.title_updated_at ||
			!watchedChat.title_updated_at ||
			compareUpdatedAtInstants(
				cachedChat.title_updated_at,
				watchedChat.title_updated_at,
			) < 0);
	const nextTitleFields = hasNewerTitle
		? {
				title: watchedChat.title,
				title_source: watchedChat.title_source,
				title_updated_at: watchedChat.title_updated_at,
			}
		: undefined;

	// A diff_status_change carries one changed ref. A tombstone
	// names the removed ref; any other status is the changed row.
	const changedStatus = changedDiffStatus?.status ?? undefined;
	const changedIsTombstone =
		changedStatus !== undefined && isDiffStatusTombstone(changedStatus);

	let incomingRows: readonly TypesGen.ChatDiffStatus[] = [];
	let removedRef: TypesGen.DiffStatusRef | undefined;
	if (changedIsTombstone) {
		removedRef = changedDiffStatus?.ref;
	} else if (changedStatus !== undefined) {
		incomingRows = [changedStatus];
	}

	const nextDiffStatuses = isDiffStatusEvent
		? mergeDiffStatuses(
				cachedChat.diff_statuses,
				incomingRows,
				watchedChat.diff_status,
				removedRef,
			)
		: cachedChat.diff_statuses;

	// The merged row for the primary ref can be fresher than the
	// embedded primary. A removed primary ref leaves no primary.
	const primaryKey = watchedChat.diff_status
		? diffStatusRefKey(watchedChat.diff_status)
		: undefined;
	const nextDiffStatus = isDiffStatusEvent
		? nextDiffStatuses?.find(
				(status) => diffStatusRefKey(status) === primaryKey,
			)
		: cachedChat.diff_status;
	// Context drift is tracked outside chats.updated_at (it is driven by
	// agent context pushes), so apply context_dirty payloads regardless of
	// the summary timestamp. Merge rather than replace so the pinned
	// resources a single-chat GET populated are preserved while the dirty
	// flags update; the open chat refetches the full detail.
	const nextContext =
		isContextDirtyEvent && watchedChat.context
			? { ...cachedChat.context, ...watchedChat.context }
			: cachedChat.context;
	const nextQueuedForCapacity =
		isStatusEvent && nextStatus !== "running"
			? false
			: (cachedChat.queued_for_capacity ?? false);
	const nextWorkspaceId = adoptsRowFields
		? (watchedChat.workspace_id ?? cachedChat.workspace_id)
		: cachedChat.workspace_id;
	// Single-chat reads repair agent/build bindings response-only, so watch
	// events can replay stale DB pairs. Adopting build_id with a mismatched
	// agent would split the repaired pair because merge never adopts agent_id.
	const nextBuildId =
		adoptsRowFields && watchedChat.agent_id === cachedChat.agent_id
			? (watchedChat.build_id ?? cachedChat.build_id)
			: cachedChat.build_id;
	// Every event's row includes the model config, so it is ordered like the
	// other row fields instead of being scoped to one event kind.
	const nextLastModelConfigId = adoptsRowFields
		? watchedChat.last_model_config_id
		: cachedChat.last_model_config_id;
	// The summary writes (UpdateChatLastTurnSummary, UpdateChatSummary) never
	// bump chats.updated_at, and both events publish pre-write chat snapshots,
	// so updated_at cannot order summary_change against chat_summary_change and
	// isFreshEnough cannot guard these fields. Scope each field to its own
	// event, else one event's stale snapshot clobbers the other field's value.
	const nextLastTurnSummary = isSummaryEvent
		? watchedChat.last_turn_summary
		: cachedChat.last_turn_summary;
	const nextSummary = isChatSummaryEvent
		? watchedChat.summary
		: cachedChat.summary;
	const nextHasUnread =
		adoptsRowFields &&
		isStatusEvent &&
		watchedChat.id !== activeChatId &&
		endsTurn(cachedChat.status, watchedChat.status)
			? true
			: cachedChat.has_unread;
	const nextUpdatedAt = adoptsRowFields
		? watchedChat.updated_at
		: cachedChat.updated_at;
	// A move does not change updated_at, so only its own event can order it.
	const nextProjectId = isProjectEvent
		? watchedChat.project_id
		: cachedChat.project_id;

	// Keep updated_at in the no-op guard. This gives up the old streaming
	// rerender shortcut so later stale events cannot pass isFreshEnough
	// against a timestamp that should already have been superseded.
	if (
		!hasNewerTitle &&
		nextStatus === cachedChat.status &&
		diffStatusesEqual(nextDiffStatuses, cachedChat.diff_statuses) &&
		diffStatusEqual(nextDiffStatus, cachedChat.diff_status) &&
		nextWorkspaceId === cachedChat.workspace_id &&
		nextBuildId === cachedChat.build_id &&
		nextLastModelConfigId === cachedChat.last_model_config_id &&
		nextLastTurnSummary === cachedChat.last_turn_summary &&
		nextSummary === cachedChat.summary &&
		nextHasUnread === cachedChat.has_unread &&
		nextUpdatedAt === cachedChat.updated_at &&
		nextContext === cachedChat.context &&
		nextProjectId === cachedChat.project_id &&
		nextQueuedForCapacity === (cachedChat.queued_for_capacity ?? false)
	) {
		return cachedChat;
	}

	return {
		...cachedChat,
		...nextTitleFields,
		status: nextStatus,
		diff_statuses: nextDiffStatuses,
		diff_status: nextDiffStatus,
		workspace_id: nextWorkspaceId,
		build_id: nextBuildId,
		last_model_config_id: nextLastModelConfigId,
		last_turn_summary: nextLastTurnSummary,
		summary: nextSummary,
		has_unread: nextHasUnread,
		updated_at: nextUpdatedAt,
		context: nextContext,
		project_id: nextProjectId,
		queued_for_capacity: nextQueuedForCapacity,
	};
};

/**
 * Applies the same event-scoped merge and stale guard across the list,
 * parent-child, and per-chat caches, covering all three cache layers.
 */
export const mergeWatchedChatIntoCaches = (
	queryClient: QueryClient,
	watchedChat: TypesGen.Chat,
	options: MergeWatchedChatOptions,
) => {
	const mergeCachedChat = (cachedChat: TypesGen.Chat) =>
		mergeWatchedChatSummary(cachedChat, watchedChat, options);

	updateInfiniteChatsCache(queryClient, (chats) => {
		let didUpdate = false;
		const nextChats = chats.map((chat) => {
			if (chat.id !== watchedChat.id) {
				return chat;
			}
			const mergedChat = mergeCachedChat(chat);
			if (mergedChat !== chat) {
				didUpdate = true;
			}
			return mergedChat;
		});
		return didUpdate ? nextChats : chats;
	});

	updateChildInParentCache(queryClient, mergeCachedChat, watchedChat.id);
	queryClient.setQueryData<TypesGen.Chat | undefined>(
		chatEntityKey(watchedChat.id),
		(cachedChat) => {
			if (!cachedChat) {
				return cachedChat;
			}
			return mergeCachedChat(cachedChat);
		},
	);
};

const getNextOptimisticPinOrder = (queryClient: QueryClient): number => {
	let maxPinOrder = 0;
	const queries = queryClient.getQueriesData<
		TypesGen.Chat[] | { pages: TypesGen.Chat[][]; pageParams: unknown[] }
	>({
		queryKey: chatListFamilyKey,
	});

	for (const [, data] of queries) {
		if (!data) {
			continue;
		}

		if (Array.isArray(data)) {
			for (const chat of data) {
				maxPinOrder = Math.max(maxPinOrder, chat.pin_order);
			}
			continue;
		}

		for (const page of data.pages) {
			for (const chat of page) {
				maxPinOrder = Math.max(maxPinOrder, chat.pin_order);
			}
		}
	}

	return maxPinOrder + 1;
};

/**
 * Predicate that matches chat-list queries performing a regular
 * refetch (window-focus, invalidation, mount) but not a
 * fetchNextPage or fetchPreviousPage. During pagination fetches
 * react-query sets fetchMeta.fetchMore.direction to "forward"
 * or "backward"; regular refetches leave fetchMeta null.
 *
 * Also excludes queries that have never loaded data. Cancelling
 * a first-ever fetch with revert:true leaves the query stuck in
 * { status: 'pending', fetchStatus: 'idle', data: undefined }
 * with no automatic recovery, so the sidebar shows skeletons
 * forever until the user refocuses the window.
 */
const isChatListRefetch = (query: {
	queryKey: readonly unknown[];
	state: { data: unknown; fetchMeta: unknown };
}): boolean => {
	// Never cancel the initial load. Reverting a first-ever
	// fetch produces a stuck pending/idle state that react-query
	// does not automatically recover from.
	if (query.state.data === undefined) return false;
	const meta = query.state.fetchMeta as {
		fetchMore?: { direction?: string };
	} | null;
	if (meta?.fetchMore?.direction) return false;
	return true;
};

export const invalidateChatEntity = (
	queryClient: QueryClient,
	chatId: string,
) =>
	queryClient.invalidateQueries({
		queryKey: chatEntityKey(chatId),
		exact: true,
	});

export const invalidateChatListQueries = (queryClient: QueryClient) =>
	Promise.all([
		queryClient.invalidateQueries({ queryKey: chatListFamilyKey }),
		queryClient.invalidateQueries({ queryKey: chatProjectListFamilyKey }),
	]);

const hasStatusOrReadFilter = (params: unknown): boolean => {
	if (!params || typeof params !== "object") {
		return false;
	}
	if (
		"status" in params &&
		typeof params.status === "string" &&
		params.status !== "all"
	) {
		return true;
	}
	if (!("statuses" in params) || !Array.isArray(params.statuses)) {
		return false;
	}
	const statuses = canonicalizeChatListStatuses(params.statuses);
	return (
		statuses.length > 0 && statuses.length < CHAT_STATUS_FILTER_ORDER.length
	);
};

/**
 * Marks stale every cached chat list whose status or read filter can gain or
 * lose a chat when its status changes. The watch merge writes the new status
 * into these lists without rechecking their filters, so a list cached under
 * an earlier sidebar filter would otherwise show the chat until it refetches.
 * Keys follow chatListKey and projectFolderChatsKey; project page lists have
 * no filters.
 */
export const invalidateStatusFilteredChatLists = (queryClient: QueryClient) =>
	Promise.all(
		[
			{ queryKey: chatListFamilyKey, paramsIndex: chatListFamilyKey.length },
			{
				queryKey: chatProjectListFamilyKey,
				paramsIndex: chatProjectListFamilyKey.length + 1,
			},
		].map(({ queryKey, paramsIndex }) =>
			queryClient.invalidateQueries({
				queryKey,
				predicate: (query) =>
					query.queryKey.length === paramsIndex + 1 &&
					hasStatusOrReadFilter(query.queryKey[paramsIndex]),
			}),
		),
	);

// Event kinds that can change which chat is newest for a workspace.
const BY_WORKSPACE_AFFECTING_EVENT_KINDS = new Set<TypesGen.ChatWatchEventKind>(
	["status_change", "action_required"],
);

export const shouldInvalidateChatsByWorkspace = (
	eventKind: TypesGen.ChatWatchEventKind,
): boolean => BY_WORKSPACE_AFFECTING_EVENT_KINDS.has(eventKind);

export const invalidateChatsByWorkspace = (queryClient: QueryClient) =>
	queryClient.invalidateQueries({
		queryKey: chatsByWorkspaceFamilyKey,
	});

// Watch events that change fields rendered in search results (title,
// status, diff status, action-required badge). Summary events are
// deliberately excluded: stale last_turn_summary subtitles are accepted
// until reconciliation lands.
const SEARCH_AFFECTING_EVENT_KINDS = new Set<TypesGen.ChatWatchEventKind>([
	"title_change",
	"status_change",
	"diff_status_change",
	"action_required",
]);

export const shouldInvalidateChatSearches = (
	eventKind: TypesGen.ChatWatchEventKind,
): boolean => SEARCH_AFFECTING_EVENT_KINDS.has(eventKind);

export const invalidateChatSearches = (queryClient: QueryClient) =>
	queryClient.invalidateQueries({
		queryKey: chatSearchFamilyKey,
	});

export const invalidateChatDebugRuns = (
	queryClient: QueryClient,
	chatId: string,
) =>
	queryClient.invalidateQueries({
		queryKey: chatDebugRunsKey(chatId),
	});

// Every per-ref diff-contents key starts with this prefix, so
// invalidating it drops every ref's cached diff at once.
const chatDiffContentsFamilyKey = (chatId: string) =>
	[...chatEntityKey(chatId), "diff-contents"] as const;

export const invalidateChatDiffContents = (
	queryClient: QueryClient,
	chatId: string,
) =>
	queryClient.invalidateQueries({
		queryKey: chatDiffContentsFamilyKey(chatId),
	});

export const invalidateChatPrompts = (
	queryClient: QueryClient,
	chatId: string,
) =>
	queryClient.invalidateQueries({
		queryKey: chatPromptsKey(chatId),
		exact: true,
	});

export const invalidateChatACL = (queryClient: QueryClient, chatId: string) =>
	queryClient.invalidateQueries({
		queryKey: chatACLKey(chatId),
		exact: true,
	});

export const invalidateChatCostTree = (
	queryClient: QueryClient,
	rootChatId: string,
) =>
	queryClient.invalidateQueries({
		queryKey: chatCostTreeKey(rootChatId),
		exact: true,
	});

export const cancelChatListQueries = (queryClient: QueryClient) =>
	Promise.all(
		[chatListFamilyKey, chatProjectListFamilyKey].map((queryKey) =>
			queryClient.cancelQueries({ queryKey }),
		),
	);

/**
 * Cancel background chat-list refetches, leaving pagination fetches alone.
 * Call before applying WebSocket-driven cache updates, or a concurrent
 * refetch may overwrite them with stale data.
 */
export const cancelChatListRefetches = (queryClient: QueryClient) =>
	Promise.all(
		[chatListFamilyKey, chatProjectListFamilyKey].map((queryKey) =>
			queryClient.cancelQueries({ queryKey, predicate: isChatListRefetch }),
		),
	);

export const cancelChatEntity = (queryClient: QueryClient, chatId: string) =>
	queryClient.cancelQueries({
		queryKey: chatEntityKey(chatId),
		exact: true,
	});

// Cancelling a first-time fetch leaves the query pending with no retry,
// which the page shows as "Chat not found".
export const cancelLoadedChatEntityRefetch = (
	queryClient: QueryClient,
	chatId: string,
) => {
	if (queryClient.getQueryData(chatEntityKey(chatId)) === undefined) {
		return;
	}
	return queryClient.cancelQueries({
		queryKey: chatEntityKey(chatId),
		exact: true,
	});
};

/**
 * Restarts an active first-time fetch after a durable watch transition.
 * Invalidation reuses the stale initial promise when no data is loaded.
 */
export const resetUnloadedChatEntity = (
	queryClient: QueryClient,
	chatId: string,
) => {
	if (queryClient.getQueryData(chatEntityKey(chatId)) !== undefined) {
		return;
	}
	return queryClient.resetQueries({
		queryKey: chatEntityKey(chatId),
		exact: true,
	});
};

/** As resetUnloadedChatEntity, for every chat list that has not loaded. */
export const resetUnloadedChatLists = (queryClient: QueryClient) =>
	Promise.all(
		[chatListFamilyKey, chatProjectListFamilyKey].map((queryKey) =>
			queryClient.resetQueries({
				queryKey,
				predicate: (query) => query.state.data === undefined,
			}),
		),
	);

export const removeChatEntity = (queryClient: QueryClient, chatId: string) =>
	queryClient.removeQueries({
		queryKey: chatEntityKey(chatId),
		exact: true,
	});

export const removeChatFromChatsByWorkspace = (
	queryClient: QueryClient,
	chatId: string,
) =>
	queryClient.setQueriesData<Record<string, string>>(
		{ queryKey: chatsByWorkspaceFamilyKey },
		(prev) => {
			if (!prev) {
				return prev;
			}
			const next = Object.fromEntries(
				Object.entries(prev).filter(([, id]) => id !== chatId),
			);
			return Object.keys(next).length === Object.keys(prev).length
				? prev
				: next;
		},
	);

export const patchChatEntity = (
	queryClient: QueryClient,
	chatId: string,
	updater: (chat: TypesGen.Chat | undefined) => TypesGen.Chat | undefined,
) =>
	queryClient.setQueryData<TypesGen.Chat | undefined>(
		chatEntityKey(chatId),
		updater,
	);

const DEFAULT_CHAT_PAGE_LIMIT = 50;
export const CHAT_SEARCH_LIMIT = 50;

type UpdateChatWorkspaceVariables = {
	chatId: string;
	workspaceId: string | null;
};

type MoveChatToProjectVariables = {
	readonly chatId: string;
	readonly projectId: string | null;
};

type UpdateChatPlanModeVariables = {
	chatId: string;
	planMode?: TypesGen.ChatPlanMode;
};

const CLEAR_PLAN_MODE_WIRE_VALUE = "" satisfies ChatPlanModeOrClear;

const toChatPlanModePayload = (
	planMode: TypesGen.ChatPlanMode | undefined,
): ChatPlanModeOrClear => {
	// The API expects an empty string on the wire to clear plan mode.
	return planMode ?? CLEAR_PLAN_MODE_WIRE_VALUE;
};

export const planModeFieldsForCreateMessage = (
	clearPlanMode: boolean,
): { readonly plan_mode?: ChatPlanModeOrClear } =>
	clearPlanMode ? { plan_mode: toChatPlanModePayload(undefined) } : {};

export const CHAT_SOURCE_ORDER = [
	...ChatListSources,
] as const satisfies readonly TypesGen.ChatListSource[];

const chatSourceSet = new Set<TypesGen.ChatListSource>(CHAT_SOURCE_ORDER);

const canonicalizeChatSources = (
	sources: Iterable<unknown>,
): readonly TypesGen.ChatListSource[] => {
	const selected = new Set<TypesGen.ChatListSource>();
	for (const source of sources) {
		if (
			typeof source === "string" &&
			chatSourceSet.has(source as TypesGen.ChatListSource)
		) {
			selected.add(source as TypesGen.ChatListSource);
		}
	}
	return CHAT_SOURCE_ORDER.filter((source) => selected.has(source));
};

export const toChatListParams = (input?: ChatListInput): ChatListParams => ({
	archived: input?.archived ?? false,
	prStatuses: canonicalizeChatListPRStatuses(input?.prStatuses ?? []),
	status: input?.chatStatus ?? "all",
	statuses: canonicalizeChatListStatuses(input?.statuses ?? []),
	sources: canonicalizeChatSources(input?.sources ?? []),
	excludeOwnProjectChats: input?.excludeOwnProjectChats ?? false,
});

// Sidebar-emitted query shapes must match TestSearchChatsFrontendEmitted in
// coderd/searchquery/search_test.go.
export const getChatListQueryString = (
	params: ChatListParams,
): string | undefined => {
	const qParts: string[] = [];
	qParts.push(`archived:${params.archived}`);
	if (params.prStatuses.length) {
		qParts.push(`pr_status:${params.prStatuses.join(",")}`);
	}
	if (params.status !== "all") {
		qParts.push(`has_unread:${params.status === "unread"}`);
	}
	if (
		params.statuses.length > 0 &&
		params.statuses.length < CHAT_STATUS_FILTER_ORDER.length
	) {
		const statuses = params.statuses.flatMap((status) =>
			status === "running" ? (["running", "interrupting"] as const) : [status],
		);
		qParts.push(`status:${statuses.join(",")}`);
	}
	if (params.sources.length) {
		qParts.push(`source:${params.sources.join(",")}`);
	}
	return qParts.length > 0 ? qParts.join(" ") : undefined;
};

/**
 * Starts the next page after every loaded row rather than at a multiple of
 * the page size. Watch events can add a row to the loaded pages, as when a
 * chat from an unloaded page starts a turn, and a fixed offset would fetch
 * that row again.
 */
const nextChatPageOffset =
	(limit: number) =>
	(lastPage: TypesGen.Chat[], pages: TypesGen.Chat[][]): number | undefined =>
		lastPage.length < limit
			? undefined
			: pages.reduce((count, page) => count + page.length, 0);

export const chatListKey = (params: ChatListParams) =>
	[...chatListFamilyKey, params] as const;

const sidebarChatListOptions = <TQueryKey extends QueryKey>(
	queryKey: TQueryKey,
	params: ChatListParams,
	projectId?: string,
) => {
	const limit = DEFAULT_CHAT_PAGE_LIMIT;
	const q = getChatListQueryString(params);

	return infiniteQueryOptions({
		queryKey,
		getNextPageParam: nextChatPageOffset(limit),
		initialPageParam: 0,
		queryFn: ({ pageParam, signal }) =>
			API.experimental.getChats(
				{
					limit,
					offset: pageParam,
					q,
					project_id: projectId,
					// Sending the flag would drop the user's own chats from their
					// folder. Folder keys still carry it because
					// copyFolderChatToSidebarList reuses their params as the sidebar
					// list's key.
					exclude_own_project_chats:
						(params.excludeOwnProjectChats && !projectId) || undefined,
				},
				signal,
			),
		// Keep optimistic read-state changes in cache so rollback preserves
		// ordering and cannot resurrect rows removed by a newer response.
		select: (data: InfiniteChatsCacheData): InfiniteChatsCacheData =>
			params.status === "all"
				? data
				: {
						...data,
						pages: data.pages.map((page) =>
							page.filter(
								(chat) => chat.has_unread === (params.status === "unread"),
							),
						),
					},
		refetchOnWindowFocus: true,
		retry: 3,
	});
};

export const infiniteChats = (input?: ChatListInput) => {
	const params = toChatListParams(input);
	return sidebarChatListOptions(chatListKey(params), params);
};

export const projectChatsKey = (projectId: string) =>
	[...chatProjectListFamilyKey, projectId] as const;

/** Whatever refreshes a project's page refreshes its sidebar folder too. */
export const projectFolderChatsKey = (
	projectId: string,
	params: ChatListParams,
) => [...projectChatsKey(projectId), params] as const;

// Watch events keep folder lists current, so a list fetched this recently,
// for example ahead of the folder opening, is used as is.
const PROJECT_FOLDER_STALE_TIME_MS = 30_000;

/** Applies the sidebar's filters, so a folder lists what the sidebar would. */
export const infiniteProjectFolderChats = (
	projectId: string,
	input: ChatListInput,
) => {
	const params = toChatListParams(input);
	return {
		...sidebarChatListOptions(
			projectFolderChatsKey(projectId, params),
			params,
			projectId,
		),
		staleTime: PROJECT_FOLDER_STALE_TIME_MS,
	};
};

/** Unarchived chats in one project, newest first. */
export const projectChats = (projectId: string) => {
	const limit = DEFAULT_CHAT_PAGE_LIMIT;

	return infiniteQueryOptions({
		queryKey: projectChatsKey(projectId),
		getNextPageParam: nextChatPageOffset(limit),
		initialPageParam: 0,
		queryFn: ({ pageParam, signal }) =>
			API.experimental.getChats(
				{
					limit,
					offset: pageParam,
					q: "archived:false",
					project_id: projectId,
				},
				signal,
			),
		refetchOnWindowFocus: true,
	});
};

const chatSearchKey = (params: ChatSearchParams) =>
	[...chatSearchFamilyKey, params] as const;

export const chatSearch = (params: ChatSearchParams) =>
	queryOptions({
		queryKey: chatSearchKey(params),
		queryFn: ({ signal }) =>
			API.experimental.getChats(
				{ limit: CHAT_SEARCH_LIMIT, q: params.q },
				signal,
			),
	});

export const chat = (chatId: string) =>
	queryOptions({
		queryKey: chatEntityKey(chatId),
		queryFn: ({ signal }) => API.experimental.getChat(chatId, signal),
	});

/**
 * Reads a chat that another view already loaded, such as the chat page's
 * active chat. Disabled, so nothing built from these options fetches it.
 */
export const cachedChat = (chatId: string | undefined) =>
	queryOptions({ ...chat(chatId ?? ""), enabled: false });

export const getOpenChatPollInterval = (
	data: TypesGen.Chat | undefined,
): number | false =>
	data?.status === "running" && !data.archived ? 5_000 : false;

export const openChat = (chatId: string) =>
	queryOptions({
		...chat(chatId),
		refetchInterval: ({ state }) => getOpenChatPollInterval(state.data),
		refetchIntervalInBackground: false,
	});

export const chatACLKey = (chatId: string) =>
	[...chatEntityKey(chatId), "acl"] as const;

export const chatACL = (chatId: string) => ({
	queryKey: chatACLKey(chatId),
	queryFn: () => API.experimental.getChatACL(chatId),
});

const MESSAGES_PAGE_SIZE = 50;
const MAX_MESSAGES_PER_REQUEST = 200;
// Past the cap, a history page can end mid-turn; the next page continues
// that turn.
const MAX_MESSAGES_PER_PAGE = 1000;

// Extends a page back to the prompt that starts the turn containing its
// oldest message.
const fetchMessagesPage = async (
	chatId: string,
	beforeId: number | undefined,
	signal?: AbortSignal,
): Promise<TypesGen.ChatMessagesResponse> => {
	const page = await API.experimental.getChatMessages(
		chatId,
		{ before_id: beforeId, limit: MESSAGES_PAGE_SIZE },
		signal,
	);
	const turnStartId = page.turn_start_id;
	if (turnStartId === undefined) {
		return page;
	}

	const messages = [...page.messages];
	while (messages.length < MAX_MESSAGES_PER_PAGE) {
		const oldestId = messages[messages.length - 1].id;
		if (oldestId <= turnStartId) {
			break;
		}
		try {
			const older = await API.experimental.getChatMessages(
				chatId,
				{
					// after_id is exclusive, so this keeps the prompt itself.
					after_id: turnStartId - 1,
					before_id: oldestId,
					limit: Math.min(
						MAX_MESSAGES_PER_REQUEST,
						MAX_MESSAGES_PER_PAGE - messages.length,
					),
				},
				signal,
			);
			messages.push(...older.messages);
			// An empty page cannot move the cursor, whatever has_more says.
			if (!older.has_more || older.messages.length === 0) {
				break;
			}
		} catch {
			// A failed fill keeps what loaded: the page ends mid-turn and the
			// next page resumes from its oldest message.
			break;
		}
	}

	// Keep the first response's has_more; a fill's has_more covers only this
	// turn.
	return { ...page, messages };
};

/** The key of the query that holds a chat's message store. */
export const chatStoreKey = (chatId: string) => ["chatStore", chatId] as const;

/** The newest page, the only page with `snapshot_version` and the queue. */
export const fetchNewestChatMessages = (chatId: string, signal?: AbortSignal) =>
	fetchMessagesPage(chatId, undefined, signal);

/** Has no `snapshot_version` and no queue. */
export const fetchOlderChatMessages = (chatId: string, beforeId: number) =>
	fetchMessagesPage(chatId, beforeId);

// Cap requested prompts to keep the response small; well under the server-side maximum.
const PROMPT_HISTORY_LIMIT = 500;

const PROMPTS_STALE_MS = 30_000;

export const chatPromptsKey = (chatId: string) =>
	[...chatEntityKey(chatId), "prompts"] as const;

export const chatPromptsQuery = (chatId: string) => ({
	queryKey: chatPromptsKey(chatId),
	queryFn: () =>
		API.experimental.getChatPrompts(chatId, { limit: PROMPT_HISTORY_LIMIT }),
	staleTime: PROMPTS_STALE_MS,
	enabled: chatId !== "",
});

const chatAttachmentsFamilyKey = (chatId: string) =>
	[...chatEntityKey(chatId), "attachments"] as const;

export const chatAttachmentsKey = (
	chatId: string,
	beforeId: number | undefined,
) => [...chatAttachmentsFamilyKey(chatId), beforeId] as const;

/**
 * Attachments in a chat's messages before `beforeId`, newest first. A cached
 * list for a later boundary holds every entry of an earlier one, so it seeds
 * that boundary without a request.
 */
export const chatAttachments = (
	queryClient: QueryClient,
	chatId: string,
	beforeId: number | undefined,
) =>
	queryOptions({
		queryKey: chatAttachmentsKey(chatId, beforeId),
		queryFn:
			beforeId === undefined
				? skipToken
				: ({ signal }) =>
						API.experimental.getChatAttachments(
							chatId,
							{ before_id: beforeId },
							signal,
						),
		// An edit deletes the edited message and every later one, so the
		// history before a message that still exists never changes.
		staleTime: Number.POSITIVE_INFINITY,
		initialData: () => {
			if (beforeId === undefined) {
				return undefined;
			}
			const covering = queryClient
				.getQueriesData<TypesGen.ChatAttachmentsResponse>({
					queryKey: chatAttachmentsFamilyKey(chatId),
				})
				.find(([queryKey, data]) => {
					const coveredBeforeId = queryKey.at(-1);
					return (
						data !== undefined &&
						typeof coveredBeforeId === "number" &&
						coveredBeforeId > beforeId
					);
				})?.[1];
			return covering
				? {
						attachments: covering.attachments.filter(
							(attachment) => attachment.message_id < beforeId,
						),
					}
				: undefined;
		},
	});

export const chatArchiveMutationKey = (chatId: string) =>
	["chats", "archive", chatId] as const;

export const archiveChat = (queryClient: QueryClient) => ({
	mutationFn: (chatId: string) =>
		API.experimental.updateChat(chatId, { archived: true }),
	onMutate: async (chatId: string) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat = queryClient.getQueryData<TypesGen.Chat>(
			chatEntityKey(chatId),
		);
		// Project pages hide archived rows, so a failed archive restores
		// these lists instead of waiting on a refetch that may also fail.
		const previousProjectLists =
			queryClient.getQueriesData<InfiniteChatsCacheData>({
				queryKey: chatProjectListFamilyKey,
			});
		// Flip archived flag in the flat root list; strip the
		// chat from any parent's embedded children (individual
		// child archive). Reuse patchChatArchiveState so the
		// optimistic snapshot matches the confirmed onSuccess state,
		// including the pin_order reset for an archived chat.
		updateInfiniteChatsCache(queryClient, (chats) =>
			chats.map((chat) =>
				chat.id === chatId ? patchChatArchiveState(chat, true) : chat,
			),
		);
		removeChildFromParentInCache(queryClient, chatId);
		if (previousChat) {
			queryClient.setQueryData<TypesGen.Chat>(
				chatEntityKey(chatId),
				patchChatArchiveState(previousChat, true),
			);
		}
		return { previousChat, previousProjectLists };
	},
	onError: (
		_error: unknown,
		chatId: string,
		context:
			| {
					previousChat?: TypesGen.Chat;
					previousProjectLists?: ReadonlyArray<
						readonly [QueryKey, InfiniteChatsCacheData | undefined]
					>;
			  }
			| undefined,
	) => {
		// Rollback: invalidate to re-fetch the correct state.
		void invalidateChatListQueries(queryClient);
		for (const [queryKey, data] of context?.previousProjectLists ?? []) {
			queryClient.setQueryData(queryKey, data);
		}
		if (context?.previousChat) {
			patchChatEntity(queryClient, chatId, () => context.previousChat);
		}
	},
	onSuccess: (_data: unknown, chatId: string) => {
		applyChatArchiveStateToCaches(queryClient, chatId, true);
		removeChatFromChatsByWorkspace(queryClient, chatId);
	},
	onSettled: (_data: unknown, _error: unknown, chatId: string) => {
		void invalidateChatListQueries(queryClient);
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatsByWorkspace(queryClient);
		void invalidateChatSearches(queryClient);
	},
});

export const unarchiveChat = (queryClient: QueryClient) => ({
	mutationFn: (chatId: string) =>
		API.experimental.updateChat(chatId, { archived: false }),
	onMutate: async (chatId: string) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat = queryClient.getQueryData<TypesGen.Chat>(
			chatEntityKey(chatId),
		);
		// Reuse patchChatArchiveState so the optimistic snapshot
		// matches the confirmed onSuccess state.
		updateInfiniteChatsCache(queryClient, (chats) =>
			chats.map((chat) =>
				chat.id === chatId ? patchChatArchiveState(chat, false) : chat,
			),
		);
		if (previousChat) {
			queryClient.setQueryData<TypesGen.Chat>(
				chatEntityKey(chatId),
				patchChatArchiveState(previousChat, false),
			);
		}
		return { previousChat };
	},
	onError: (
		_error: unknown,
		chatId: string,
		context:
			| {
					previousChat?: TypesGen.Chat;
			  }
			| undefined,
	) => {
		// A folder can hold this chat when no entity cache does, and the
		// refetch may fail too. Only this row is restored, so updates to
		// other rows made while the request ran survive.
		updateInfiniteChatsCache(queryClient, (chats) =>
			chats.map((chat) =>
				chat.id === chatId ? patchChatArchiveState(chat, true) : chat,
			),
		);
		void invalidateChatListQueries(queryClient);
		if (context?.previousChat) {
			patchChatEntity(queryClient, chatId, () => context.previousChat);
		}
	},
	onSuccess: (_data: unknown, chatId: string) => {
		applyChatArchiveStateToCaches(queryClient, chatId, false);
	},
	onSettled: (_data: unknown, _error: unknown, chatId: string) => {
		void invalidateChatListQueries(queryClient);
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatsByWorkspace(queryClient);
		void invalidateChatSearches(queryClient);
	},
});

export class ArchiveAndDeleteError extends Error {
	readonly step: "delete" | "archive";
	declare readonly cause: unknown;

	constructor(step: "delete" | "archive", cause: unknown) {
		super(
			step === "delete" ? "workspace delete failed" : "chat archive failed",
			{ cause },
		);
		this.step = step;
	}
}

type ArchiveAndDeleteChatVariables = {
	chatId: string;
	workspaceId?: string;
};

type ArchiveAndDeleteChatResult = {
	deleteBuild: TypesGen.WorkspaceBuild | null;
};

export const archiveAndDeleteChatKey = (chatId: string) =>
	[...chatArchiveMutationKey(chatId), "delete-workspace"] as const;

// Archiving rejects active chat families before deletion. Keep the chat archived
// on delete errors: the delete build may have committed despite a failed response.
export const archiveAndDeleteChat = (queryClient: QueryClient) => ({
	mutationFn: async ({
		chatId,
		workspaceId,
	}: ArchiveAndDeleteChatVariables): Promise<ArchiveAndDeleteChatResult> => {
		try {
			await API.experimental.updateChat(chatId, { archived: true });
		} catch (error) {
			throw new ArchiveAndDeleteError("archive", error);
		}
		if (!workspaceId) {
			return { deleteBuild: null };
		}
		try {
			return { deleteBuild: await API.deleteWorkspace(workspaceId) };
		} catch (error) {
			if (isWorkspaceNotFound(error)) {
				return { deleteBuild: null };
			}
			throw new ArchiveAndDeleteError("delete", error);
		}
	},
	onSuccess: (
		_result: ArchiveAndDeleteChatResult,
		{ chatId, workspaceId }: ArchiveAndDeleteChatVariables,
	) => {
		applyChatArchiveStateToCaches(queryClient, chatId, true);
		removeChatFromChatsByWorkspace(queryClient, chatId);
		if (workspaceId) {
			void invalidateWorkspaceListQueries(queryClient);
			void queryClient.invalidateQueries({ queryKey: workspaceQuotaKey });
		}
	},
	// The archive may have committed server-side even when the request
	// appeared to fail, and on delete failures the chat stays archived, so
	// refetch every chat collection to converge on the server.
	onSettled: (
		_result: ArchiveAndDeleteChatResult | undefined,
		_error: unknown,
		{ chatId }: ArchiveAndDeleteChatVariables,
	) => {
		void invalidateChatListQueries(queryClient);
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatsByWorkspace(queryClient);
		void invalidateChatSearches(queryClient);
	},
});

export const updateChatPlanMode = (queryClient: QueryClient) => ({
	mutationFn: ({ chatId, planMode }: UpdateChatPlanModeVariables) =>
		API.experimental.updateChat(chatId, {
			plan_mode: toChatPlanModePayload(planMode),
		}),
	onMutate: async ({ chatId, planMode }: UpdateChatPlanModeVariables) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat = queryClient.getQueryData<TypesGen.Chat>(
			chatEntityKey(chatId),
		);
		updateInfiniteChatsCache(queryClient, (chats) =>
			chats.map((chat) =>
				chat.id === chatId ? { ...chat, plan_mode: planMode } : chat,
			),
		);
		if (previousChat) {
			queryClient.setQueryData<TypesGen.Chat>(chatEntityKey(chatId), {
				...previousChat,
				plan_mode: planMode,
			});
		}
		return { previousChat };
	},
	onError: (
		_error: unknown,
		{ chatId }: UpdateChatPlanModeVariables,
		context:
			| {
					previousChat?: TypesGen.Chat;
			  }
			| undefined,
	) => {
		void invalidateChatListQueries(queryClient);
		const previousChat = context?.previousChat;
		if (!previousChat) {
			return;
		}
		updateInfiniteChatsCache(queryClient, (chats) =>
			chats.map((chat) =>
				chat.id === chatId
					? {
							...chat,
							plan_mode: previousChat.plan_mode,
						}
					: chat,
			),
		);
		patchChatEntity(queryClient, chatId, () => previousChat);
	},
});

export const updateChatWorkspace = (queryClient: QueryClient) => ({
	mutationFn: ({ chatId, workspaceId }: UpdateChatWorkspaceVariables) =>
		API.experimental.updateChat(chatId, {
			workspace_id:
				workspaceId ??
				// The API uses the nil UUID to clear the workspace association.
				"00000000-0000-0000-0000-000000000000",
		}),
	onMutate: async ({ chatId, workspaceId }: UpdateChatWorkspaceVariables) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat = queryClient.getQueryData<TypesGen.Chat>(
			chatEntityKey(chatId),
		);
		updateInfiniteChatsCache(queryClient, (chats) =>
			chats.map((chat) =>
				chat.id === chatId
					? { ...chat, workspace_id: workspaceId ?? undefined }
					: chat,
			),
		);
		if (previousChat) {
			queryClient.setQueryData<TypesGen.Chat>(chatEntityKey(chatId), {
				...previousChat,
				workspace_id: workspaceId ?? undefined,
			});
		}
		return { previousChat };
	},
	onError: (
		_error: unknown,
		{ chatId }: UpdateChatWorkspaceVariables,
		context:
			| {
					previousChat?: TypesGen.Chat;
			  }
			| undefined,
	) => {
		void invalidateChatListQueries(queryClient);
		const previousChat = context?.previousChat;
		if (previousChat) {
			updateInfiniteChatsCache(queryClient, (chats) =>
				chats.map((chat) =>
					chat.id === chatId
						? {
								...chat,
								workspace_id: previousChat.workspace_id,
							}
						: chat,
				),
			);
			patchChatEntity(queryClient, chatId, () => previousChat);
		}
	},
	onSettled: async (
		_data: unknown,
		_error: unknown,
		{ chatId }: UpdateChatWorkspaceVariables,
	) => {
		await invalidateChatListQueries(queryClient);
		await invalidateChatEntity(queryClient, chatId);
		await invalidateChatsByWorkspace(queryClient);
	},
});

const setCachedChatProjectId = (
	queryClient: QueryClient,
	chatId: string,
	projectId: string | undefined,
) => {
	updateInfiniteChatsCache(queryClient, (chats) =>
		chats.map((chat) =>
			chat.id === chatId ? { ...chat, project_id: projectId } : chat,
		),
	);
	patchChatEntity(
		queryClient,
		chatId,
		(chat) => chat && { ...chat, project_id: projectId },
	);
};

/**
 * Moves a root chat into a project, or out of its project when projectId is
 * null. The rollback restores only project_id, so it keeps the fields that
 * watch events wrote while the request ran.
 */
export const moveChatToProject = (queryClient: QueryClient) => ({
	mutationFn: ({ chatId, projectId }: MoveChatToProjectVariables) =>
		API.experimental.updateChat(chatId, {
			project_id:
				projectId ??
				// The API uses the nil UUID to remove the chat from its project.
				"00000000-0000-0000-0000-000000000000",
		}),
	onMutate: async ({ chatId, projectId }: MoveChatToProjectVariables) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat =
			findChatInListCaches(queryClient, chatId) ??
			queryClient.getQueryData<TypesGen.Chat>(chatEntityKey(chatId));
		setCachedChatProjectId(queryClient, chatId, projectId ?? undefined);
		copyFolderChatToSidebarList(queryClient, chatId);
		return { previousProjectId: previousChat?.project_id };
	},
	onError: (
		_error: unknown,
		{ chatId }: MoveChatToProjectVariables,
		context: { previousProjectId?: string } | undefined,
	) => {
		if (context) {
			setCachedChatProjectId(queryClient, chatId, context.previousProjectId);
		}
	},
	onSettled: (
		_data: unknown,
		_error: unknown,
		{ chatId }: MoveChatToProjectVariables,
	) =>
		Promise.all([
			invalidateChatListQueries(queryClient),
			invalidateChatEntity(queryClient, chatId),
		]),
});

type ChatListSnapshot = ReadonlyArray<
	readonly [QueryKey, InfiniteChatsCacheData]
>;

/**
 * Patches read state without removing roots. The list selector hides roots
 * excluded by its read filter, keeping rollback independent of a refetch.
 */
const applyChatReadStateToLists = (
	queryClient: QueryClient,
	chatId: string,
	read: boolean,
): ChatListSnapshot => {
	const snapshot: Array<readonly [QueryKey, InfiniteChatsCacheData]> = [];
	const queries = [chatListFamilyKey, chatProjectListFamilyKey].flatMap(
		(queryKey) =>
			queryClient.getQueriesData<InfiniteChatsCacheData>({ queryKey }),
	);

	for (const [queryKey, data] of queries) {
		if (!data?.pages) {
			continue;
		}
		let changed = false;
		const pages = data.pages.map((page) => {
			let pageChanged = false;
			const nextPage: TypesGen.Chat[] = [];
			for (const chat of page) {
				if (chat.id === chatId) {
					pageChanged = true;
					nextPage.push({ ...chat, has_unread: !read });
					continue;
				}
				// Subagent chats are nested under their root and the list
				// filter only applies to roots, so patch them in place.
				if (chat.children?.some((child) => child.id === chatId)) {
					pageChanged = true;
					nextPage.push({
						...chat,
						children: chat.children.map((child) =>
							child.id === chatId ? { ...child, has_unread: !read } : child,
						),
					});
					continue;
				}
				nextPage.push(chat);
			}
			if (!pageChanged) {
				return page;
			}
			changed = true;
			return nextPage;
		});
		if (!changed) {
			continue;
		}
		snapshot.push([queryKey, data]);
		queryClient.setQueryData<InfiniteChatsCacheData>(queryKey, {
			...data,
			pages,
		});
	}

	return snapshot;
};

const restoreChatLists = (
	queryClient: QueryClient,
	chatId: string,
	snapshot: ChatListSnapshot,
) => {
	for (const [queryKey, data] of snapshot) {
		const previousRoots = data.pages.flat();
		const originalRoot = previousRoots.find((chat) => chat.id === chatId);
		queryClient.setQueryData<InfiniteChatsCacheData>(queryKey, (current) => {
			if (!current?.pages) return current;
			let changed = false;
			const pages = current.pages.map((page) =>
				page.map((chat) => {
					if (chat.id === chatId && originalRoot) {
						changed = true;
						return { ...chat, has_unread: originalRoot.has_unread };
					}
					const previousChild = previousRoots
						.find((parent) => parent.id === chat.id)
						?.children?.find((child) => child.id === chatId);
					if (
						!previousChild ||
						!chat.children?.some((child) => child.id === chatId)
					) {
						return chat;
					}
					changed = true;
					return {
						...chat,
						children: chat.children.map((child) =>
							child.id === chatId
								? { ...child, has_unread: previousChild.has_unread }
								: child,
						),
					};
				}),
			);
			return changed ? { ...current, pages } : current;
		});
	}
};

type SetChatReadStateContext = {
	readonly previousChat?: TypesGen.Chat;
	readonly previousLists: ChatListSnapshot;
};

const chatReadStateMutationPrefix = ["chats", "read-state"] as const;

/** Identifies pending manual read-state updates for one chat. */
export const chatReadStateMutationKey = (chatId: string) =>
	[...chatReadStateMutationPrefix, chatId] as const;

/**
 * Moves the owner's read cursor for a chat, which drives the sidebar's
 * unread indicator. Opening a chat marks it read on its own, so this
 * only exists for explicitly marking a chat read or unread.
 */
const setChatReadState = (queryClient: QueryClient, read: boolean) => ({
	mutationKey: chatReadStateMutationPrefix,
	mutationFn: (chatId: string) => API.experimental.updateChat(chatId, { read }),
	onMutate: async (chatId: string): Promise<SetChatReadStateContext> => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat = queryClient.getQueryData<TypesGen.Chat>(
			chatEntityKey(chatId),
		);
		const previousLists = applyChatReadStateToLists(queryClient, chatId, read);
		if (previousChat) {
			queryClient.setQueryData<TypesGen.Chat>(chatEntityKey(chatId), {
				...previousChat,
				has_unread: !read,
			});
		}
		return { previousChat, previousLists };
	},
	onError: (
		_error: unknown,
		chatId: string,
		context: SetChatReadStateContext | undefined,
	) => {
		// Restore before invalidating so a failed refetch still leaves the
		// rejected read state off the screen.
		if (context) {
			restoreChatLists(queryClient, chatId, context.previousLists);
		}
		const previousChat = context?.previousChat;
		if (previousChat) {
			patchChatEntity(queryClient, chatId, (current) =>
				current ? { ...current, has_unread: previousChat.has_unread } : current,
			);
		}
	},
	onSettled: async (_data: unknown, _error: unknown, chatId: string) => {
		// This mutation is still pending during settlement. Refetching earlier
		// would replace another row's optimistic read state with server data.
		if (
			queryClient.isMutating({ mutationKey: chatReadStateMutationPrefix }) <= 1
		) {
			await invalidateChatListQueries(queryClient);
		}
		await invalidateChatEntity(queryClient, chatId);
	},
});

export const markChatRead = (queryClient: QueryClient) =>
	setChatReadState(queryClient, true);

export const markChatUnread = (queryClient: QueryClient) =>
	setChatReadState(queryClient, false);

const setListedChatPinOrder = (
	queryClient: QueryClient,
	chatId: string,
	pinOrder: number,
) =>
	updateInfiniteChatsCache(queryClient, (chats) =>
		chats.map((chat) =>
			chat.id === chatId ? { ...chat, pin_order: pinOrder } : chat,
		),
	);

type PinChangeContext = {
	readonly previousChat?: TypesGen.Chat;
	readonly previousPinOrder?: number;
};

const rollBackPinChange =
	(queryClient: QueryClient) =>
	(_error: unknown, chatId: string, context: PinChangeContext | undefined) => {
		// Restore before invalidating so a failed refetch still leaves the
		// rejected pin state off the screen.
		if (context?.previousPinOrder !== undefined) {
			setListedChatPinOrder(queryClient, chatId, context.previousPinOrder);
		}
		void invalidateChatListQueries(queryClient);
		if (context?.previousChat) {
			patchChatEntity(queryClient, chatId, () => context.previousChat);
		}
	};

export const pinChat = (queryClient: QueryClient) => ({
	mutationFn: (chatId: string) =>
		API.experimental.updateChat(chatId, { pin_order: 1 }),
	onMutate: async (chatId: string) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat = queryClient.getQueryData<TypesGen.Chat>(
			chatEntityKey(chatId),
		);
		const previousPinOrder = findChatInListCaches(
			queryClient,
			chatId,
		)?.pin_order;
		const optimisticPinOrder = getNextOptimisticPinOrder(queryClient);
		setListedChatPinOrder(queryClient, chatId, optimisticPinOrder);
		copyFolderChatToSidebarList(queryClient, chatId);
		if (previousChat) {
			queryClient.setQueryData<TypesGen.Chat>(chatEntityKey(chatId), {
				...previousChat,
				pin_order: optimisticPinOrder,
			});
		}
		return { previousChat, previousPinOrder };
	},
	onError: rollBackPinChange(queryClient),
	onSettled: async (_data: unknown, _error: unknown, chatId: string) => {
		await invalidateChatListQueries(queryClient);
		await invalidateChatEntity(queryClient, chatId);
	},
});

export const unpinChat = (queryClient: QueryClient) => ({
	mutationFn: (chatId: string) =>
		API.experimental.updateChat(chatId, { pin_order: 0 }),
	onMutate: async (chatId: string) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);
		const previousChat = queryClient.getQueryData<TypesGen.Chat>(
			chatEntityKey(chatId),
		);
		const previousPinOrder = findChatInListCaches(
			queryClient,
			chatId,
		)?.pin_order;
		setListedChatPinOrder(queryClient, chatId, 0);
		if (previousChat) {
			queryClient.setQueryData<TypesGen.Chat>(chatEntityKey(chatId), {
				...previousChat,
				pin_order: 0,
			});
		}
		return { previousChat, previousPinOrder };
	},
	onError: rollBackPinChange(queryClient),
	onSettled: async (_data: unknown, _error: unknown, chatId: string) => {
		await invalidateChatListQueries(queryClient);
		await invalidateChatEntity(queryClient, chatId);
	},
});

export const reorderPinnedChat = (queryClient: QueryClient) => ({
	mutationFn: ({ chatId, pinOrder }: { chatId: string; pinOrder: number }) =>
		API.experimental.updateChat(chatId, { pin_order: pinOrder }),
	onMutate: async ({
		chatId,
		pinOrder,
	}: {
		chatId: string;
		pinOrder: number;
	}) => {
		await cancelChatListQueries(queryClient);
		await cancelChatEntity(queryClient, chatId);

		// Optimistically reorder pinned chats in the cache so the
		// sidebar reflects the new order immediately without waiting
		// for the server round-trip.
		const allChats = readInfiniteChatsCache(queryClient) ?? [];
		const pinned = allChats
			.filter((c) => c.pin_order > 0)
			.sort((a, b) => a.pin_order - b.pin_order);
		const oldIdx = pinned.findIndex((c) => c.id === chatId);
		if (oldIdx !== -1) {
			const moved = pinned.splice(oldIdx, 1)[0];
			pinned.splice(pinOrder - 1, 0, moved);
			const newOrders = new Map(pinned.map((c, i) => [c.id, i + 1]));
			updateInfiniteChatsCache(queryClient, (chats) =>
				chats.map((c) => {
					const order = newOrders.get(c.id);
					return order !== undefined ? { ...c, pin_order: order } : c;
				}),
			);
		}
	},
	onSettled: async (
		_data: unknown,
		_error: unknown,
		{ chatId }: { chatId: string; pinOrder: number },
	) => {
		await invalidateChatListQueries(queryClient);
		await invalidateChatEntity(queryClient, chatId);
	},
});

export const proposeChatTitle = (queryClient: QueryClient) => ({
	mutationFn: (chatId: string) => API.experimental.proposeChatTitle(chatId),

	onSettled: (
		_data: { title: string } | undefined,
		_error: unknown,
		chatId: string,
	) => {
		void invalidateChatDebugRuns(queryClient, chatId);
	},
});

type UpdateChatTitleVariables = {
	chatId: string;
	title: string;
};

export const updateChatTitle = (queryClient: QueryClient) => ({
	mutationFn: ({ chatId, title }: UpdateChatTitleVariables) =>
		API.experimental.updateChat(chatId, { title }),

	// Invalidate instead of patching the cache: the server assigns
	// title_updated_at, and a cached title without it cannot be ordered
	// against title_change events.
	onSettled: (
		_data: unknown,
		_error: unknown,
		{ chatId }: UpdateChatTitleVariables,
	) => {
		void invalidateChatListQueries(queryClient);
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatSearches(queryClient);
	},
});

export const chatDebugRunsKey = (chatId: string) =>
	[...chatEntityKey(chatId), "debug-runs"] as const;

export const chatDebugRunKey = (chatId: string, runId: string) =>
	[...chatDebugRunsKey(chatId), runId] as const;

// Foreground poll cadence when the Debug tab is open. The error cadence
// is slower so a transiently unreachable backend is not hammered, but
// the panel still recovers automatically once the request succeeds.
const DEBUG_RUN_POLL_MS = 5_000;
const DEBUG_RUN_ERROR_POLL_MS = 30_000;

// Terminal debug-run statuses that stop the detail query from polling.
// Kept here (rather than imported from the debug panel page) so the
// api/queries layer has no dependency on the page tree. Must stay in
// sync with the success/error classification in the debug panel's
// status-badge logic: any status that renders a non-active badge
// (green/destructive) must end polling, otherwise a successful run
// with status "ok" or "succeeded" would be polled forever. A test in
// chats.test.ts pins this set to the debug panel's SUCCESS/ERROR
// display sets so drift is caught at CI time.
export const TERMINAL_RUN_STATUSES = new Set([
	// Success-like.
	"completed",
	"success",
	"succeeded",
	"ok",
	// Error-like.
	"failed",
	"error",
	"errored",
	"interrupted",
	"cancelled",
	"canceled",
]);

export const chatDebugRuns = (chatId: string) =>
	queryOptions({
		queryKey: chatDebugRunsKey(chatId),
		queryFn: () => API.experimental.getChatDebugRuns(chatId),
		refetchInterval: ({ state }) => {
			// Keep polling on error with backoff so a transient fetch
			// failure does not freeze the panel until a manual remount.
			if (state.status === "error") {
				return DEBUG_RUN_ERROR_POLL_MS;
			}
			// Consistent foreground cadence while the Debug tab is open.
			// A slower terminal-state interval would delay discovery of
			// newly-started runs until the user switches tabs.
			return DEBUG_RUN_POLL_MS;
		},
		refetchIntervalInBackground: false,
	});

export const chatDebugRun = (chatId: string, runId: string) =>
	queryOptions({
		queryKey: chatDebugRunKey(chatId, runId),
		queryFn: () => API.experimental.getChatDebugRun(chatId, runId),
		refetchInterval: ({ state }) => {
			if (state.status === "error") {
				return DEBUG_RUN_ERROR_POLL_MS;
			}
			const status = state.data?.status;
			if (status && TERMINAL_RUN_STATUSES.has(status.toLowerCase())) {
				return false;
			}
			return DEBUG_RUN_POLL_MS;
		},
		refetchIntervalInBackground: false,
	});

export const createChat = (queryClient: QueryClient) => ({
	mutationFn: (req: TypesGen.CreateChatRequest) =>
		API.experimental.createChat(req),
	onSuccess: () => {
		void invalidateChatListQueries(queryClient);
		void invalidateChatsByWorkspace(queryClient);
		void invalidateChatSearches(queryClient);
	},
});

// The mutations behind the chat store's pending actions share one scope, so
// they run one at a time in call order and the server makes the changes in
// click order. A mutation that waits is pending.
const chatMessagesScope = (chatId: string) => ({
	id: `chat-messages-${chatId}`,
});

export const createChatMessage = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: (req: CreateChatMessageRequestWithClearablePlanMode) =>
		API.experimental.createChatMessage(chatId, req),
	scope: chatMessagesScope(chatId),
	onSuccess: () => {
		void invalidateChatDebugRuns(queryClient, chatId);
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatPrompts(queryClient, chatId);
	},
});

// Variant of createChatMessage for callers that only learn the chat ID
// at mutate time, such as the new-chat page sending the first message
// right after creating the chat.
export const createChatMessageByChatId = (queryClient: QueryClient) => ({
	mutationFn: ({
		chatId,
		req,
	}: {
		chatId: string;
		req: TypesGen.CreateChatMessageRequest;
	}) => API.experimental.createChatMessage(chatId, req),
	onSuccess: (
		_: TypesGen.CreateChatMessageResponse,
		{ chatId }: { chatId: string; req: TypesGen.CreateChatMessageRequest },
	) => {
		void invalidateChatDebugRuns(queryClient, chatId);
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatPrompts(queryClient, chatId);
	},
});

type EditChatMessageMutationArgs = {
	messageId: number;
	req: TypesGen.EditChatMessageRequest;
};

export const editChatMessage = (queryClient: QueryClient, chatId: string) => ({
	mutationFn: ({ messageId, req }: EditChatMessageMutationArgs) =>
		API.experimental.editChatMessage(chatId, messageId, req),
	scope: chatMessagesScope(chatId),
	onSettled: () => {
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatPrompts(queryClient, chatId);
		void invalidateChatDebugRuns(queryClient, chatId);
		void invalidateChatSearches(queryClient);
	},
});

export const interruptChat = (queryClient: QueryClient, chatId: string) => ({
	mutationFn: () => API.experimental.interruptChat(chatId),
	onSuccess: () => {
		void invalidateChatDebugRuns(queryClient, chatId);
	},
});

export const compactChat = (queryClient: QueryClient, chatId: string) => ({
	mutationFn: () => API.experimental.compactChat(chatId),
	onSuccess: () => {
		// The compaction transitions the chat to running; the summary
		// rows stream in over the websocket like any other turn.
		void invalidateChatEntity(queryClient, chatId);
		void invalidateChatDebugRuns(queryClient, chatId);
	},
});

export const clearChat = (queryClient: QueryClient, chatId: string) => ({
	mutationFn: () => API.experimental.clearChat(chatId),
	onSuccess: () => {
		void invalidateChatEntity(queryClient, chatId);
	},
});

/**
 * Re-pins the chat to its agent's latest context snapshot, clearing the
 * dirty marker. On success the returned chat (carrying the freshly pinned
 * resources) is written into the open-chat cache, and the lightweight
 * context flags are propagated across the list caches so the dirty
 * indicator clears in the sidebar too.
 */
export const refreshChatContext = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: () => API.experimental.refreshChatContext(chatId),
	onSuccess: (updatedChat: TypesGen.Chat) => {
		patchChatEntity(queryClient, chatId, (cached) =>
			cached ? { ...cached, context: updatedChat.context } : updatedChat,
		);
		const applyContext = (chat: TypesGen.Chat): TypesGen.Chat =>
			chat.id === chatId ? { ...chat, context: updatedChat.context } : chat;
		updateInfiniteChatsCache(queryClient, (chats) => {
			let changed = false;
			const next = chats.map((chat) => {
				const updated = applyContext(chat);
				if (updated !== chat) {
					changed = true;
				}
				return updated;
			});
			return changed ? next : chats;
		});
		updateChildInParentCache(queryClient, applyContext, chatId);
	},
});

export const deleteChatQueuedMessage = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: async (queuedMessageId: number) => {
		try {
			await API.experimental.deleteChatQueuedMessage(chatId, queuedMessageId);
		} catch (error) {
			// Delivery or deletion can race this request, so tolerate a missing row.
			if (getErrorStatus(error) !== 404) {
				throw error;
			}
		}
	},
	scope: chatMessagesScope(chatId),
	onSuccess: async () => {
		await invalidateChatEntity(queryClient, chatId);
	},
});

export const promoteChatQueuedMessage = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: (queuedMessageId: number) =>
		API.experimental.promoteChatQueuedMessage(chatId, queuedMessageId),
	scope: chatMessagesScope(chatId),
	onSuccess: () => {
		void invalidateChatDebugRuns(queryClient, chatId);
	},
});

type EditChatQueuedMessageVariables = {
	queuedMessageId: number;
	req: TypesGen.EditChatQueuedMessageRequest;
};

export const editChatQueuedMessage = (
	queryClient: QueryClient,
	chatId: string,
) => ({
	mutationFn: ({ queuedMessageId, req }: EditChatQueuedMessageVariables) =>
		API.experimental.editChatQueuedMessage(chatId, queuedMessageId, req),
	scope: chatMessagesScope(chatId),
	// Ending an edit can resume a paused chat. The queue itself arrives by
	// queue_update.
	onSettled: () => {
		void invalidateChatEntity(queryClient, chatId);
	},
});

export const chatDiffContentsKey = (
	chatId: string,
	ref?: TypesGen.DiffStatusRef,
) =>
	[
		...chatDiffContentsFamilyKey(chatId),
		ref?.remote_origin ?? "",
		ref?.git_branch ?? "",
	] as const;

export const chatDiffContents = (
	chatId: string,
	ref?: TypesGen.DiffStatusRef,
) =>
	queryOptions({
		queryKey: chatDiffContentsKey(chatId, ref),
		queryFn: ({ signal }) =>
			API.experimental.getChatDiffContents(chatId, ref, signal),
	});

const chatSystemPromptKey = [...chatConfigKey, "system-prompt"] as const;

export const chatSystemPrompt = () => ({
	queryKey: chatSystemPromptKey,
	queryFn: () => API.experimental.getChatSystemPrompt(),
});

export const updateChatSystemPrompt = (queryClient: QueryClient) => ({
	mutationFn: (req: TypesGen.UpdateChatSystemPromptRequest) =>
		API.experimental.updateChatSystemPrompt(req),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatSystemPromptKey,
		});
	},
});

const chatPlanModeInstructionsKey = [
	...chatConfigKey,
	"plan-mode-instructions",
] as const;

export const chatPlanModeInstructions = () => ({
	queryKey: chatPlanModeInstructionsKey,
	queryFn: () => API.experimental.getChatPlanModeInstructions(),
});

export const updateChatPlanModeInstructions = (queryClient: QueryClient) => ({
	mutationFn: (req: TypesGen.UpdateChatPlanModeInstructionsRequest) =>
		API.experimental.updateChatPlanModeInstructions(req),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatPlanModeInstructionsKey,
		});
	},
});

const userChatPersonalModelOverridesKeyRoot = [
	...chatConfigKey,
	"personal-model-overrides",
] as const;

const chatPersonalModelOverridesAdminSettingsKey = [
	...userChatPersonalModelOverridesKeyRoot,
	"admin",
] as const;

export const chatPersonalModelOverridesAdminSettings = () => ({
	queryKey: chatPersonalModelOverridesAdminSettingsKey,
	queryFn: () => API.experimental.getChatPersonalModelOverridesAdminSettings(),
});

export const updateChatPersonalModelOverridesAdminSettings = (
	queryClient: QueryClient,
) => ({
	mutationFn: (
		req: TypesGen.UpdateChatPersonalModelOverridesAdminSettingsRequest,
	) => API.experimental.updateChatPersonalModelOverridesAdminSettings(req),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatPersonalModelOverridesAdminSettingsKey,
		});
		await queryClient.invalidateQueries({
			queryKey: userChatPersonalModelOverridesKeyRoot,
		});
	},
});

const chatDebugLoggingAdminKey = [
	...chatConfigKey,
	"debug-logging",
	"admin",
] as const;
const chatDebugLoggingMeKey = [
	...chatConfigKey,
	"debug-logging",
	"me",
] as const;

export const chatDebugLogging = () => ({
	queryKey: chatDebugLoggingAdminKey,
	queryFn: () => API.experimental.getChatDebugLogging(),
});

export const userChatDebugLogging = () => ({
	queryKey: chatDebugLoggingMeKey,
	queryFn: () => API.experimental.getUserChatDebugLogging(),
});

export const updateChatDebugLogging = (queryClient: QueryClient) => ({
	mutationFn: API.experimental.updateChatDebugLogging,
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatDebugLoggingAdminKey,
		});
		await queryClient.invalidateQueries({
			queryKey: chatDebugLoggingMeKey,
		});
	},
});

export const updateUserChatDebugLogging = (queryClient: QueryClient) => ({
	mutationFn: API.experimental.updateUserChatDebugLogging,
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatDebugLoggingMeKey,
		});
	},
});
export const chatAdvisorConfigKey = [...chatConfigKey, "advisor"] as const;

export const chatAdvisorConfig = () => ({
	queryKey: chatAdvisorConfigKey,
	queryFn: (): Promise<TypesGen.AdvisorConfig> =>
		API.experimental.getChatAdvisorConfig(),
});

export const updateChatAdvisorConfig = (queryClient: QueryClient) => ({
	mutationFn: (req: TypesGen.UpdateAdvisorConfigRequest) =>
		API.experimental.updateChatAdvisorConfig(req),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatAdvisorConfigKey,
		});
	},
});

const chatWorkspaceTTLKey = [...chatConfigKey, "workspace-ttl"] as const;

export const chatWorkspaceTTL = () => ({
	queryKey: chatWorkspaceTTLKey,
	queryFn: () => API.experimental.getChatWorkspaceTTL(),
});

export const updateChatWorkspaceTTL = (queryClient: QueryClient) => ({
	mutationFn: API.experimental.updateChatWorkspaceTTL,
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatWorkspaceTTLKey,
		});
	},
});

const chatRetentionDaysKey = [...chatConfigKey, "retention-days"] as const;

export const chatRetentionDays = () => ({
	queryKey: chatRetentionDaysKey,
	queryFn: () => API.experimental.getChatRetentionDays(),
});

export const updateChatRetentionDays = (queryClient: QueryClient) => ({
	mutationFn: API.experimental.updateChatRetentionDays,
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatRetentionDaysKey,
		});
	},
});

const chatDebugRetentionDaysKey = [
	...chatConfigKey,
	"debug-retention-days",
] as const;

export const chatDebugRetentionDays = () => ({
	queryKey: chatDebugRetentionDaysKey,
	queryFn: () => API.experimental.getChatDebugRetentionDays(),
});

export const updateChatDebugRetentionDays = (queryClient: QueryClient) => ({
	mutationFn: API.experimental.updateChatDebugRetentionDays,
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatDebugRetentionDaysKey,
		});
	},
});

const chatAutoArchiveDaysKey = [...chatConfigKey, "auto-archive-days"] as const;

export const chatAutoArchiveDays = () => ({
	queryKey: chatAutoArchiveDaysKey,
	queryFn: () => API.experimental.getChatAutoArchiveDays(),
});

export const updateChatAutoArchiveDays = (queryClient: QueryClient) => ({
	mutationFn: API.experimental.updateChatAutoArchiveDays,
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: chatAutoArchiveDaysKey,
		});
	},
});

const chatUserCustomPromptKey = [...chatConfigKey, "prompt", "me"] as const;

export const chatUserCustomPrompt = () => ({
	queryKey: chatUserCustomPromptKey,
	queryFn: () => API.experimental.getUserChatCustomPrompt(),
});

export const updateUserChatCustomPrompt = (queryClient: QueryClient) => ({
	mutationFn: API.experimental.updateUserChatCustomPrompt,
	onSuccess: async (data: TypesGen.UserChatCustomPrompt) => {
		queryClient.setQueryData(chatUserCustomPromptKey, data);
		await queryClient.invalidateQueries({
			queryKey: chatUserCustomPromptKey,
		});
	},
});

export const userChatPersonalModelOverridesKey = (
	organizationId: string,
	user: string,
) => [...userChatPersonalModelOverridesKeyRoot, organizationId, user] as const;

export const userChatPersonalModelOverrides = (
	organizationId: string,
	user = "me",
) => ({
	queryKey: userChatPersonalModelOverridesKey(organizationId, user),
	queryFn: (): Promise<TypesGen.UserChatPersonalModelOverridesResponse> =>
		API.experimental.getUserChatPersonalModelOverrides(organizationId, user),
	enabled: organizationId !== "",
});

type UpdateUserChatPersonalModelOverrideArgs = {
	organizationId: string;
	context: TypesGen.ChatPersonalModelOverrideContext;
	req: TypesGen.UpdateUserChatPersonalModelOverrideRequest;
};

export const updateUserChatPersonalModelOverride = (
	queryClient: QueryClient,
	user = "me",
) => ({
	mutationFn: ({
		organizationId,
		context,
		req,
	}: UpdateUserChatPersonalModelOverrideArgs) =>
		API.experimental.updateUserChatPersonalModelOverride(
			organizationId,
			user,
			context,
			req,
		),
	onSuccess: async (
		_data: unknown,
		{ organizationId, context, req }: UpdateUserChatPersonalModelOverrideArgs,
	) => {
		const queryKey = userChatPersonalModelOverridesKey(organizationId, user);
		await queryClient.cancelQueries({ queryKey });
		// Keep the confirmed save even if the subsequent refetch fails.
		queryClient.setQueryData<TypesGen.UserChatPersonalModelOverridesResponse>(
			queryKey,
			(current) =>
				current && {
					...current,
					[context]: { ...req, context, is_set: true },
				},
		);
		await queryClient.invalidateQueries({ queryKey });
	},
});

export const userCompactionThresholdsKey = [
	...chatConfigKey,
	"compaction-thresholds",
	"me",
] as const;

export const userCompactionThresholds = () => ({
	queryKey: userCompactionThresholdsKey,
	queryFn: () => API.experimental.getUserChatCompactionThresholds(),
});

export const updateUserCompactionThreshold = (queryClient: QueryClient) => ({
	mutationFn: (vars: {
		modelId: string;
		req: TypesGen.UpdateUserChatCompactionThresholdRequest;
	}) =>
		API.experimental.updateUserChatCompactionThreshold(vars.modelId, vars.req),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: userCompactionThresholdsKey,
		});
	},
});

export const deleteUserCompactionThreshold = (queryClient: QueryClient) => ({
	mutationFn: (modelId: string) =>
		API.experimental.deleteUserChatCompactionThreshold(modelId),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: userCompactionThresholdsKey,
		});
	},
});

const chatModelsKey = [...chatConfigKey, "models"] as const;

export const organizationChatModelsKey = (organizationId: string) =>
	[...chatModelsKey, organizationId] as const;

export const chatModelKey = (organizationId: string, modelId: string) =>
	[...organizationChatModelsKey(organizationId), "model", modelId] as const;

export const chatModel = (organizationId: string, modelId: string) => ({
	queryKey: chatModelKey(organizationId, modelId),
	queryFn: (): Promise<TypesGen.ChatModel> =>
		API.experimental.getChatModel(organizationId, modelId),
	enabled: organizationId !== "" && modelId !== "",
});

const CHAT_MODELS_STALE_MS = 30_000;

export const chatModels = (organizationId: string) => ({
	queryKey: organizationChatModelsKey(organizationId),
	queryFn: (): Promise<TypesGen.OrganizationChatModelsResponse> =>
		API.experimental.getChatModels(organizationId),
	enabled: organizationId !== "",
	staleTime: CHAT_MODELS_STALE_MS,
});

export const userChatProviderConfigsKey = [
	"ai",
	"provider-keys",
	"me",
] as const;

export const userChatProviderConfigs = () => ({
	queryKey: userChatProviderConfigsKey,
	queryFn: async (): Promise<TypesGen.UserChatProviderConfig[]> => {
		const configs = await API.experimental.getUserAIProviderKeyConfigs();
		return configs.map((config) => ({
			provider_id: config.provider.id,
			provider: config.provider.type,
			display_name: config.provider.display_name || config.provider.type,
			icon: config.provider.icon,
			enabled: config.provider.enabled,
			has_user_api_key: config.has_user_api_key,
			byok_enabled: config.byok_enabled,
			has_central_api_key_fallback: config.has_provider_api_key,
		}));
	},
});

type UpsertUserChatProviderKeyArgs = {
	providerConfigId: string;
	req: TypesGen.CreateUserChatProviderKeyRequest;
};

export const upsertUserChatProviderKey = (queryClient: QueryClient) => ({
	mutationFn: ({ providerConfigId, req }: UpsertUserChatProviderKeyArgs) =>
		API.experimental.upsertUserAIProviderKey(providerConfigId, req),
	onSuccess: async () => {
		await Promise.all([
			queryClient.invalidateQueries({
				queryKey: userChatProviderConfigsKey,
			}),
			queryClient.invalidateQueries({ queryKey: chatModelsKey }),
		]);
	},
});

export const deleteUserChatProviderKey = (queryClient: QueryClient) => ({
	mutationFn: (providerConfigId: string) =>
		API.experimental.deleteUserAIProviderKey(providerConfigId),
	onSuccess: async () => {
		await Promise.all([
			queryClient.invalidateQueries({
				queryKey: userChatProviderConfigsKey,
			}),
			queryClient.invalidateQueries({ queryKey: chatModelsKey }),
		]);
	},
});

const invalidateChatConfigurationQueries = async (
	queryClient: QueryClient,
	organizationId?: string,
) => {
	await queryClient.invalidateQueries({
		queryKey: organizationId
			? organizationChatModelsKey(organizationId)
			: chatModelsKey,
	});
};

// Called after AI provider mutations so open model pickers refresh.
export const invalidateChatProviderDependentQueries = async (
	queryClient: QueryClient,
) => {
	await Promise.all([
		invalidateChatConfigurationQueries(queryClient),
		queryClient.invalidateQueries({ queryKey: userChatProviderConfigsKey }),
	]);
};

type CreateChatModelMutationArgs = {
	organizationId: string;
	req: TypesGen.CreateChatModelRequest;
};

export const createChatModel = (queryClient: QueryClient) => ({
	mutationFn: ({ organizationId, req }: CreateChatModelMutationArgs) =>
		API.experimental.createChatModel(organizationId, req),
	onSuccess: async (
		_model: TypesGen.ChatModel,
		variables: CreateChatModelMutationArgs,
	) => {
		await invalidateChatConfigurationQueries(
			queryClient,
			variables.organizationId,
		);
	},
});

type UpdateChatModelMutationArgs = {
	organizationId: string;
	modelId: string;
	req: TypesGen.UpdateChatModelRequest;
};

export const updateChatModel = (queryClient: QueryClient) => ({
	mutationFn: ({ organizationId, modelId, req }: UpdateChatModelMutationArgs) =>
		API.experimental.updateChatModel(organizationId, modelId, req),
	onSuccess: async (
		model: TypesGen.ChatModel,
		variables: UpdateChatModelMutationArgs,
	) => {
		// Seed the catalog with the confirmed result so the saved state does not
		// depend on the refetch that follows succeeding.
		queryClient.setQueryData<TypesGen.OrganizationChatModelsResponse>(
			organizationChatModelsKey(variables.organizationId),
			(current) => {
				if (!current) {
					return current;
				}
				return {
					...current,
					models: current.models.map((existing) => {
						if (existing.id === model.id) {
							return model;
						}
						return model.is_default && existing.is_default
							? { ...existing, is_default: false }
							: existing;
					}),
				};
			},
		);
		await invalidateChatConfigurationQueries(
			queryClient,
			variables.organizationId,
		);
	},
});

export const chatModelACLKey = (organizationId: string, modelId: string) =>
	[...chatModelKey(organizationId, modelId), "acl"] as const;

export const chatModelACL = (organizationId: string, modelId: string) => ({
	queryKey: chatModelACLKey(organizationId, modelId),
	queryFn: (): Promise<TypesGen.ChatModelACL> =>
		API.experimental.getChatModelACL(organizationId, modelId),
	enabled: organizationId !== "" && modelId !== "",
});

export const chatModelACLAvailableKey = (
	organizationId: string,
	modelId: string,
	options: TypesGen.UsersRequest,
) =>
	[...chatModelACLKey(organizationId, modelId), "available", options] as const;

export const chatModelACLAvailable = (
	organizationId: string,
	modelId: string,
	options: TypesGen.UsersRequest,
) => ({
	queryKey: chatModelACLAvailableKey(organizationId, modelId, options),
	queryFn: (): Promise<TypesGen.ACLAvailable> =>
		API.experimental.getChatModelACLAvailable(organizationId, modelId, options),
	enabled: organizationId !== "" && modelId !== "",
});

type UpdateChatModelACLMutationArgs = {
	organizationId: string;
	modelId: string;
	req: TypesGen.UpdateChatModelACLRequest;
};

export const updateChatModelACL = (queryClient: QueryClient) => ({
	mutationFn: ({
		organizationId,
		modelId,
		req,
	}: UpdateChatModelACLMutationArgs) =>
		API.experimental.updateChatModelACL(organizationId, modelId, req),
	onSuccess: async (
		_data: unknown,
		variables: UpdateChatModelACLMutationArgs,
	) => {
		const { organizationId, modelId } = variables;
		await Promise.all([
			queryClient.invalidateQueries({
				queryKey: chatModelACLKey(organizationId, modelId),
				exact: true,
			}),
			queryClient.invalidateQueries({
				queryKey: chatModelKey(organizationId, modelId),
				exact: true,
			}),
			queryClient.invalidateQueries({
				queryKey: organizationChatModelsKey(organizationId),
				exact: true,
			}),
			queryClient.invalidateQueries({ queryKey: authorizationKey }),
			queryClient.invalidateQueries({
				predicate: ({ queryKey }) =>
					queryKey[0] === "organizations" &&
					queryKey[2] === "permissions" &&
					(queryKey[1] as readonly string[]).includes(organizationId),
			}),
		]);
	},
});

type DeleteChatModelMutationArgs = {
	organizationId: string;
	modelId: string;
};

export const deleteChatModel = (queryClient: QueryClient) => ({
	mutationFn: ({ organizationId, modelId }: DeleteChatModelMutationArgs) =>
		API.experimental.deleteChatModel(organizationId, modelId),
	onSuccess: async (_data: unknown, variables: DeleteChatModelMutationArgs) => {
		await invalidateChatConfigurationQueries(
			queryClient,
			variables.organizationId,
		);
	},
});

export const chatFileTextKey = (fileId: string) =>
	[...chatFilesKey, fileId, "text"] as const;

/**
 * Disabled, so nothing built from these options fetches on mount. The text
 * can be megabytes, so the default `gcTime` frees it after it goes unobserved.
 */
export const chatFileText = (fileId: string) =>
	queryOptions({
		queryKey: chatFileTextKey(fileId),
		queryFn: () => API.experimental.getChatFileText(fileId),
		enabled: false,
	});

const GATEWAY_REQUEST_STALE_MS = 30_000;

export const chatCostTreeKey = (rootChatId: string) =>
	[...chatAnalyticsKey, "cost", "tree", rootChatId] as const;

export const chatCost = (rootChatId: string) =>
	queryOptions({
		queryKey: chatCostTreeKey(rootChatId),
		queryFn: ({ signal }) => API.experimental.getChatCost(rootChatId, signal),
		staleTime: GATEWAY_REQUEST_STALE_MS,
	});

export const organizationChatModelOverridesKey = (organizationId: string) =>
	[...chatConfigKey, "model-overrides", organizationId] as const;

export const organizationChatModelOverrides = (organizationId: string) => ({
	queryKey: organizationChatModelOverridesKey(organizationId),
	queryFn: () =>
		API.experimental.getOrganizationChatModelOverrides(organizationId),
	enabled: organizationId !== "",
});

export const updateOrganizationChatModelOverride = (
	queryClient: QueryClient,
	organizationId: string,
	context: TypesGen.ChatModelOverrideContext,
) => ({
	mutationFn: (req: TypesGen.UpdateChatModelOverrideRequest) =>
		API.experimental.updateOrganizationChatModelOverride(
			organizationId,
			context,
			req,
		),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: organizationChatModelOverridesKey(organizationId),
			exact: true,
		});
	},
});

const organizationChatSystemPromptKey = (organizationId: string) =>
	[...chatConfigKey, "organization-system-prompt", organizationId] as const;

export const organizationChatSystemPrompt = (organizationId: string) => ({
	queryKey: organizationChatSystemPromptKey(organizationId),
	queryFn: () =>
		API.experimental.getOrganizationChatSystemPrompt(organizationId),
});

export const updateOrganizationChatSystemPrompt = (
	queryClient: QueryClient,
	organizationId: string,
) => ({
	mutationFn: (req: TypesGen.UpdateOrganizationChatSystemPromptRequest) =>
		API.experimental.updateOrganizationChatSystemPrompt(organizationId, req),
	onSuccess: async () => {
		await queryClient.invalidateQueries({
			queryKey: organizationChatSystemPromptKey(organizationId),
			exact: true,
		});
	},
});

// ── MCP Server Configs ───────────────────────────────────────

const mcpServersKey = ["mcp", "servers"] as const;
export const mcpServerConfigsKey = (organization: string) =>
	[...mcpServersKey, organization] as const;

export const mcpServerConfigs = (organization: string) => ({
	queryKey: mcpServerConfigsKey(organization),
	queryFn: (): Promise<TypesGen.MCPServerConfig[]> =>
		API.experimental.getMCPServerConfigs(organization),
});

export const mcpServerConfigKey = (organization: string, id: string) =>
	[...mcpServerConfigsKey(organization), "detail", id] as const;

export const mcpServerConfig = (organization: string, id: string) => ({
	queryKey: mcpServerConfigKey(organization, id),
	queryFn: (): Promise<TypesGen.MCPServerConfig> =>
		API.experimental.getMCPServerConfig(organization, id),
});

export const mcpServerConfigACLKey = (organization: string, id: string) =>
	[...mcpServerConfigKey(organization, id), "acl"] as const;

export const mcpServerConfigACL = (organization: string, id: string) => ({
	queryKey: mcpServerConfigACLKey(organization, id),
	queryFn: (): Promise<TypesGen.MCPServerConfigACL> =>
		API.experimental.getMCPServerConfigACL(organization, id),
	enabled: organization !== "" && id !== "",
});

export const mcpServerConfigACLAvailableKey = (
	organization: string,
	id: string,
	options: TypesGen.UsersRequest,
) =>
	[...mcpServerConfigACLKey(organization, id), "available", options] as const;

export const mcpServerConfigACLAvailable = (
	organization: string,
	id: string,
	options: TypesGen.UsersRequest,
) => ({
	queryKey: mcpServerConfigACLAvailableKey(organization, id, options),
	queryFn: (): Promise<TypesGen.ACLAvailable> =>
		API.experimental.getMCPServerConfigACLAvailable(organization, id, options),
	enabled: organization !== "" && id !== "",
});

/** Invalidates the MCP server queries of every organization. */
export const invalidateMCPServerConfigQueries = async (
	queryClient: QueryClient,
) => {
	await queryClient.invalidateQueries({ queryKey: mcpServersKey });
};

export const createMCPServerConfig = (
	queryClient: QueryClient,
	organization: string,
) => ({
	mutationFn: (req: TypesGen.CreateMCPServerConfigRequest) =>
		API.experimental.createMCPServerConfig(organization, req),
	onSuccess: async () => {
		await invalidateMCPServerConfigQueries(queryClient);
	},
});

type UpdateMCPServerConfigMutationArgs = {
	id: string;
	req: TypesGen.UpdateMCPServerConfigRequest;
};

export const updateMCPServerConfig = (
	queryClient: QueryClient,
	organization: string,
) => ({
	mutationFn: ({ id, req }: UpdateMCPServerConfigMutationArgs) =>
		API.experimental.updateMCPServerConfig(organization, id, req),
	onSuccess: async () => {
		await invalidateMCPServerConfigQueries(queryClient);
	},
});

export const deleteMCPServerConfig = (
	queryClient: QueryClient,
	organization: string,
) => ({
	mutationFn: (id: string) =>
		API.experimental.deleteMCPServerConfig(organization, id),
	onSuccess: async () => {
		await invalidateMCPServerConfigQueries(queryClient);
	},
});

type UpdateMCPServerConfigACLMutationArgs = {
	organization: string;
	id: string;
	req: TypesGen.UpdateMCPServerConfigACLRequest;
};

export const updateMCPServerConfigACL = (queryClient: QueryClient) => ({
	mutationFn: ({
		organization,
		id,
		req,
	}: UpdateMCPServerConfigACLMutationArgs) =>
		API.experimental.updateMCPServerConfigACL(organization, id, req),
	onSuccess: async (
		_data: unknown,
		variables: UpdateMCPServerConfigACLMutationArgs,
	) => {
		const { organization, id } = variables;
		const permissionsQueryKey = organizationsPermissions([
			organization,
		]).queryKey;
		await Promise.all([
			queryClient.invalidateQueries({
				queryKey: mcpServerConfigACLKey(organization, id),
				exact: true,
			}),
			queryClient.invalidateQueries({
				queryKey: mcpServerConfigKey(organization, id),
				exact: true,
			}),
			queryClient.invalidateQueries({
				queryKey: mcpServerConfigsKey(organization),
				exact: true,
			}),
			queryClient.invalidateQueries({ queryKey: authorizationKey }),
			queryClient.invalidateQueries({
				predicate: ({ queryKey }) =>
					queryKey[0] === permissionsQueryKey[0] &&
					queryKey[2] === permissionsQueryKey[2] &&
					Array.isArray(queryKey[1]) &&
					queryKey[1].includes(organization),
			}),
		]);
	},
});

export const disconnectMCPServerOAuth2 = (queryClient: QueryClient) => ({
	mutationFn: (id: string) => API.experimental.disconnectMCPServerOAuth2(id),
	onSuccess: async () => {
		await invalidateMCPServerConfigQueries(queryClient);
	},
});

type SetChatUserRoleVariables = {
	chatId: string;
	userId: string;
	role: TypesGen.ChatRole;
};

type SetChatGroupRoleVariables = {
	chatId: string;
	groupId: string;
	role: TypesGen.ChatRole;
};

export const setChatUserRole = (queryClient: QueryClient) => ({
	mutationFn: ({ chatId, userId, role }: SetChatUserRoleVariables) =>
		API.experimental.updateChatACL(chatId, {
			user_roles: { [userId]: role },
		}),
	onSuccess: async (_data: unknown, { chatId }: SetChatUserRoleVariables) => {
		await invalidateChatACL(queryClient, chatId);
	},
});

export const setChatGroupRole = (queryClient: QueryClient) => ({
	mutationFn: ({ chatId, groupId, role }: SetChatGroupRoleVariables) =>
		API.experimental.updateChatACL(chatId, {
			group_roles: { [groupId]: role },
		}),
	onSuccess: async (_data: unknown, { chatId }: SetChatGroupRoleVariables) => {
		await invalidateChatACL(queryClient, chatId);
	},
});
