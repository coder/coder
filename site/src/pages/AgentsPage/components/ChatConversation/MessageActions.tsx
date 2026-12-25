import { cn } from "cn";
import dayjs, { type Dayjs } from "dayjs";
import { ChevronLeftIcon, ChevronRightIcon, PencilIcon } from "lucide-react";
import type * as TypesGen from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { CopyButton } from "#/components/CopyButton/CopyButton";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { DATE_FORMAT } from "#/utils/time";
import WebSearchSources from "../ChatElements/tools/WebSearchSources";
import type { MessageAttachment } from "./messageHelpers";
import { TurnAttachments } from "./TurnAttachments";
import { getMarkdownPreview } from "./thinkingTitle";
import type { SourceLink } from "./types";

const MESSAGE_PREVIEW_MAX_GRAPHEMES = 40;

// Every message repeats the same actions, so each action's name ends with a
// plain-text preview of the message it acts on.
const nameForMessage = (label: string, preview: string) =>
	preview ? `${label}: ${preview}` : label;

const getMessagePreview = (copyText: string | undefined) =>
	copyText ? getMarkdownPreview(copyText, MESSAGE_PREVIEW_MAX_GRAPHEMES) : "";

type MessageActionBarProps = {
	className?: string;
	children: React.ReactNode;
};

/**
 * Message rows and working blocks share it, so a turn's pill sits at the same
 * offset under either.
 */
export const MessageActionBar: React.FC<MessageActionBarProps> = ({
	className,
	children,
}) => (
	<div className={cn("mt-0.5 flex flex-wrap items-center gap-1", className)}>
		{children}
	</div>
);

type MessageActionButtonProps = {
	label: string;
	name: string;
	icon: React.ReactNode;
	onClick: () => void;
	disabled?: boolean;
};

const MessageActionButton: React.FC<MessageActionButtonProps> = ({
	label,
	name,
	icon,
	onClick,
	disabled,
}) => (
	<Tooltip>
		<TooltipTrigger asChild>
			<Button
				size="icon"
				variant="subtle"
				className="size-6"
				aria-label={name}
				disabled={disabled}
				onClick={onClick}
			>
				{icon}
			</Button>
		</TooltipTrigger>
		<TooltipContent side="bottom">{label}</TooltipContent>
	</Tooltip>
);

type UserMessageActionsProps = {
	message: TypesGen.ChatMessage;
	copyText?: string;
	onEditUserMessage?: (messageId: number) => void;
	prevUserMessageKey?: string;
	nextUserMessageKey?: string;
	onJumpToUserMessage?: (messageKey: string) => void;
};

/** Copy stays visible; Edit and jump show on hover or focus. */
export const UserMessageActions: React.FC<UserMessageActionsProps> = ({
	message,
	copyText,
	onEditUserMessage,
	prevUserMessageKey,
	nextUserMessageKey,
	onJumpToUserMessage,
}) => {
	const canJump =
		onJumpToUserMessage !== undefined &&
		(prevUserMessageKey !== undefined || nextUserMessageKey !== undefined);
	const hasHoverActions = onEditUserMessage !== undefined || canJump;
	if (!hasHoverActions && copyText === undefined) {
		return null;
	}
	const preview = getMessagePreview(copyText);

	return (
		<MessageActionBar className="w-full justify-end">
			{hasHoverActions && (
				<div className="flex items-center gap-0.5 opacity-0 transition-opacity focus-within:opacity-100 group-hover/msg:opacity-100">
					{onEditUserMessage && (
						<MessageActionButton
							label="Edit message"
							name={nameForMessage("Edit message", preview)}
							icon={<PencilIcon />}
							onClick={() => onEditUserMessage(message.id)}
						/>
					)}
					{canJump && (
						<>
							<MessageActionButton
								label="Jump to previous user message"
								name={nameForMessage(
									"Jump to previous user message from",
									preview,
								)}
								icon={<ChevronLeftIcon />}
								disabled={prevUserMessageKey === undefined}
								onClick={() => {
									if (prevUserMessageKey !== undefined) {
										onJumpToUserMessage(prevUserMessageKey);
									}
								}}
							/>
							<MessageActionButton
								label="Jump to next user message"
								name={nameForMessage("Jump to next user message from", preview)}
								icon={<ChevronRightIcon />}
								disabled={nextUserMessageKey === undefined}
								onClick={() => {
									if (nextUserMessageKey !== undefined) {
										onJumpToUserMessage(nextUserMessageKey);
									}
								}}
							/>
						</>
					)}
				</div>
			)}
			{copyText !== undefined && (
				<CopyButton
					text={copyText}
					label="Copy message"
					aria-label={nameForMessage("Copy message", preview)}
					className="size-6"
					tooltipSide="bottom"
				/>
			)}
		</MessageActionBar>
	);
};

