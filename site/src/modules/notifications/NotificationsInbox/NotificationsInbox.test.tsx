import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MockNotification, mockApiError } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./NotificationsInbox.stories";

const { Failure } = composeStories(stories);

describe("NotificationsInbox", () => {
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
		await user.click(
			await screen.findByRole("button", { name: "Mark as read" }),
		);

		expect(fetchNotifications).toHaveBeenCalledTimes(2);
		await waitFor(() =>
			expect(markNotificationAsRead.mock.calls[0]?.[0]).toBe(
				MockNotification.id,
			),
		);
	});
});
