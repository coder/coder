import type { Meta, StoryObj } from "@storybook/react-vite";
import { useQuery } from "react-query";
import { expect, fn, userEvent, within } from "storybook/test";
import {
	inboxNotifications,
	inboxNotificationsKey,
} from "#/api/queries/notifications";
import { MockNotifications, mockApiError } from "#/testHelpers/entities";
import { mockInboxWatch, withToaster } from "#/testHelpers/storybook";
import { NotificationsInbox } from "./NotificationsInbox";

const meta: Meta<typeof NotificationsInbox> = {
	title: "modules/notifications/NotificationsInbox/NotificationsInbox",
	component: NotificationsInbox,
	beforeEach: mockInboxWatch,
	render: (args) => {
		return (
			<div className="w-full max-w-(--breakpoint-xl) p-6 h-180">
				<header className="flex justify-end">
					<NotificationsInbox {...args} />
				</header>
			</div>
		);
	},
};

export default meta;
type Story = StoryObj<typeof NotificationsInbox>;

export const Default: Story = {
	args: {
		defaultOpen: true,
		fetchNotifications: fn(async () => ({
			notifications: MockNotifications,
			unread_count: 2,
		})),
	},
};

export const Failure: Story = {
	args: {
		defaultOpen: true,
		fetchNotifications: fn(() => {
			throw mockApiError({
				message: "Failed to load notifications",
			});
		}),
	},
};

/** A failed background refresh preserves cached notifications and offers a retry. */
export const RefreshFailure: Story = {
	...Failure,
	parameters: {
		queries: [
			{
				key: inboxNotificationsKey,
				data: {
					notifications: MockNotifications,
					unread_count: 2,
					hasMore: false,
				},
			},
		],
	},
	decorators: [
		withToaster,
		(Story, { args }) => {
			useQuery({
				...inboxNotifications(args.fetchNotifications),
				refetchOnMount: "always",
			});
			return <Story />;
		},
	],
};

export const MarkAllAsRead: Story = {
	args: {
		defaultOpen: true,
		fetchNotifications: fn(async () => ({
			notifications: MockNotifications,
			unread_count: 2,
		})),
		markAllAsRead: fn(),
	},
	play: async ({ canvasElement }) => {
		const body = within(canvasElement.ownerDocument.body);
		let unreads = await body.findAllByText(/unread/i);
		await expect(unreads).toHaveLength(2);
		const markAllAsReadButton = body.getByRole("button", {
			name: /mark all as read/i,
		});

		await userEvent.click(markAllAsReadButton);
		unreads = body.queryAllByText(/unread/i);
		await expect(unreads).toHaveLength(0);
	},
};

export const MarkAllAsReadFailure: Story = {
	decorators: [withToaster],
	args: {
		defaultOpen: true,
		fetchNotifications: fn(async () => ({
			notifications: MockNotifications,
			unread_count: 2,
		})),
		markAllAsRead: fn(async () => {
			throw mockApiError({
				message: "Failed to mark all notifications as read",
			});
		}),
	},
	play: async ({ canvasElement }) => {
		const body = within(canvasElement.ownerDocument.body);
		const markAllAsReadButton = body.getByRole("button", {
			name: /mark all as read/i,
		});
		await userEvent.click(markAllAsReadButton);
		await body.findByText("Failed to mark all notifications as read");
	},
};

export const MarkNotificationAsRead: Story = {
	args: {
		defaultOpen: true,
		fetchNotifications: fn(async () => ({
			notifications: MockNotifications,
			unread_count: 2,
		})),
		markNotificationAsRead: fn(async () => ({
			unread_count: 1,
			notification: {
				...MockNotifications[1],
				read_at: new Date().toISOString(),
			},
		})),
	},
	play: async ({ canvasElement }) => {
		const body = within(canvasElement.ownerDocument.body);
		const notifications = within(
			await body.findByRole("list", { name: "Notifications" }),
		).getAllByRole("listitem");
		const secondNotification = notifications[1];
		within(secondNotification).getByText(/unread/i);

		await userEvent.click(secondNotification);
		const markButton = within(secondNotification).getByRole("button", {
			name: /mark as read/i,
		});
		await userEvent.click(markButton);
		await expect(within(secondNotification).queryByText(/unread/i)).toBeNull();
	},
};

export const MarkNotificationAsReadFailure: Story = {
	decorators: [withToaster],
	args: {
		defaultOpen: true,
		fetchNotifications: fn(async () => ({
			notifications: MockNotifications,
			unread_count: 2,
		})),
		markNotificationAsRead: fn(() => {
			throw mockApiError({ message: "Failed to mark notification as read" });
		}),
	},
	play: async ({ canvasElement }) => {
		const body = within(canvasElement.ownerDocument.body);
		const notifications = within(
			await body.findByRole("list", { name: "Notifications" }),
		).getAllByRole("listitem");
		const secondNotification = notifications[1];
		await userEvent.click(secondNotification);
		const markButton = within(secondNotification).getByRole("button", {
			name: /mark as read/i,
		});
		await userEvent.click(markButton);
		await body.findByText("Failed to mark notification as read");
	},
};
