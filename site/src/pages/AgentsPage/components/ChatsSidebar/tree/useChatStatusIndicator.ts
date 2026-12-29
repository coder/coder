import { useEffect, useState } from "react";
import type { ChatStatus } from "#/api/typesGenerated";
import { getChatStatusDisplay } from "./statusConfig";

// Keeps the spinner briefly after a turn so it doesn't flicker with the unread dot.
const WORKING_SETTLE_MS = 1500;

/** What the status slot and unread dot of a sidebar chat row show. */
type ChatStatusIndicator = ReturnType<typeof getChatStatusDisplay> & {
	/** Whether the row is announced and marked as unread. */
	isUnread: boolean;
	/** Whether the unread dot replaces the status icon in the left slot. */
	showUnreadDotAsStatus: boolean;
	/** Whether the unread dot shows at the end of the row instead. */
	showTrailingUnreadDot: boolean;
};

/**
 * Resolves a chat row's status icon and unread state. Working takes priority:
 * the unread dot stays hidden while a chat runs and for a short settle window
 * after a running turn ends.
 */
export const useChatStatusIndicator = (
	status: ChatStatus,
	hasUnread: boolean,
	isActiveChat: boolean,
): ChatStatusIndicator => {
	const isRunning = status === "running";
	// Only a running turn that reaches waiting settles. Any other status,
	// such as interrupting after a stop, shows its own icon at once.
	const [wasRunning, setWasRunning] = useState(isRunning);
	if (wasRunning !== isRunning && status !== "waiting") {
		setWasRunning(isRunning);
	}
	const isSettling = wasRunning && status === "waiting";
	useEffect(() => {
		if (!isSettling) {
			return;
		}
		const timeoutId = setTimeout(() => setWasRunning(false), WORKING_SETTLE_MS);
		return () => clearTimeout(timeoutId);
	}, [isSettling]);

	const isBusy = isRunning || status === "interrupting" || isSettling;
	const isUnread = hasUnread && !isActiveChat && !isBusy;
	const showUnreadDotAsStatus = isUnread && status === "waiting";
	return {
		...getChatStatusDisplay(isSettling ? "running" : status),
		isUnread,
		showUnreadDotAsStatus,
		showTrailingUnreadDot: isUnread && !showUnreadDotAsStatus,
	};
};
