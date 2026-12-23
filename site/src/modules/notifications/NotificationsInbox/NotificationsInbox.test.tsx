import { composeStories } from "@storybook/react-vite";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ListInboxNotificationsResponse } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { createDeferred } from "#/testHelpers/deferred";
import { MockNotification, mockApiError } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import {
	NOTIFICATIONS_QUERY_KEY,
	NotificationsInbox,
} from "./NotificationsInbox";
import * as stories from "./NotificationsInbox.stories";

const { Failure } = composeStories(stories);

describe("NotificationsInbox", () => {
	it("merges live unread notifications and refreshes the newest page after each connection", async ({
		onTestFinished,
	}) => {
		const servers = mockBrowserStreams();
		const fetchNotifications = vi.fn().mockResolvedValue({
			notifications: [MockNotification],
			unread_count: 1,
		});
		const { queryClient } = render(
			<NotificationsInbox
				defaultOpen
				fetchNotifications={fetchNotifications}
				markAllAsRead={vi.fn()}
				markNotificationAsRead={vi.fn()}
			/>,
		);
		await waitFor(() => expect(fetchNotifications).toHaveBeenCalledOnce());
		expect(servers[0].url.searchParams.get("read_status")).toBe("unread");
		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const settingsKey = [...NOTIFICATIONS_QUERY_KEY, "templates"];
		void queryClient.prefetchQuery({
			queryKey: settingsKey,
			queryFn: () => new Promise(() => {}),
		});
		await act(async () => {
			servers[0].publishOpen(new Event("open"));
			await vi.advanceTimersByTimeAsync(0);
		});
		expect(fetchNotifications).toHaveBeenCalledTimes(2);
		// Refreshing the inbox must not cancel other notification queries.
		expect(queryClient.getQueryState(settingsKey)?.fetchStatus).toBe(
			"fetching",
		);

		const live = {
			...MockNotification,
			id: "live",
			created_at: new Date().toISOString(),
		};
		act(() => {
			servers[0].publishJson({ notification: live, unread_count: 2 });
			servers[0].publishJson({ notification: live, unread_count: 2 });
		});
		expect(
			queryClient.getQueryData<ListInboxNotificationsResponse>(
				NOTIFICATIONS_QUERY_KEY,
			),
		).toEqual({
			notifications: [live, MockNotification],
			unread_count: 2,
			hasMore: false,
		});

		await act(async () => {
			servers[0].publishClose(new CloseEvent("close"));
			await vi.advanceTimersByTimeAsync(2000);
			servers[1].publishOpen(new Event("open"));
			await vi.advanceTimersByTimeAsync(0);
		});
		expect(fetchNotifications).toHaveBeenCalledTimes(3);
		// The refreshed page lacks the live row, which the merge keeps.
		expect(
			queryClient.getQueryData<ListInboxNotificationsResponse>(
				NOTIFICATIONS_QUERY_KEY,
			)?.notifications,
		).toEqual([live, MockNotification]);
	});

	const fullPage = (prefix: string, day: number) => ({
		unread_count: 25,
		notifications: Array.from({ length: 25 }, (_, i) => ({
			...MockNotification,
			id: `${prefix}${i}`,
			created_at: new Date(Date.UTC(2026, 0, day, 0, 59 - i)).toISOString(),
		})),
	});

	it("redoes a refresh that overlaps a write and keeps paging after a merge", async () => {
		const servers = mockBrowserStreams();
		const user = userEvent.setup();
		const old = fullPage("old", 1);
		const gap = fullPage("new", 2);
		const stale = createDeferred<typeof gap>();
		const fetchNotifications = vi
			.fn()
			.mockResolvedValueOnce(old)
			.mockReturnValueOnce(stale.promise)
			.mockResolvedValueOnce({
				...old,
				notifications: [gap.notifications[0], ...old.notifications],
			})
			.mockResolvedValue(fullPage("older", 0));
		const { queryClient } = render(
			<NotificationsInbox
				defaultOpen
				fetchNotifications={fetchNotifications}
				markAllAsRead={vi.fn().mockResolvedValue(undefined)}
				markNotificationAsRead={vi.fn()}
			/>,
		);
		const markAll = await screen.findByRole("button", {
			name: "Mark all as read",
		});
		act(() => servers[0].publishOpen(new Event("open")));
		await user.click(markAll);
		await act(async () => stale.resolve(gap));

		await waitFor(() => expect(fetchNotifications).toHaveBeenCalledTimes(3));
		await waitFor(() =>
			expect(
				queryClient.getQueryData<ListInboxNotificationsResponse>(
					NOTIFICATIONS_QUERY_KEY,
				)?.notifications,
			).toHaveLength(26),
		);
		await user.click(screen.getByRole("button", { name: "Load more" }));
		expect(fetchNotifications).toHaveBeenLastCalledWith("old24");
	});

	it("drops an older page when a refresh replaced the list it follows", async () => {
		const servers = mockBrowserStreams();
		const user = userEvent.setup();
		const gap = fullPage("new", 3);
		const older = createDeferred<typeof gap>();
		const fetchNotifications = vi
			.fn()
			.mockResolvedValueOnce(fullPage("old", 2))
			.mockReturnValueOnce(older.promise)
			.mockResolvedValue(gap);
		const { queryClient } = render(
			<NotificationsInbox
				defaultOpen
				fetchNotifications={fetchNotifications}
				markAllAsRead={vi.fn()}
				markNotificationAsRead={vi.fn()}
			/>,
		);
		await user.click(await screen.findByRole("button", { name: "Load more" }));
		act(() => servers[0].publishOpen(new Event("open")));
		const replaced = { ...gap, hasMore: true };
		await waitFor(() =>
			expect(queryClient.getQueryData(NOTIFICATIONS_QUERY_KEY)).toEqual(
				replaced,
			),
		);
		await act(async () => older.resolve(fullPage("older", 1)));
		expect(queryClient.getQueryData(NOTIFICATIONS_QUERY_KEY)).toEqual(replaced);
	});

	it("retries a failed refresh and recovers events that arrived meanwhile", async ({
		onTestFinished,
	}) => {
		const servers = mockBrowserStreams();
		const old = fullPage("old", 1);
		const gap = fullPage("new", 2);
		const [live] = gap.notifications;
		const fetchNotifications = vi
			.fn()
			.mockResolvedValueOnce(old)
			.mockRejectedValueOnce(mockApiError({ message: "Bad gateway" }))
			.mockRejectedValueOnce(mockApiError({ message: "Bad gateway" }))
			.mockResolvedValue(gap);
		const { queryClient } = render(
			<NotificationsInbox
				fetchNotifications={fetchNotifications}
				markAllAsRead={vi.fn()}
				markNotificationAsRead={vi.fn()}
			/>,
		);
		await waitFor(() =>
			expect(queryClient.getQueryData(NOTIFICATIONS_QUERY_KEY)).toBeDefined(),
		);
		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		await act(async () => {
			servers[0].publishOpen(new Event("open"));
			await vi.advanceTimersByTimeAsync(0);
			servers[0].publishJson({ notification: live, unread_count: 25 });
			await vi.advanceTimersByTimeAsync(0);
		});
		expect(queryClient.getQueryData(NOTIFICATIONS_QUERY_KEY)).toEqual({
			...old,
			hasMore: true,
		});
		const error = vi.spyOn(toast, "error");
		await act(() => vi.advanceTimersByTimeAsync(30_000));
		expect(queryClient.getQueryData(NOTIFICATIONS_QUERY_KEY)).toEqual({
			...gap,
			hasMore: true,
		});
		expect(error).not.toHaveBeenCalled();

		// The read succeeds after the drop, but live updates are still missing.
		fetchNotifications.mockRejectedValueOnce(
			mockApiError({ message: "Bad gateway" }),
		);
		await act(async () => {
			servers[0].publishClose(new CloseEvent("close"));
			await vi.advanceTimersByTimeAsync(3000);
			servers[1].publishOpen(new Event("open"));
			await vi.advanceTimersByTimeAsync(0);
			servers[1].publishClose(new CloseEvent("close"));
			await vi.advanceTimersByTimeAsync(30_000);
		});
		expect(error).toHaveBeenCalledExactlyOnceWith(
			"Live notifications are unavailable.",
			expect.anything(),
		);
	});

	it("retries a failed fetch and marks the recovered notification as read", async () => {
		mockBrowserStreams();
		const user = userEvent.setup();
		const fetchNotifications = vi
			.fn()
			.mockRejectedValueOnce(
				mockApiError({ message: "Failed to load notifications" }),
			)
			.mockResolvedValueOnce({
				notifications: [MockNotification],
				unread_count: 1,
			});
		const markNotificationAsRead = vi.fn().mockResolvedValue({
			notification: {
				...MockNotification,
				read_at: MockNotification.created_at,
			},
			unread_count: 0,
		});
		render(
			<Failure
				fetchNotifications={fetchNotifications}
				markAllAsRead={vi.fn()}
				markNotificationAsRead={markNotificationAsRead}
			/>,
		);

		const retry = await screen.findByRole("button", { name: /retry/i });
		expect(fetchNotifications).toHaveBeenCalledTimes(1);
		await user.click(retry);
		const markAsRead = await screen.findByRole("button", {
			name: "Mark as read",
		});
		expect(fetchNotifications).toHaveBeenCalledTimes(2);
		await user.click(markAsRead);

		await waitFor(() =>
			expect(markNotificationAsRead.mock.calls[0]?.[0]).toBe(
				MockNotification.id,
			),
		);
	});
});
