import { cn } from "cn";
import {
	ChevronDownIcon,
	FileIcon,
	FolderGit2Icon,
	GitBranchIcon,
	type LucideIcon,
} from "lucide-react";
import { useId, useState } from "react";
import { Link } from "react-router";
import type { Chat, ChatDiffStatus, ChatStatus } from "#/api/typesGenerated";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import type { EarlierAttachmentsRequest } from "../hooks/useChatAttachments";
import { buildAgentChatPath } from "../utils/navigation";
import type { OverviewSectionId } from "../utils/overviewCardStorage";
import { AttachmentsErrorAlert } from "./AttachmentsErrorAlert";
import { getAttachmentDisplayName } from "./ChatConversation/AttachmentBlocks";
import type { MessageAttachment } from "./ChatConversation/messageHelpers";
import {
	ChatOverviewCardHeader,
	type OverviewCost,
	type OverviewWorkspace,
} from "./ChatOverviewCardHeader";
import {
	ChatOverviewCardLoadingRows,
	ChatOverviewCardShell,
} from "./ChatOverviewCardShell";
import {
	getChatStatusDisplay,
	getPRIconConfig,
} from "./ChatsSidebar/tree/statusConfig";
import { DiffStatBadge } from "./DiffViewer/DiffStats";
import type { DiffStats } from "./GitPanel/gitViews";

const OVERVIEW_MAX_LIST_ROWS = 3;
/**
 * Subagent rows the card shows, with no toggle: a chat can have 100+
 * subagents, and the chat tree in the sidebar already lists all of them.
 */
const OVERVIEW_MAX_SUBAGENT_ROWS = 5;

/** Where a card row leads: the right panel tab that holds its details. */
export type OverviewTarget = { tabId: "summary" } | { tabId: "git" };

type OverviewSubagent = Pick<Chat, "id" | "title" | "status">;

type OverviewRepo = DiffStats & {
	root: string;
	/** The row label. `root` stays the row's key, so names may repeat. */
	name: string;
	/** Empty when HEAD is on no branch, such as a detached HEAD. */
	branch: string;
};

/**
 * Card data. Empty lists hide their sections, and an absent cost or workspace
 * hides its header cell.
 */
export type ChatOverview = {
	/** Chat tree cost. Absent without AI Gateway or before the first request. */
	cost?: OverviewCost;
	/** The cost covers the parent chat and its other subagents too. */
	isSubagent: boolean;
	/** Absent when the chat has no workspace or it has not loaded yet. */
	workspace?: OverviewWorkspace;
	repos: OverviewRepo[];
	pullRequests: Array<{ number: string; status: ChatDiffStatus }>;
	/** Child chats, with their live status. The card lists the non-idle ones. */
	subagents: OverviewSubagent[];
	/** Files in the chat's messages, newest first. */
	attachments: MessageAttachment[];
};

type ChatOverviewCardViewProps = {
	id?: string;
	overview: ChatOverview;
	isLoading?: boolean;
	/** A failed request shows its error and a retry in Attachments. */
	earlierAttachmentsRequest?: Pick<
		EarlierAttachmentsRequest,
		"error" | "isRetrying" | "retry"
	>;
	/** Sections not listed here are expanded. */
	collapsedSections: readonly OverviewSectionId[];
	onToggleSection: (section: OverviewSectionId) => void;
	onOpenTarget: (target: OverviewTarget) => void;
	className?: string;
};

/**
 * A repository without changes is plain text, because the Git panel has
 * nothing to show for it.
 */