type TurnTimestampProps = {
	completedAt: string;
	/** Otherwise it shows only while the message is hovered or focused. */
	alwaysVisible: boolean;
	/** Milliseconds since the epoch that the label is relative to. */
	now?: number;
};

/**
 * Shows a time for today, a weekday for the past six days, and a date for
 * anything older, with the full date and time on hover.
 */
export const TurnTimestamp: React.FC<TurnTimestampProps> = ({
	completedAt,
	alwaysVisible,
	now = Date.now(),
}) => {
	const date = dayjs(completedAt);
	if (!date.isValid()) {
		return null;
	}
	return (
		<time
			dateTime={completedAt}
			// The label follows the wall clock, so Pixel masks it. The pinned width
			// fits the longest label and keeps the masked rect stable.
			data-pixel="ignore"
			title={date.toDate().toLocaleString("en-US", {
				dateStyle: "full",
				timeStyle: "short",
			})}
			className={cn(
				"inline-block w-22 cursor-default whitespace-nowrap px-1 text-xs text-content-secondary tabular-nums",
				!alwaysVisible &&
					"opacity-0 transition-opacity group-hover/msg:opacity-100 group-focus-within/msg:opacity-100",
			)}
		>
			{formatTurnTimestamp(date, dayjs(now))}
		</time>
	);
};

const formatTurnTimestamp = (date: Dayjs, now: Dayjs): string => {
	const daysAgo = now.startOf("day").diff(date.startOf("day"), "day");
	if (daysAgo <= 0) {
		return date.format(DATE_FORMAT.TIME_12H);
	}
	if (daysAgo < 7) {
		return date.format("ddd");
	}
	return date.format(
		date.year() === now.year() ? "MMM D" : DATE_FORMAT.MEDIUM_DATE,
	);
};

/** The pills and timestamp that close a completed turn. */
export type TurnFooter = {
	sources?: SourceLink[];
	timestamp?: TurnTimestampProps;
};

type AssistantMessageActionsProps = {
	copyText?: string;
	turnAttachments?: readonly MessageAttachment[];
	footer?: TurnFooter;
	keepsSpacing: boolean;
};

/**
 * Without Copy, the pills, or the timestamp, keepsSpacing renders a spacer of
 * the bar's height, so the gap to the next message stays even.
 */
export const AssistantMessageActions: React.FC<
	AssistantMessageActionsProps
> = ({ copyText, turnAttachments, footer, keepsSpacing }) => {
	if (
		copyText === undefined &&
		turnAttachments === undefined &&
		!footer?.sources?.length &&
		footer?.timestamp === undefined
	) {
		return keepsSpacing ? (
			<div className="min-h-6" data-testid="assistant-bottom-spacer" />
		) : null;
	}

	return (
		<MessageActionBar>
			{copyText !== undefined && (
				<CopyButton
					text={copyText}
					label="Copy message"
					aria-label={nameForMessage(
						"Copy message",
						getMessagePreview(copyText),
					)}
					className="size-6"
					tooltipSide="bottom"
				/>
			)}
			{turnAttachments && <TurnAttachments attachments={turnAttachments} />}
			{footer?.sources && <WebSearchSources sources={footer.sources} />}
			{footer?.timestamp && <TurnTimestamp {...footer.timestamp} />}
		</MessageActionBar>
	);
};
