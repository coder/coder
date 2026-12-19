import uniqBy from "lodash/uniqBy";
import {
	type QueryClient,
	queryOptions,
	type UseMutationOptions,
} from "react-query";
import { API } from "#/api/api";
import type {
	ListInboxNotificationsResponse,
	NotificationPreference,
	NotificationTemplate,
	UpdateNotificationTemplateMethod,
	UpdateUserNotificationPreferences,
} from "#/api/typesGenerated";

/** Latest inbox page, live notifications and previously loaded older pages. */
export const inboxNotificationsKey = ["notifications"] as const;

const inboxPageSize = 25;

/** Pagination follows the server page size, independent of prepended live rows. */
export type Inbox = ListInboxNotificationsResponse & { hasMore: boolean };

function reconcileInboxPage(
	page: ListInboxNotificationsResponse,
	current: Inbox | undefined,
	firstId: string | undefined,
): Inbox {
	const full = page.notifications.length === inboxPageSize;
	if (!current) return { ...page, hasMore: full };

	// New events prepend to the cache while the request is in flight.
	const rows = current.notifications;
	const start = rows.findIndex((n) => n.id === firstId);
	const live = start === -1 ? rows : rows.slice(0, start);
	// Retain older pages only if the refreshed page reaches them.
	const lastId = page.notifications.at(-1)?.id;
	const end = rows.findIndex((n) => n.id === lastId);
	const keepTail = full && end >= live.length;
	const tail = keepTail ? rows.slice(end + 1) : [];
	return {
		unread_count: live.length ? current.unread_count : page.unread_count,
		notifications: uniqBy(
			[...live, ...page.notifications, ...tail],
			(n) => n.id,
		),
		hasMore: keepTail ? current.hasMore : full,
	};
}

/** Refresh the first page without overwriting concurrent inbox events. */
export const inboxNotifications = (
	fetchNotifications: typeof API.getInboxNotifications,
) =>
	queryOptions({
		queryKey: inboxNotificationsKey,
		queryFn: async ({ client, queryKey }) => {
			const firstId =
				client.getQueryData<Inbox>(queryKey)?.notifications[0]?.id;
			const page = await fetchNotifications();
			return reconcileInboxPage(
				page,
				client.getQueryData<Inbox>(queryKey),
				firstId,
			);
		},
	});

/** Append older notifications only while the original cursor is still current. */
export const loadMoreInboxNotifications = (
	queryClient: QueryClient,
	fetchNotifications: typeof API.getInboxNotifications,
) => ({
	mutationFn: async () => {
		const before = queryClient.getQueryData<Inbox>(inboxNotificationsKey);
		const lastId = before?.notifications.at(-1)?.id;
		if (!lastId) return;
		const page = await fetchNotifications(lastId);
		queryClient.setQueryData<Inbox>(inboxNotificationsKey, (prev) => {
			if (!prev || prev.notifications.at(-1)?.id !== lastId) return prev;
			return {
				unread_count: prev === before ? page.unread_count : prev.unread_count,
				notifications: uniqBy(
					[...prev.notifications, ...page.notifications],
					(n) => n.id,
				),
				hasMore: page.notifications.length === inboxPageSize,
			};
		});
	},
});

export const userNotificationPreferencesKey = (userId: string) => [
	"users",
	userId,
	"notifications",
	"preferences",
];

export const userNotificationPreferences = (userId: string) => {
	return {
		queryKey: userNotificationPreferencesKey(userId),
		queryFn: () => API.getUserNotificationPreferences(userId),
	};
};

export const updateUserNotificationPreferences = (
	userId: string,
	queryClient: QueryClient,
) => {
	return {
		mutationFn: (req) => {
			return API.putUserNotificationPreferences(userId, req);
		},
		onMutate: (data) => {
			queryClient.setQueryData(
				userNotificationPreferencesKey(userId),
				Object.entries(data.template_disabled_map).map(
					([id, disabled]) =>
						({
							id,
							disabled,
							updated_at: new Date().toISOString(),
						}) satisfies NotificationPreference,
				),
			);
		},
	} satisfies UseMutationOptions<
		NotificationPreference[],
		unknown,
		UpdateUserNotificationPreferences
	>;
};

export const systemNotificationTemplatesKey = [
	"notifications",
	"templates",
	"system",
];

export const systemNotificationTemplates = () => {
	return {
		queryKey: systemNotificationTemplatesKey,
		queryFn: () => API.getSystemNotificationTemplates(),
	};
};

export const customNotificationTemplatesKey = [
	"notifications",
	"templates",
	"custom",
];

export const customNotificationTemplates = () => {
	return {
		queryKey: customNotificationTemplatesKey,
		queryFn: () => API.getCustomNotificationTemplates(),
	};
};

export function selectTemplatesByGroup(
	data: NotificationTemplate[],
): Record<string, NotificationTemplate[]> {
	const grouped: Record<string, NotificationTemplate[]> = {};
	for (const template of data) {
		if (!grouped[template.group]) {
			grouped[template.group] = [];
		}
		grouped[template.group].push(template);
	}

	// Sort groups by name, and sort templates within each group
	const sortedGroups = Object.keys(grouped).sort((a, b) => a.localeCompare(b));
	const sortedGrouped: Record<string, NotificationTemplate[]> = {};
	for (const group of sortedGroups) {
		sortedGrouped[group] = grouped[group].sort((a, b) =>
			a.name.localeCompare(b.name),
		);
	}

	return sortedGrouped;
}

export const notificationDispatchMethodsKey = [
	"notifications",
	"dispatchMethods",
];

export const notificationDispatchMethods = () => {
	return {
		staleTime: Number.POSITIVE_INFINITY,
		queryKey: notificationDispatchMethodsKey,
		queryFn: () => API.getNotificationDispatchMethods(),
	};
};

export const updateNotificationTemplateMethod = (
	templateId: string,
	queryClient: QueryClient,
) => {
	return {
		mutationFn: (req: UpdateNotificationTemplateMethod) =>
			API.updateNotificationTemplateMethod(templateId, req),
		onMutate: (data) => {
			const keys = [
				systemNotificationTemplatesKey,
				customNotificationTemplatesKey,
			];

			for (const key of keys) {
				const prev = queryClient.getQueryData<NotificationTemplate[]>(key);
				if (!prev) {
					continue;
				}

				queryClient.setQueryData(
					key,
					prev.map((tpl) =>
						tpl.id === templateId ? { ...tpl, method: data.method } : tpl,
					),
				);
			}
		},
	} satisfies UseMutationOptions<
		void,
		unknown,
		UpdateNotificationTemplateMethod
	>;
};

export const disableNotification = (
	userId: string,
	queryClient: QueryClient,
) => {
	return {
		mutationFn: async (templateId: string) => {
			const result = await API.putUserNotificationPreferences(userId, {
				template_disabled_map: {
					[templateId]: true,
				},
			});
			return result;
		},
		onSuccess: (data) => {
			queryClient.setQueryData(userNotificationPreferencesKey(userId), data);
		},
	} satisfies UseMutationOptions<NotificationPreference[], unknown, string>;
};
