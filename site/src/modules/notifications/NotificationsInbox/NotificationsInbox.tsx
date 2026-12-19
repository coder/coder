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
	InboxNotification,
	ListInboxNotificationsResponse,
	UpdateInboxNotificationReadStatusResponse,
} from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { InboxPopover } from "./InboxPopover";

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
		onError: (error) => {
			toast.error(getErrorMessage(error, "Error loading more notifications."), {
				description: getErrorDetail(error),
			});
		},
	});

	// Show the result right away, then refetch the authoritative list and count,
	// which also covers notifications that arrived during the request.
	const showAsRead = (
		unreadCount: number,
		markRow: (n: InboxNotification) => InboxNotification,
	) => {
		queryClient.setQueryData<Inbox>(
			inboxNotificationsKey,
			(prev) =>
				prev && {
					...prev,
					unread_count: unreadCount,
					notifications: prev.notifications.map(markRow),
				},
		);
		void refetch();
	};

	const markAllAsReadMutation = useMutation({
		mutationFn: markAllAsRead,
		onSuccess: () => {
			const readAt = new Date().toISOString();
			showAsRead(0, (n) => (n.read_at ? n : { ...n, read_at: readAt }));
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
		onSuccess: (res) =>
			showAsRead(res.unread_count, (n) =>
				n.id === res.notification.id ? res.notification : n,
			),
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
