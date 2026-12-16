import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import * as apiModule from "#/api/api";
import { MockNotifications, mockApiError } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { createMockWebSocket } from "#/testHelpers/websockets";
import { OneWayWebSocket } from "#/utils/OneWayWebSocket";
import * as stories from "./NotificationsInbox.stories";

const { Failure } = composeStories(stories);

describe("NotificationsInbox", () => {
	beforeEach(() => {
		vi.spyOn(apiModule, "watchInboxNotifications").mockImplementation(
			(params) =>
				new OneWayWebSocket({
					apiRoute: "/api/v2/notifications/inbox/watch",
					searchParams: params,
					websocketInit: (url, protocol) => {
						const [socket] = createMockWebSocket(url, protocol);
						return socket;
					},
				}),
		);
	});

	it("retries fetching notifications after an initial load failure", async () => {
		const user = userEvent.setup();
		const fetchNotifications = vi
			.fn()
			.mockRejectedValueOnce(
				mockApiError({ message: "Failed to load notifications" }),
			)
			.mockResolvedValueOnce({
				notifications: MockNotifications,
				unread_count: 2,
			});

		render(
			<Failure
				fetchNotifications={fetchNotifications}
				markAllAsRead={vi.fn()}
				markNotificationAsRead={vi.fn()}
			/>,
		);

		const dialog = await screen.findByRole("dialog", { name: "Inbox" });
		const retryButton = await within(dialog).findByRole("button", {
			name: /retry/i,
		});
		expect(fetchNotifications).toHaveBeenCalledTimes(1);

		await user.click(retryButton);

		const list = await within(dialog).findByRole("list", {
			name: "Notifications",
		});
		expect(within(list).getAllByRole("listitem")).toHaveLength(
			MockNotifications.length,
		);
		await waitFor(() => {
			expect(
				within(dialog).queryByRole("button", { name: /retry/i }),
			).toBeNull();
		});
		expect(fetchNotifications).toHaveBeenCalledTimes(2);
	});
});
