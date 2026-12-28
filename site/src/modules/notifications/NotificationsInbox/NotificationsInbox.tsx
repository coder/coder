import { useEffect } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { API } from "#/api/api";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import type {
	ListInboxNotificationsResponse,
	UpdateInboxNotificationReadStatusResponse,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { createStreamNotice } from "#/utils/streamNotice";
import type { InboxButtonVariant } from "./InboxButton";
import { InboxPopover } from "./InboxPopover";

/** Query key for loaded inbox rows, including live rows and "load more" pages. */
export const NOTIFICATIONS_QUERY_KEY = ["notifications"];
const NOTIFICATIONS_LIMIT = 25; // This is hard set in the API

/** Loaded rows, plus whether older pages remain on the server. */
type InboxData = ListInboxNotificationsResponse & { hasMore: boolean };

/** Matches only the inbox list, not other queries under the same prefix. */
const inboxFilter = { queryKey: NOTIFICATIONS_QUERY_KEY, exact: true };

const withHasMore = (page: ListInboxNotificationsResponse): InboxData => ({
	...page,
	hasMore: page.notifications.length === NOTIFICATIONS_LIMIT,
});

/**
 * Keep "load more" pages when the newest page connects to them. A full page
 * that shares no row may follow a gap, so it replaces the list.
 */
function mergeNewestPage(
	prev: InboxData | undefined,
	page: ListInboxNotificationsResponse,
): InboxData {
	const fresh = new Set(page.notifications.map((n) => n.id));
	const connected = prev?.notifications.some((n) => fresh.has(n.id));
	if (!prev || (!connected && fresh.size === NOTIFICATIONS_LIMIT)) {
		return withHasMore(page);
	}
	const notifications = [
		...page.notifications,
		...prev.notifications.filter((n) => !fresh.has(n.id)),
	].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
	return { ...prev, unread_count: page.unread_count, notifications };
}

type NotificationsInboxProps = {
	defaultOpen?: boolean;
	triggerVariant?: InboxButtonVariant;
	fetchNotifications: (
		startingBeforeId?: string,
	) => Promise<ListInboxNotificationsResponse>;
	markAllAsRead: () => Promise<void>;
	markNotificationAsRead: (
		notificationId: string,
	) => Promise<UpdateInboxNotificationReadStatusResponse>;
};

export const NotificationsInbox: React.FC<NotificationsInboxProps> = ({
	defaultOpen,
	triggerVariant,
	fetchNotifications,
	markAllAsRead,
	markNotificationAsRead,
}) => {
	const queryClient = useQueryClient();
	const {
		data: inboxRes,
		error,
		refetch,
	} = useQuery({
		queryKey: NOTIFICATIONS_QUERY_KEY,
		queryFn: async () => {
			const page = await fetchNotifications();
			return mergeNewestPage(
				queryClient.getQueryData(NOTIFICATIONS_QUERY_KEY),
				page,
			);
		},
		// A failed first load shows a Retry button. Later reads retry on their own.
		retry: () =>
			queryClient.getQueryData(NOTIFICATIONS_QUERY_KEY) !== undefined,
	});

	const updateNotificationsCache = async (
		callback: (res: InboxData) => InboxData,
	) => {
		const interrupted = queryClient.isFetching(inboxFilter) > 0;
		await queryClient.cancelQueries(inboxFilter);
		queryClient.setQueryData<InboxData>(
			NOTIFICATIONS_QUERY_KEY,
			(prev) => prev && callback(prev),
		);
		if (interrupted) await queryClient.invalidateQueries(inboxFilter);
	};

	useEffect(() => {
		const notice = createStreamNotice("Live notifications are unavailable.");
		// Missed events are not replayed, so opens and events both read the newest
		// page. Cancel first because a read already in flight may predate them.
		const refresh = async () => {
			await queryClient.cancelQueries(inboxFilter);
			await queryClient.invalidateQueries(inboxFilter);
		};
		return API.streams.watchInboxNotifications({
			read_status: "unread",
			onStateChange(state) {
				notice.onStateChange(state);
				if (state === "open") {
					notice.clear();
					void refresh();
				}
			},
			onMessage: () => void refresh(),
			onError(error) {
				console.warn("Ignored an invalid inbox event:", error);
			},
		}).dispose;
	}, [queryClient]);

	const {
		mutate: loadMoreNotifications,
		isPending: isLoadingMoreNotifications,
	} = useMutation({
		mutationFn: async () => {
			if (!inboxRes || inboxRes.notifications.length === 0) {
				return;
			}
			const lastNotification =
				inboxRes.notifications[inboxRes.notifications.length - 1];
			const newRes = await fetchNotifications(lastNotification.id);
			updateNotificationsCache((prev) => {
				// A refresh replaced the list, so this page no longer follows it.
				if (prev.notifications.at(-1)?.id !== lastNotification.id) return prev;
				return {
					unread_count: newRes.unread_count,
					notifications: [...prev.notifications, ...newRes.notifications],
					hasMore: withHasMore(newRes).hasMore,
				};
			});
		},
		onError: (error) => {
			toast.error(getErrorMessage(error, "Error loading more notifications."), {
				description: getErrorDetail(error),
			});
		},
	});

	const markAllAsReadMutation = useMutation({
		mutationFn: markAllAsRead,
		onSuccess: () => {
			updateNotificationsCache((prev) => {
				return {
					...prev,
					unread_count: 0,
					notifications: prev.notifications.map((n) => ({
						...n,
						read_at: new Date().toISOString(),
					})),
				};
			});
		},
		onError: (error) => {
			toast.error(
				getErrorMessage(error, "Error on marking all notifications as read."),
				{ description: getErrorDetail(error) },
			);
		},
	});

	const markNotificationAsReadMutation = useMutation({
		mutationFn: markNotificationAsRead,
		onSuccess: (res) => {
			updateNotificationsCache((prev) => {
				return {
					...prev,
					unread_count: res.unread_count,
					notifications: prev.notifications.map((n) => {
						if (n.id !== res.notification.id) {
							return n;
						}
						return res.notification;
					}),
				};
			});
		},
		onError: (error) => {
			toast.error(
				getErrorMessage(error, "Error on marking notification as read."),
				{ description: getErrorDetail(error) },
			);
		},
	});

	return (
		<InboxPopover
			defaultOpen={defaultOpen}
			triggerVariant={triggerVariant}
			notifications={inboxRes?.notifications}
			unreadCount={inboxRes?.unread_count ?? 0}
			error={error}
			isLoadingMoreNotifications={isLoadingMoreNotifications}
			hasMoreNotifications={inboxRes?.hasMore ?? false}
			onRetry={refetch}
			onMarkAllAsRead={markAllAsReadMutation.mutate}
			onMarkNotificationAsRead={markNotificationAsReadMutation.mutate}
			onLoadMoreNotifications={loadMoreNotifications}
		/>
	);
};
