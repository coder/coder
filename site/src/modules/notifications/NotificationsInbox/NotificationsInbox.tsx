import { useEffect } from "react";
import { useMutation, useQuery, useQueryClient } from "react-query";
import { API } from "#/api/api";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	type Inbox,
	inboxNotifications,
	inboxNotificationsKey,
	loadMoreInboxNotifications,
} from "#/api/queries/notifications";
import type {
	ListInboxNotificationsResponse,
	UpdateInboxNotificationReadStatusResponse,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { InboxPopover } from "./InboxPopover";

// A page requested before mark-all must finish before mark-all snapshots its targets.
const inboxPageScope = { id: "inbox-pages" };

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

	const {
		data: inboxRes,
		error,
		failureCount,
		fetchStatus,
		refetch,
	} = useQuery(inboxNotifications(fetchNotifications));

	// Live cache writes clear isRefetchError but don't reset the REST failure count.
	const refreshFailed =
		inboxRes !== undefined && fetchStatus === "idle" && failureCount > 0;
	useEffect(() => {
		if (!refreshFailed) return;
		const id = toast.error("Unable to refresh inbox notifications.", {
			action: {
				label: "Retry",
				onClick(event) {
					event.preventDefault();
					void refetch({ cancelRefetch: false });
				},
			},
		});
		return () => {
			toast.dismiss(id);
		};
	}, [refreshFailed, refetch]);

	useEffect(() => {
		let reconnecting = false;
		return API.watchInboxNotifications({
			read_status: "unread",
			onStateChange(state) {
				if (state === "retrying") reconnecting = true;
				if (state !== "open" || !reconnecting) return;
				reconnecting = false;
				// React Query otherwise reuses a pending first fetch across the outage.
				if (!queryClient.getQueryData(inboxNotificationsKey)) {
					void queryClient.cancelQueries({
						queryKey: inboxNotificationsKey,
						exact: true,
					});
				}
				void refetch();
			},
			onMessage({ notification, unread_count }) {
				queryClient.setQueryData<Inbox>(inboxNotificationsKey, (prev) => {
					const rows = prev?.notifications ?? [];
					if (rows.some((n) => n.id === notification.id)) return prev;
					return {
						unread_count,
						notifications: [notification, ...rows],
						hasMore: prev?.hasMore ?? false,
					};
				});
			},
			onError(error) {
				console.warn("Error parsing inbox notification:", error);
			},
		}).dispose;
	}, [queryClient, refetch]);

	const {
		mutate: loadMoreNotifications,
		isPending: isLoadingMoreNotifications,
	} = useMutation({
		...loadMoreInboxNotifications(queryClient, fetchNotifications),
		scope: inboxPageScope,
		onError: (error) => {
			toast.error(getErrorMessage(error, "Error loading more notifications."), {
				description: getErrorDetail(error),
			});
		},
	});

	const getInbox = () => queryClient.getQueryData<Inbox>(inboxNotificationsKey);
	const applyReadStatus = (
		before: Inbox | undefined,
		res?: UpdateInboxNotificationReadStatusResponse,
	) => {
		const current = getInbox();
		if (!before || !current) return;
		// Mark-all affects every unread row on the server. Locally, only mark
		// known rows and refetch to reconcile concurrent arrivals and the count.
		const targets = new Set(
			res ? [res.notification.id] : before.notifications.map((n) => n.id),
		);
		const changed = current !== before;
		const readAt = new Date().toISOString();
		queryClient.setQueryData<Inbox>(inboxNotificationsKey, {
			...current,
			unread_count: changed ? current.unread_count : (res?.unread_count ?? 0),
			notifications: current.notifications.map((n) => {
				if (!targets.has(n.id)) return n;
				return res?.notification ?? { ...n, read_at: readAt };
			}),
		});
		if (
			changed ||
			queryClient.isFetching({ queryKey: inboxNotificationsKey, exact: true })
		) {
			void refetch();
		}
	};

	const markAllAsReadMutation = useMutation({
		scope: inboxPageScope,
		mutationFn: async () => {
			// onMutate runs before the scope waits for a pending page.
			const before = getInbox();
			await markAllAsRead();
			return before;
		},
		onSuccess: (before) => applyReadStatus(before),
		onError: (error) => {
			toast.error(
				getErrorMessage(error, "Error on marking all notifications as read."),
				{ description: getErrorDetail(error) },
			);
		},
	});

	const markNotificationAsReadMutation = useMutation({
		mutationFn: markNotificationAsRead,
		onMutate: getInbox,
		onSuccess: (res, _id, before) => applyReadStatus(before, res),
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
