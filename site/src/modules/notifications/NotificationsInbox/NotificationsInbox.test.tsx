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

const fullPage = (prefix: string, day: number) => ({
	unread_count: 25,
	notifications: Array.from({ length: 25 }, (_, i) => ({
		...MockNotification,
		id: `${prefix}${i}`,
		created_at: new Date(Date.UTC(2026, 0, day, 0, 59 - i)).toISOString(),
	})),
});

/** Render an open inbox whose first read returned the given page. */
async function renderInbox(firstPage: ListInboxNotificationsResponse) {
	const servers = mockBrowserStreams();
	const fetchNotifications = vi.fn().mockResolvedValueOnce(firstPage);
	const { queryClient } = render(
		<NotificationsInbox
			defaultOpen
			fetchNotifications={fetchNotifications}
			markAllAsRead={vi.fn().mockResolvedValue(undefined)}
			markNotificationAsRead={vi.fn()}
		/>,
	);
	const inbox = () =>
		queryClient.getQueryData<ListInboxNotificationsResponse>(
			NOTIFICATIONS_QUERY_KEY,
		)?.notifications;
	await waitFor(() => expect(inbox()).toEqual(firstPage.notifications));
	const open = () => act(() => servers[0].publishOpen(new Event("open")));
	return { fetchNotifications, inbox, open, queryClient, servers };
}

describe("NotificationsInbox", () => {
	it("reads the newest page on connection and on each event, and reports an outage", async ({
		onTestFinished,
	}) => {
		const old = fullPage("old", 1);
		const { fetchNotifications, inbox, open, queryClient, servers } =
			await renderInbox(old);
		const settingsKey = [...NOTIFICATIONS_QUERY_KEY, "templates"];
		void queryClient.prefetchQuery({
			queryKey: settingsKey,
			queryFn: () => new Promise(() => {}),
		});
		const gap = fullPage("new", 2);
		fetchNotifications.mockResolvedValueOnce(gap);
		open();
		await waitFor(() => expect(inbox()).toEqual(gap.notifications));

		const live = { ...MockNotification, id: "live" };
		fetchNotifications.mockResolvedValueOnce({
			unread_count: 1,
			notifications: [live],
		});
		act(() => servers[0].publishJson({ notification: live, unread_count: 1 }));
		await waitFor(() => expect(inbox()).toContainEqual(live));
		expect(inbox()).toHaveLength(26);
		// Refreshing the inbox must not cancel other notification queries.
		expect(queryClient.getQueryState(settingsKey)?.fetchStatus).toBe(
			"fetching",
		);

		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		const error = vi.spyOn(toast, "error");
		act(() => {
			servers[0].publishClose(new CloseEvent("close"));
			vi.advanceTimersByTime(30_000);
		});
		expect(error).toHaveBeenCalledExactlyOnceWith(
			"Live notifications are unavailable.",
			expect.anything(),
		);
	});

	it("retries a failed refresh", async ({ onTestFinished }) => {
		const { fetchNotifications, inbox, open } = await renderInbox(
			fullPage("old", 1),
		);
		const gap = fullPage("new", 2);
		fetchNotifications
			.mockRejectedValueOnce(mockApiError({ message: "Bad gateway" }))
			.mockResolvedValueOnce(gap);
		vi.useFakeTimers();
		onTestFinished(() => {
			vi.useRealTimers();
		});
		open();
		await act(() => vi.advanceTimersByTimeAsync(2000));
		expect(inbox()).toEqual(gap.notifications);
	});

	it("redoes a refresh that a write interrupts and keeps paging after a merge", async () => {
		const user = userEvent.setup();
		const old = fullPage("old", 1);
		const { fetchNotifications, inbox, open } = await renderInbox(old);
		const [added] = fullPage("new", 2).notifications;
		fetchNotifications
			.mockReturnValueOnce(new Promise(() => {}))
			.mockResolvedValueOnce({
				...old,
				notifications: [added, ...old.notifications.slice(0, 24)],
			})
			.mockResolvedValue(fullPage("older", 0));
		open();
		await waitFor(() => expect(fetchNotifications).toHaveBeenCalledTimes(2));
		await user.click(screen.getByRole("button", { name: "Mark all as read" }));
		await waitFor(() => expect(inbox()).toHaveLength(26));
		await user.click(screen.getByRole("button", { name: "Load more" }));
		expect(fetchNotifications).toHaveBeenLastCalledWith("old24");
	});

	it("drops an older page when a refresh replaced the list it follows", async () => {
		const user = userEvent.setup();
		const { fetchNotifications, inbox, open } = await renderInbox(
			fullPage("old", 2),
		);
		const gap = fullPage("new", 3);
		const older = createDeferred<typeof gap>();
		fetchNotifications
			.mockReturnValueOnce(older.promise)
			.mockResolvedValue(gap);
		await user.click(screen.getByRole("button", { name: "Load more" }));
		open();
		await waitFor(() => expect(inbox()).toEqual(gap.notifications));
		await act(async () => older.resolve(fullPage("older", 1)));
		expect(inbox()).toEqual(gap.notifications);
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
