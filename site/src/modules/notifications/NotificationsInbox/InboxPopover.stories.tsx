import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";
import { MockNotifications } from "#/testHelpers/entities";
import { InboxPopover } from "./InboxPopover";

const meta: Meta<typeof InboxPopover> = {
	title: "modules/notifications/NotificationsInbox/InboxPopover",
	component: InboxPopover,
	args: {
		defaultOpen: true,
	},
	render: (args) => {
		return (
			<div className="w-full max-w-(--breakpoint-xl) p-6 h-180">
				<header className="flex justify-end">
					<InboxPopover {...args} />
				</header>
			</div>
		);
	},
};

export default meta;
type Story = StoryObj<typeof InboxPopover>;

export const Default: Story = {
	args: {
		unreadCount: 2,
		notifications: MockNotifications.slice(0, 3),
	},
};

export const WithLoadMore: Story = {
	args: {
		unreadCount: 2,
		notifications: MockNotifications.slice(0, 3),
		hasMoreNotifications: true,
	},
};

export const Loading: Story = {
	args: {
		unreadCount: 0,
		notifications: undefined,
	},
};

export const LoadingFailure: Story = {
	args: {
		unreadCount: 0,
		notifications: undefined,
		error: new Error("Failed to load notifications"),
	},
};

export const Empty: Story = {
	args: {
		unreadCount: 0,
		notifications: [],
	},
};

export const OnRetry: Story = {
	args: {
		unreadCount: 0,
		notifications: undefined,
		error: new Error("Failed to load notifications"),
		onRetry: fn(),
	},
	play: async ({ canvasElement, args }) => {
		const body = within(canvasElement.ownerDocument.body);
		const retryButton = body.getByRole("button", { name: /retry/i });
		await userEvent.click(retryButton);
		await expect(args.onRetry).toHaveBeenCalledTimes(1);
	},
	parameters: {
		pixel: { exclude: true },
	},
};

export const OnMarkNotificationAsRead: Story = {
	args: {
		unreadCount: 2,
		notifications: MockNotifications.slice(0, 3),
		onMarkNotificationAsRead: fn(),
	},
	play: async ({ canvasElement, args }) => {
		const body = within(canvasElement.ownerDocument.body);
		const notifications = within(
			body.getByRole("list", { name: "Notifications" }),
		).getAllByRole("listitem");
		const secondNotification = notifications[1];
		await userEvent.click(secondNotification);
		const markButton = within(secondNotification).getByRole("button", {
			name: /mark as read/i,
		});
		await userEvent.click(markButton);
		await expect(args.onMarkNotificationAsRead).toHaveBeenCalledTimes(1);
		await expect(args.onMarkNotificationAsRead).toHaveBeenCalledWith(
			args.notifications?.[1].id,
		);
	},
	parameters: {
		pixel: { exclude: true },
	},
};

export const ShiftTabWrapsFocusIntoView: Story = {
	args: {
		unreadCount: 2,
		// Enough notifications to overflow the popover, so the wrapped-to
		// "Load more" button starts out of view.
		notifications: Array.from({ length: 12 }, (_, i) => ({
			...MockNotifications[i % MockNotifications.length],
			id: `${i}`,
		})),
		hasMoreNotifications: true,
	},
	play: async ({ canvasElement }) => {
		const body = within(canvasElement.ownerDocument.body);
		body.getByRole("button", { name: "Mark all as read" }).focus();
		await userEvent.tab({ shift: true });
	},
};
