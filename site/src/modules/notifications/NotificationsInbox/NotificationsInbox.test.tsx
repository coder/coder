import { composeStories } from "@storybook/react-vite";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { inboxNotificationsKey } from "#/api/queries/notifications";
import type { ListInboxNotificationsResponse } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import { createDeferred } from "#/testHelpers/deferred";
import { MockNotification, mockApiError } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { mockBrowserStreams } from "#/testHelpers/websockets";
import { NotificationsInbox } from "./NotificationsInbox";
import * as stories from "./NotificationsInbox.stories";

const { Failure } = composeStories(stories);

const mockLive = { ...MockNotification, id: "live" };
const mockMissed = { ...MockNotification, id: "missed" };
const mockPage = Array.from({ length: 25 }, (_, index) => ({
	...MockNotification,
	id: `page-${index}`,
}));

type InboxProps = React.ComponentProps<typeof NotificationsInbox>;

async function renderInbox(notifications = [MockNotification]) {
	const servers = mockBrowserStreams();
	const fetchNotifications = vi
		.fn<InboxProps["fetchNotifications"]>()
		.mockResolvedValue({ notifications, unread_count: notifications.length });
	const markAllAsRead = vi.fn<InboxProps["markAllAsRead"]>();
	const markNotificationAsRead = vi.fn<InboxProps["markNotificationAsRead"]>();
	const { queryClient, unmount } = render(
		<NotificationsInbox
			defaultOpen
			fetchNotifications={fetchNotifications}
			markAllAsRead={markAllAsRead}
			markNotificationAsRead={markNotificationAsRead}
		/>,
	);
	servers[0].publishOpen(new Event("open"));
	const inbox = () =>
		queryClient.getQueryData<ListInboxNotificationsResponse>(
			inboxNotificationsKey,
		);
	const reconnect = async () => {
		vi.useFakeTimers();
		try {
			await act(async () => {
				servers[0].publishClose(new CloseEvent("close"));
				await vi.advanceTimersByTimeAsync(2000);
			});
		} finally {
			vi.useRealTimers();
		}
		await act(async () => servers[1].publishOpen(new Event("open")));
	};
	await screen.findByRole("list", { name: "Notifications" });
	return {
		servers,
		reconnect,
		fetchNotifications,
		markAllAsRead,
		markNotificationAsRead,
		inbox,
		unmount,
	};
}

it("recovers missed notifications without losing live events to a slow refetch or replay", async () => {
	const { servers, reconnect, fetchNotifications, inbox, unmount } =
		await renderInbox();
	const mockOverlap = { ...MockNotification, id: "overlap" };
	const pending = createDeferred<ListInboxNotificationsResponse>();
	fetchNotifications.mockReturnValueOnce(pending.promise);
	await reconnect();
	expect(servers).toHaveLength(2);
	expect(servers[1].url.searchParams.get("read_status")).toBe("unread");
	await act(async () => {
		servers[1].publishJson({ notification: mockOverlap, unread_count: 3 });
		servers[1].publishJson({ notification: mockLive, unread_count: 4 });
		pending.resolve({
			notifications: [mockOverlap, mockMissed, MockNotification],
			unread_count: 3,
		});
	});
	act(() =>
		servers[1].publishJson({ notification: mockOverlap, unread_count: 3 }),
	);
	expect(inbox()?.notifications.map((n) => n.id)).toEqual([
		"live",
		"overlap",
		"missed",
		MockNotification.id,
	]);
	expect(inbox()?.unread_count).toBe(4);
	unmount();
	expect(servers[1].isConnectionOpen).toBe(false);
});

it("retries a failed reconnect refresh without dropping cached notifications", async ({
	onTestFinished,
}) => {
	const user = userEvent.setup();
	const dismiss = vi.spyOn(toast, "dismiss");
	onTestFinished(() => dismiss.mockRestore());
	const { servers, reconnect, fetchNotifications, inbox } = await renderInbox();
	fetchNotifications.mockRejectedValueOnce(new Error("Unavailable"));
	await reconnect();
	const retry = await screen.findByRole("button", { name: "Retry" });
	expect(inbox()?.notifications).toEqual([MockNotification]);
	act(() =>
		servers[1].publishJson({ notification: mockLive, unread_count: 3 }),
	);
	fetchNotifications.mockResolvedValueOnce({
		notifications: [mockLive, mockMissed, MockNotification],
		unread_count: 3,
	});
	await screen.findByRole("button", { name: "Notifications, 3 unread" });
	expect(dismiss).not.toHaveBeenCalled();
	await user.click(retry);
	await waitFor(() =>
		expect(inbox()?.notifications).toContainEqual(mockMissed),
	);
});