export const ChatOverviewCardView: React.FC<ChatOverviewCardViewProps> = ({
	id,
	overview,
	isLoading = false,
	earlierAttachmentsRequest,
	collapsedSections,
	onToggleSection,
	onOpenTarget,
	className,
}) => {
	const collapseProps = (section: OverviewSectionId): SectionCollapseProps => ({
		isCollapsed: collapsedSections.includes(section),
		onToggle: () => onToggleSection(section),
	});
	const isEmpty =
		overview.cost === undefined &&
		overview.workspace === undefined &&
		overview.repos.length === 0 &&
		overview.pullRequests.length === 0 &&
		overview.subagents.length === 0 &&
		overview.attachments.length === 0 &&
		!earlierAttachmentsRequest?.error;

	return (
		<ChatOverviewCardShell id={id} isLoading={isLoading} className={className}>
			{isEmpty &&
				(isLoading ? <ChatOverviewCardLoadingRows /> : <EmptyChangesSection />)}

			<ChatOverviewCardHeader
				cost={overview.cost}
				isSubagent={overview.isSubagent}
				workspace={overview.workspace}
				onOpenCost={() => onOpenTarget({ tabId: "summary" })}
			/>

			<OverviewListSection
				title="Repositories"
				{...collapseProps("repositories")}
				items={overview.repos}
				render={(repo) => (
					<OverviewRow
						key={repo.root}
						icon={FolderGit2Icon}
						label={repo.name}
						subtitle={repo.branch || "No branch"}
						detail={<RepoDiffStat {...repo} />}
						onClick={
							hasChanges(repo)
								? () => onOpenTarget({ tabId: "git" })
								: undefined
						}
					/>
				)}
			/>

			<OverviewListSection
				title="Pull requests"
				{...collapseProps("pull_requests")}
				items={overview.pullRequests}
				render={({ number, status }) => {
					const iconConfig = getPRIconConfig(status);
					return (
						<OverviewRow
							key={status.url ?? number}
							icon={iconConfig?.icon ?? GitBranchIcon}
							iconClassName={iconConfig?.className}
							iconLabel={iconConfig?.label}
							label={`#${number} ${status.pull_request_title || "Pull request"}`}
							detail={
								<DiffStatBadge
									additions={status.additions}
									deletions={status.deletions}
								/>
							}
							onClick={() => onOpenTarget({ tabId: "git" })}
						/>
					);
				}}
			/>

			<SubagentsSection
				subagents={overview.subagents}
				{...collapseProps("subagents")}
			/>

			<OverviewListSection
				title="Attachments"
				{...collapseProps("attachments")}
				items={overview.attachments}
				render={(attachment) => (
					<OverviewRow
						key={attachment.key}
						icon={FileIcon}
						label={getAttachmentDisplayName(attachment.file)}
						onClick={() => onOpenTarget({ tabId: "summary" })}
					/>
				)}
			>
				{earlierAttachmentsRequest?.error ? (
					<AttachmentsErrorAlert
						className="mt-1"
						isRetrying={earlierAttachmentsRequest.isRetrying}
						onRetry={earlierAttachmentsRequest.retry}
					/>
				) : null}
			</OverviewListSection>
		</ChatOverviewCardShell>
	);
};

type SectionCollapseProps = { isCollapsed: boolean; onToggle: () => void };

type SubagentsSectionProps = SectionCollapseProps & {
	subagents: readonly OverviewSubagent[];
};

/**
 * Up to five non-idle subagents, with the ones that need the user first so
 * the cap hides them last. The heading counts every subagent, so a chat
 * whose subagents are all idle still shows the count.
 */
const SubagentsSection: React.FC<SubagentsSectionProps> = ({
	subagents,
	...collapseProps
}) => {
	if (subagents.length === 0) {
		return null;
	}
	const nonIdle = subagents
		.filter(({ status }) => !isIdle(status))
		.toSorted(
			(a, b) => Number(needsUser(b.status)) - Number(needsUser(a.status)),
		);
	return (
		<OverviewSection
			title={`Subagents · ${nonIdle.length} of ${subagents.length} not idle`}
			{...collapseProps}
		>
			{nonIdle.slice(0, OVERVIEW_MAX_SUBAGENT_ROWS).map((subagent) => {
				const display = getChatStatusDisplay(subagent.status);
				return (
					<OverviewRow
						key={subagent.id}
						icon={display.icon}
						iconClassName={display.className}
						iconLabel={display.label}
						label={subagent.title || "Untitled subagent"}
						to={buildAgentChatPath({ chatId: subagent.id })}
					/>
				);
			})}
		</OverviewSection>
	);
};

const isIdle = (status: ChatStatus): boolean => status === "waiting";

const needsUser = (status: ChatStatus): boolean =>
	status === "error" || status === "requires_action";

const hasChanges = ({ additions, deletions }: DiffStats) =>
	additions > 0 || deletions > 0;

const EmptyChangesSection: React.FC = () => {
	const headingId = useId();
	return (
		<section
			aria-labelledby={headingId}
			className="flex items-center justify-between gap-2 px-4 py-3"
		>
			<h3
				id={headingId}
				className="m-0 text-sm font-normal text-content-secondary"
			>
				Changes
			</h3>
			<RepoDiffStat additions={0} deletions={0} />
		</section>
	);
};

/** A clean repository shows +0 −0, where the shared badge shows nothing. */
const RepoDiffStat: React.FC<DiffStats> = (changes) =>
	hasChanges(changes) ? (
		<DiffStatBadge {...changes} />
	) : (
		<span className="font-mono text-[13px] text-content-secondary">
			+0 &minus;0
		</span>
	);

type OverviewSectionProps = React.PropsWithChildren<
	SectionCollapseProps & { title: string }
>;

/** The heading collapses and expands the section's rows. */
const OverviewSection: React.FC<OverviewSectionProps> = ({
	title,
	isCollapsed,
	onToggle,
	children,
}) => {
	const headingId = useId();
	return (
		<Collapsible asChild open={!isCollapsed} onOpenChange={onToggle}>
			<section
				aria-labelledby={headingId}
				className="flex flex-col px-2.5 py-2"
			>
				<h3 id={headingId} className="m-0 flex text-sm font-normal">
					<CollapsibleTrigger
						className={cn(
							"group flex items-center gap-1 rounded-md px-1.5 py-1 text-left",
							"text-content-secondary hover:text-content-primary",
							"focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
						)}
					>
						{title}
						<ChevronDownIcon
							aria-hidden
							className="size-4 shrink-0 transition-transform group-data-[state=closed]:-rotate-90"
						/>
					</CollapsibleTrigger>
				</h3>
				<CollapsibleContent className="flex flex-col">
					{children}
				</CollapsibleContent>
			</section>
		</Collapsible>
	);
};

