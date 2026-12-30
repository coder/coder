import { cn } from "cn";
import { BellIcon } from "lucide-react";
import { Button, type ButtonProps } from "#/components/Button/Button";
import { formatUnreadCount, UnreadBadge } from "./UnreadBadge";

export type InboxButtonVariant = "default" | "mobile";

type InboxButtonProps = ButtonProps & {
	unreadCount: number;
	triggerVariant?: InboxButtonVariant;
};

export const InboxButton: React.FC<InboxButtonProps> = ({
	unreadCount,
	triggerVariant = "default",
	size,
	variant,
	className,
	...props
}) => {
	const isMobileVariant = triggerVariant === "mobile";

	return (
		<Button
			size={size ?? (isMobileVariant ? "icon-md" : "icon-lg")}
			variant={variant ?? (isMobileVariant ? "subtle" : "outline")}
			className={cn(
				"relative",
				isMobileVariant &&
					"md:size-10 md:px-2 md:border md:text-content-primary md:[&>svg]:size-icon-lg md:[&>svg]:p-0.5 md:not-aria-disabled:hover:bg-surface-secondary",
				className,
			)}
			aria-label={
				unreadCount > 0
					? `Notifications, ${formatUnreadCount(unreadCount)} unread`
					: "Notifications"
			}
			{...props}
		>
			<BellIcon />
			{unreadCount > 0 && (
				<UnreadBadge
					count={unreadCount}
					className={cn(
						"[--offset:calc(var(--unread-badge-size)/2)]",
						"absolute top-0 right-0 -mr-(--offset) -mt-(--offset)",
						"origin-center animate-in zoom-in-0 fade-in-0 duration-500",
						"[animation-timing-function:cubic-bezier(0.34,1.36,0.64,1)]",
						isMobileVariant &&
							"[--unread-badge-size:14px] min-w-3.5 h-3.5 px-0.5 text-[8px] top-[3px] left-[calc(50%+3px)] right-auto mr-0 mt-0 md:[--unread-badge-size:18px] md:min-w-(--unread-badge-size) md:h-(--unread-badge-size) md:px-1 md:text-2xs md:top-0 md:right-0 md:-mr-(--offset) md:-mt-(--offset)",
					)}
				/>
			)}
		</Button>
	);
};
