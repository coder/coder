import { cn } from "cn";
import { RefreshCwIcon, SettingsIcon } from "lucide-react";
import { useId, useState } from "react";
import { Link as RouterLink } from "react-router";
import type { InboxNotification } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import { ScrollArea } from "#/components/ScrollArea/ScrollArea";
import { Spinner } from "#/components/Spinner/Spinner";
import { InboxButton, type InboxButtonVariant } from "./InboxButton";
import { InboxItem } from "./InboxItem";
import { UnreadBadge } from "./UnreadBadge";

type InboxPopoverProps = {
	notifications: readonly InboxNotification[] | undefined;
	unreadCount: number;
	error: unknown;
	isLoadingMoreNotifications: boolean;
	hasMoreNotifications: boolean;
	onRetry: () => void;
	onMarkAllAsRead: () => void;
	onMarkNotificationAsRead: (notificationId: string) => void;
	onLoadMoreNotifications: () => void;
	defaultOpen?: boolean;
	triggerVariant?: InboxButtonVariant;
};

// Tab and Shift+Tab wrap around the popover without scrolling, which can leave
// the newly focused item out of view. Skip pointer focus: scrolling on
// mousedown can move the target and drop the click.
const scrollKeyboardFocusIntoView = (event: React.FocusEvent) => {
	if (event.target.matches(":focus-visible")) {
		event.target.scrollIntoView({ block: "nearest" });
	}
};

export const InboxPopover: React.FC<InboxPopoverProps> = ({
	defaultOpen,
	triggerVariant,
	unreadCount,
	notifications,
	error,
	isLoadingMoreNotifications,
	hasMoreNotifications,
	onRetry,
	onMarkAllAsRead,
	onMarkNotificationAsRead,
	onLoadMoreNotifications,
}) => {
	const [isOpen, setIsOpen] = useState(defaultOpen);
	const titleId = useId();

	return (
		<Popover open={isOpen} onOpenChange={setIsOpen}>
			<PopoverTrigger asChild>
				<InboxButton
					unreadCount={unreadCount}
					triggerVariant={triggerVariant}
				/>
			</PopoverTrigger>
			<PopoverContent
				className="w-(--radix-popper-available-width) max-w-116.5"
				align="end"
				aria-labelledby={titleId}
				onFocus={scrollKeyboardFocusIntoView}
			>
				{/*
				 * data-radix-scroll-area-viewport is used to set the max-height of the ScrollArea
				 * https://github.com/shadcn-ui/ui/issues/542#issuecomment-2339361283
				 */}
				<ScrollArea
					// Keep focused items clear of the sticky header.
					viewportClassName="[@media(min-height:30rem)]:scroll-pt-15"
					// Subtract the popover's top and bottom borders so it doesn't scroll too.
					className="*:data-radix-scroll-area-viewport:max-h-[calc(var(--radix-popover-content-available-height)-2px)]"
				>
					<div
						className={cn([
							"flex items-center justify-between p-3 border-b",
							"bg-surface-primary rounded-t",
							// On short or zoomed viewports a sticky header would leave
							// no room for the list and cover focused items.
							"[@media(min-height:30rem)]:sticky [@media(min-height:30rem)]:top-0 [@media(min-height:30rem)]:z-10",
						])}
					>
						<div className="flex items-center gap-2">
							<h2 id={titleId} className="m-0 text-xl font-semibold">
								Inbox
							</h2>
							{unreadCount > 0 && <UnreadBadge count={unreadCount} />}
						</div>

						<div className="flex justify-end gap-1">
							<Button
								variant="subtle"
								size="sm"
								disabled={!(notifications && notifications.length > 0)}
								onClick={onMarkAllAsRead}
							>
								Mark all as read
							</Button>
							<Button variant="outline" size="icon" asChild>
								<RouterLink
									to="/settings/notifications"
									onClick={() => setIsOpen(false)}
								>
									<SettingsIcon />
									<span className="sr-only">Notification settings</span>
								</RouterLink>
							</Button>
						</div>
					</div>

					{notifications ? (
						notifications.length > 0 ? (
							<>
								<div
									role="list"
									aria-label="Notifications"
									className={cn([
										"[&>[role=listitem]:not(:last-child)]:border-b",
										hasMoreNotifications && "border-b",
									])}
								>
									{notifications.map((notification) => (
										<InboxItem
											key={notification.id}
											notification={notification}
											onMarkNotificationAsRead={onMarkNotificationAsRead}
										/>
									))}
								</div>
								{hasMoreNotifications && (
									<Button
										variant="subtle"
										size="sm"
										disabled={isLoadingMoreNotifications}
										onClick={onLoadMoreNotifications}
										className="w-full"
									>
										<Spinner loading={isLoadingMoreNotifications} size="sm" />
										Load more
									</Button>
								)}
							</>
						) : (
							<div className="p-6 flex items-center justify-center min-h-48">
								<div className="text-sm text-center flex flex-col">
									<span className="font-medium">No notifications</span>
									<span className="text-xs text-content-secondary">
										New notifications will be displayed here.
									</span>
								</div>
							</div>
						)
					) : error === undefined ? (
						<div className="p-6 flex items-center justify-center min-h-48">
							<Spinner loading />
							<span className="sr-only">Loading notifications...</span>
						</div>
					) : (
						<div className="p-6 flex items-center justify-center min-h-48">
							<div className="text-sm text-center flex flex-col">
								<span className="font-medium">Error loading notifications</span>
								<span className="text-xs text-content-secondary">
									Click on the button below to retry
								</span>
								<div className="mt-3">
									<Button size="sm" variant="outline" onClick={onRetry}>
										<RefreshCwIcon />
										Retry
									</Button>
								</div>
							</div>
						</div>
					)}
				</ScrollArea>
			</PopoverContent>
		</Popover>
	);
};