type OverviewListSectionProps<T> = React.PropsWithChildren<
	SectionCollapseProps & {
		title: string;
		items: readonly T[];
		render: (item: T) => React.ReactNode;
	}
>;

/**
 * A titled list, or nothing when the list and `children` are empty. It
 * shows the first rows and a "Show all" toggle for the rest, then
 * `children`. That toggle stays rendered in both states, so keyboard focus
 * stays on it. Its label names the section, so a screen reader's list of
 * buttons tells the toggles apart.
 */
const OverviewListSection = <T,>({
	title,
	items,
	render,
	children,
	...collapseProps
}: OverviewListSectionProps<T>) => {
	const [expanded, setExpanded] = useState(false);
	if (items.length === 0 && !children) {
		return null;
	}
	const hiddenCount = items.length - OVERVIEW_MAX_LIST_ROWS;
	return (
		<OverviewSection title={title} {...collapseProps}>
			{(expanded ? items : items.slice(0, OVERVIEW_MAX_LIST_ROWS)).map(render)}
			{hiddenCount > 0 && (
				<button
					type="button"
					onClick={() => setExpanded(!expanded)}
					className="rounded-md py-1 pl-7.5 pr-1.5 text-left text-xs text-content-secondary hover:bg-surface-tertiary hover:text-content-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link"
				>
					{expanded
						? `Show fewer ${title.toLowerCase()}`
						: `Show all ${items.length} ${title.toLowerCase()}`}
				</button>
			)}
			{children}
		</OverviewSection>
	);
};

type OverviewRowProps = {
	icon: LucideIcon;
	iconClassName?: string;
	iconLabel?: string;
	label: string;
	subtitle?: string;
	detail?: React.ReactNode;
} & ({ onClick?: () => void; to?: never } | { to: string; onClick?: never });

/**
 * A button with `onClick`, a link with `to`, or plain text with neither. A
 * button's or link's label and subtitle truncate, and a tooltip shows them in
 * full only when they are cut off, so a row that fits gets no accessible
 * description that repeats its name. Plain text wraps instead and takes no
 * tab stop.
 */
const OverviewRow: React.FC<OverviewRowProps> = ({
	icon: Icon,
	iconClassName,
	iconLabel,
	label,
	subtitle,
	detail,
	onClick,
	to,
}) => {
	const [isTruncated, setIsTruncated] = useState(false);
	// ResizeObserver fires once on observe, which doubles as the first check.
	// The key below remounts the text, and so observes it again, when it
	// changes.
	const observeText = (element: HTMLSpanElement | null) => {
		if (!element) {
			return;
		}
		const observer = new ResizeObserver(() => {
			setIsTruncated(
				[...element.children].some(
					(child) => child.scrollWidth > child.clientWidth,
				),
			);
		});
		observer.observe(element);
		return () => observer.disconnect();
	};
	const isInteractive = onClick !== undefined || to !== undefined;
	const textClassName = isInteractive ? "truncate" : "break-words";
	const content = (
		<>
			<Icon
				className={cn("size-4 shrink-0 text-content-secondary", iconClassName)}
				{...(iconLabel
					? { role: "img", "aria-label": iconLabel }
					: { "aria-hidden": true })}
			/>
			<span
				key={`${label}\n${subtitle ?? ""}`}
				ref={isInteractive ? observeText : undefined}
				className="flex min-w-0 flex-1 flex-col"
			>
				<span className={textClassName}>{label}</span>
				{subtitle && (
					<span className={cn(textClassName, "text-xs text-content-secondary")}>
						{subtitle}
					</span>
				)}
			</span>
			{detail && <span className="shrink-0 tabular-nums">{detail}</span>}
		</>
	);
	const className =
		"flex items-center gap-2 rounded-md px-1.5 py-1 text-left text-sm text-content-primary";
	if (!isInteractive) {
		return <div className={className}>{content}</div>;
	}
	const interactiveClassName = cn(
		className,
		"no-underline hover:bg-surface-tertiary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
	);
	return (
		<Tooltip open={isTruncated ? undefined : false}>
			<TooltipTrigger asChild>
				{to !== undefined ? (
					<Link to={to} className={interactiveClassName}>
						{content}
					</Link>
				) : (
					<button
						type="button"
						onClick={onClick}
						className={interactiveClassName}
					>
						{content}
					</button>
				)}
			</TooltipTrigger>
			<TooltipContent side="left" className="max-w-xs">
				<p className="m-0 break-words">{label}</p>
				{subtitle && (
					<p className="m-0 break-words text-content-secondary">{subtitle}</p>
				)}
			</TooltipContent>
		</Tooltip>
	);
};