it.each(["Mark all as read", "Mark as read"])(
	"reconciles %s when a new notification arrives before the response",
	async (name) => {
		const user = userEvent.setup();
		const {
			servers,
			fetchNotifications,
			markAllAsRead,
			markNotificationAsRead,
			inbox,
		} = await renderInbox();
		const mockRead = {
			...MockNotification,
			read_at: MockNotification.created_at,
		};
		const read = createDeferred<undefined>();
		markAllAsRead.mockReturnValue(read.promise);
		markNotificationAsRead.mockImplementation(async () => {
			await read.promise;
			return { notification: mockRead, unread_count: 0 };
		});
		const refresh = createDeferred<ListInboxNotificationsResponse>();
		fetchNotifications.mockReturnValueOnce(refresh.promise);
		await act(async () => {
			await user.click(screen.getByRole("button", { name }));
			servers[0].publishJson({ notification: mockLive, unread_count: 2 });
			read.resolve(undefined);
		});
		expect(inbox()?.unread_count).toBe(2);
		expect(inbox()?.notifications[0]).toEqual(mockLive);
		expect(inbox()?.notifications[1]).toMatchObject({
			id: MockNotification.id,
			read_at: expect.any(String),
		});
		expect(fetchNotifications).toHaveBeenCalledTimes(2);
		refresh.resolve({ notifications: [mockLive, mockRead], unread_count: 1 });
		await waitFor(() => expect(inbox()?.unread_count).toBe(1));
	},
);

it("marks an in-flight older page read when marking the whole inbox read", async () => {
	const user = userEvent.setup();
	const { fetchNotifications, markAllAsRead, inbox } =
		await renderInbox(mockPage);
	const older = createDeferred<ListInboxNotificationsResponse>();
	fetchNotifications.mockReturnValueOnce(older.promise);
	markAllAsRead.mockResolvedValue(undefined);
	await user.click(screen.getByRole("button", { name: "Load more" }));
	await user.click(screen.getByRole("button", { name: "Mark all as read" }));
	older.resolve({ notifications: [MockNotification], unread_count: 26 });
	await waitFor(() =>
		expect(inbox()?.notifications.at(-1)).toMatchObject({
			id: MockNotification.id,
			read_at: expect.any(String),
		}),
	);
	expect(inbox()?.unread_count).toBe(0);
});

it("keeps the pagination cursor through live arrivals and a reconnect", async () => {
	const user = userEvent.setup();
	const { servers, reconnect, fetchNotifications, inbox } =
		await renderInbox(mockPage);
	const mockOlder = mockPage.map((n) => ({
		...n,
		id: `older-${n.id}`,
		read_at: n.created_at,
	}));
	const older = createDeferred<ListInboxNotificationsResponse>();
	fetchNotifications.mockReturnValueOnce(older.promise);
	act(() =>
		servers[0].publishJson({ notification: mockLive, unread_count: 26 }),
	);
	await screen.findByRole("button", { name: "Notifications, 26 unread" });
	const mockNewest = { ...MockNotification, id: "newest" };
	await act(async () => {
		await user.click(screen.getByRole("button", { name: "Load more" }));
		expect(fetchNotifications).toHaveBeenLastCalledWith("page-24");
		servers[0].publishJson({ notification: mockNewest, unread_count: 27 });
		older.resolve({ notifications: mockOlder, unread_count: 26 });
	});
	expect(inbox()?.unread_count).toBe(27);
	fetchNotifications.mockResolvedValueOnce({
		notifications: [mockNewest, mockLive, ...mockPage.slice(0, 23)],
		unread_count: 27,
	});
	await reconnect();
	expect(inbox()?.notifications.slice(-25)).toEqual(mockOlder);
	fetchNotifications.mockResolvedValueOnce({
		notifications: [],
		unread_count: 27,
	});
	await user.click(screen.getByRole("button", { name: "Load more" }));
	expect(fetchNotifications).toHaveBeenLastCalledWith("older-page-24");
});

it("retries a failed fetch and marks the recovered notification as read", async () => {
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
	await user.click(await screen.findByRole("button", { name: "Mark as read" }));

	expect(fetchNotifications).toHaveBeenCalledTimes(2);
	await waitFor(() =>
		expect(markNotificationAsRead.mock.calls[0]?.[0]).toBe(MockNotification.id),
	);
});
