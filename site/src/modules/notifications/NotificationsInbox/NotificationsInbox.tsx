import { useCallback, useEffect, useEffectEvent, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { API } from "#/api/api";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import type {
	ListInboxNotificationsResponse,
	UpdateInboxNotificationReadStatusResponse,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { createStreamNotice } from "#/utils/streamNotice";
import { retryDelay } from "#/utils/webSocketReconnectController";
import { InboxPopover } from "./InboxPopover";

/** Query key for loaded inbox rows, including live rows and "load more" pages. */
export const NOTIFICATIONS_QUERY_KEY = ["notifications"];
const NOTIFICATIONS_LIMIT = 25; // This is hard set in the API

/** Loaded rows, plus whether older pages remain on the server. */
type InboxData = ListInboxNotificationsResponse & { hasMore: boolean };

const withHasMore = (page: ListInboxNotificationsResponse): InboxData => ({
	...page,
	hasMore: page.notifications.length === NOTIFICATIONS_LIMIT,
});

type NotificationsInboxProps = {
	defaultOpen?: boolean;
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
	fetchNotifications,
	markAllAsRead,
	markNotificationAsRead,
}) => {
	const queryClient = useQueryClient();
	// Counts cache writes, so a newest-page read that overlaps one is redone.
	const cacheWrites = useRef(0);

	const {
		data: inboxRes,
		error,
		refetch,
	} = useQuery({
		queryKey: NOTIFICATIONS_QUERY_KEY,
		queryFn: async () => withHasMore(await fetchNotifications()),
	});

	const updateNotificationsCache = useCallback(
		async (callback: (res: InboxData) => InboxData) => {
			cacheWrites.current++;
			await queryClient.cancelQueries({
				queryKey: NOTIFICATIONS_QUERY_KEY,
				exact: true,
			});
			queryClient.setQueryData<InboxData>(NOTIFICATIONS_QUERY_KEY, (prev) => {
				if (!prev) {
					return { notifications: [], unread_count: 0, hasMore: false };
				}
				return callback(prev);
			});
		},
		[queryClient],
	);

	/**
	 * Merge the newest page so "load more" pages survive, or replace the list
	 * when a full page shares no row with it. Returns false if a cache write
	 * overlapped the read, which then needs to run again.
	 */
	const refreshNewestPage = useEffectEvent(async () => {
		const writes = cacheWrites.current;
		const page = await fetchNotifications();
		if (cacheWrites.current !== writes) return false;
		// An older in-flight read, such as the initial query, must not replace this.
		await queryClient.cancelQueries({
			queryKey: NOTIFICATIONS_QUERY_KEY,
			exact: true,
		});
		queryClient.setQueryData<InboxData>(NOTIFICATIONS_QUERY_KEY, (prev) => {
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
		});
		return true;
	});

	useEffect(() => {
		// Missed events are not replayed, so read the newest page on each open.
		// An event or open mid-read may postdate it, so read once more after.
		let reading = false;
		let readAgain = false;
		// Until a read succeeds, do not add live rows. The next page would share
		// one and merge, hiding the missed rows before it.
		let behind = false;
		let failures = 0;
		let retryTimer: ReturnType<typeof setTimeout> | undefined;
		let disposed = false;
		const notice = createStreamNotice("Live notifications are unavailable.");
		const refresh = async () => {
			readAgain = true;
			behind = true;
			if (reading) return;
			reading = true;
			clearTimeout(retryTimer);
			try {
				while (readAgain) {
					readAgain = false;
					const applied = await refreshNewestPage();
					if (!applied) readAgain = true;
				}
				behind = false;
				failures = 0;
				// A retry can succeed over HTTP while the stream is still down.
				if (subscription.state === "open") notice.clear();
			} catch (error) {
				if (disposed) return;
				console.warn("Retrying a failed inbox refresh:", error);
				retryTimer = setTimeout(refresh, retryDelay(++failures));
			} finally {
				reading = false;
			}
		};
		const subscription = API.streams.watchInboxNotifications({
			read_status: "unread",
			onStateChange(state) {
				notice.onStateChange(state);
				if (state === "open") void refresh();
			},
			onMessage({ notification, unread_count }) {
				const prev = queryClient.getQueryData<InboxData>(
					NOTIFICATIONS_QUERY_KEY,
				);
				if (!prev || behind) {
					void refresh();
					return;
				}
				if (prev.notifications.some((n) => n.id === notification.id)) return;
				queryClient.setQueryData<InboxData>(NOTIFICATIONS_QUERY_KEY, {
					...prev,
					unread_count,
					notifications: [notification, ...prev.notifications],
				});
			},
			onError(error) {
				console.warn("Ignored an invalid inbox event:", error);
			},
		});
		return () => {
			disposed = true;
			clearTimeout(retryTimer);
			subscription.dispose();
		};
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
