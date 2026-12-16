import { RestrictToVerticalAxis } from "@dnd-kit/abstract/modifiers";
import { Accessibility } from "@dnd-kit/dom";
import { DragDropProvider } from "@dnd-kit/react";
import { isSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	FileIcon,
	FolderGit2Icon,
	GitBranchIcon,
	type LucideIcon,
} from "lucide-react";
import { Fragment, useId, useRef, useState } from "react";
import { Link } from "react-router";
import type { Chat, ChatDiffStatus, ChatStatus } from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import type { EarlierAttachmentsRequest } from "../hooks/useChatAttachments";
import { buildAgentChatPath } from "../utils/navigation";
import { overviewSectionDragAccessibility } from "../utils/overviewSectionDrag";
import {
	moveOverviewSection,
	type OverviewSectionId,
	overviewSectionNames,
} from "../utils/overviewSections";
import {
	clickableHandleDragSensors,
	refocusKeyboardSortableDrag,
} from "../utils/sortableDrag";
import { AttachmentsErrorAlert } from "./AttachmentsErrorAlert";
import { getAttachmentDisplayName } from "./ChatConversation/AttachmentBlocks";
import type { MessageAttachment } from "./ChatConversation/messageHelpers";
import {
	ChatOverviewCardSection,
	type ChatOverviewCardSectionProps,
} from "./ChatOverviewCardSection";
import {
	ChatOverviewCardLoadingRows,
	ChatOverviewCardShell,
} from "./ChatOverviewCardShell";
import {
	ChatOverviewCardSummary,
	type OverviewCost,
	type OverviewWorkspace,
} from "./ChatOverviewCardSummary";
import {
	getChatStatusDisplay,
	getPRIconConfig,
} from "./ChatsSidebar/tree/statusConfig";
import { DiffStatBadge } from "./DiffViewer/DiffStats";
import { type DiffStats, type GitView, viewIdFor } from "./GitPanel/gitViews";

const OVERVIEW_MAX_LIST_ROWS = 3;
/**
 * Subagent rows the card shows, with no toggle: a chat can have 100+
 * subagents, and the chat tree in the sidebar already lists all of them.
 */
const OVERVIEW_MAX_SUBAGENT_ROWS = 5;

/** Where a card row leads: a right panel tab, and for Git its view. */
export type OverviewTarget =
	| { tabId: "summary" }
	| { tabId: "git"; view: GitView };

type OverviewSubagent = Pick<Chat, "id" | "title" | "status">;

type OverviewPullRequest = {
	number: string;
	status: ChatDiffStatus;
	/** Whether the Git panel can open this pull request's diff. */
	isSelectable: boolean;
};

type OverviewRepo = DiffStats & {
	root: string;
	/** The row label. `root` stays the row's key, so names may repeat. */
	name: string;
	/** Empty when HEAD is on no branch, such as a detached HEAD. */
	branch: string;
};

/**
 * Card data. Empty lists hide their sections, and an absent cost or
 * workspace hides its cell.
 */
export type ChatOverview = {
	/** Absent without AI Gateway or before the first request. */
	cost?: OverviewCost;
	/** The cost covers the parent chat and its other subagents too. */
	isSubagent: boolean;
	/** Absent while the chat has no workspace, or it is still loading. */
	workspace?: OverviewWorkspace;
	repos: OverviewRepo[];
	pullRequests: OverviewPullRequest[];
	/** Child chats, with their live status. */
	subagents: OverviewSubagent[];
	/** Files in the chat's messages, newest first. */
	attachments: MessageAttachment[];
};

type ChatOverviewCardViewProps = {
	ref?: React.Ref<HTMLElement>;
	id?: string;
	overview: ChatOverview;
	isLoading?: boolean;
	/** Every section, in the user's order. Sections without rows stay hidden. */
	sectionOrder: readonly OverviewSectionId[];
	/** Absent hides the reorder controls. */
	onReorderSections: ((order: OverviewSectionId[]) => void) | undefined;
	collapsedSections: readonly OverviewSectionId[];
	onToggleSection: (section: OverviewSectionId) => void;
	/** A failed request shows its error and a retry in Attachments. */
	earlierAttachmentsRequest?: Pick<
		EarlierAttachmentsRequest,
		"error" | "isRetrying" | "retry"
	>;
	onOpenTarget: (target: OverviewTarget) => void;
	className?: string;
};

/**
 * A repository without changes is plain text, because the Git panel has
 * nothing to show for it. So is a pull request the Git panel cannot select.
 */
export const ChatOverviewCardView: React.FC<ChatOverviewCardViewProps> = ({
	ref,
	id,
	overview,
	isLoading = false,
	sectionOrder,
	onReorderSections,
	collapsedSections,
	onToggleSection,
	earlierAttachmentsRequest,
	onOpenTarget,
	className,
}) => {
	const hasContent: Record<OverviewSectionId, boolean> = {
		repositories: overview.repos.length > 0,
		pull_requests: overview.pullRequests.length > 0,
		subagents: overview.subagents.length > 0,
		attachments:
			overview.attachments.length > 0 ||
			Boolean(earlierAttachmentsRequest?.error),
	};
	const shownSections = sectionOrder.filter((section) => hasContent[section]);
	// Drag indexes refer to the visible sections at pickup, before live chat updates.
	const sectionsAtPickup = useRef<readonly OverviewSectionId[] | null>(null);
	const moveSection =
		onReorderSections &&
		((from: number, to: number) => {
			const order = moveOverviewSection(sectionOrder, shownSections, from, to);
			if (order) {
				onReorderSections(order);
			}
		});
	const getSectionProps = (section: OverviewSectionId) => ({
		section,
		index: shownSections.indexOf(section),
		count: shownSections.length,
		onMove: moveSection,
		collapsed: collapsedSections.includes(section),
		onToggle: () => onToggleSection(section),
	});
	const isEmpty =
		overview.cost === undefined &&
		overview.workspace === undefined &&
		shownSections.length === 0;

	const sections: Record<OverviewSectionId, React.ReactNode> = {
		repositories: (
			<OverviewListSection
				{...getSectionProps("repositories")}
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
								? () =>
										onOpenTarget({
											tabId: "git",
											view: { type: "local", repoRoot: repo.root },
										})
								: undefined
						}
					/>
				)}
			/>
		),
		pull_requests: (
			<OverviewListSection
				{...getSectionProps("pull_requests")}
				items={overview.pullRequests}
				render={({ number, status, isSelectable }) => {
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
							onClick={
								isSelectable
									? () =>
											onOpenTarget({
												tabId: "git",
												view: { type: "remote", refId: viewIdFor(status) },
											})
									: undefined
							}
						/>
					);
				}}
			/>
		),
		subagents: (
			<SubagentsSection
				{...getSectionProps("subagents")}
				subagents={overview.subagents}
			/>
		),
		attachments: (
			<OverviewListSection
				{...getSectionProps("attachments")}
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
		),
	};

	return (
		<ChatOverviewCardShell
			ref={ref}
			id={id}
			isLoading={isLoading}
			className={className}
		>
			{isEmpty &&
				(isLoading ? <ChatOverviewCardLoadingRows /> : <EmptyChangesSection />)}

			<ChatOverviewCardSummary
				cost={overview.cost}
				isSubagent={overview.isSubagent}
				workspace={overview.workspace}
			/>

			<DragDropProvider
				sensors={clickableHandleDragSensors}
				plugins={(defaults) => [
					...defaults.filter((plugin) => plugin !== Accessibility),
					overviewSectionDragAccessibility,
				]}
				modifiers={[RestrictToVerticalAxis]}
				onDragStart={() => {
					sectionsAtPickup.current = shownSections;
				}}
				onDragOver={(_event, manager) => refocusKeyboardSortableDrag(manager)}
				onDragEnd={({ operation: { source }, canceled }) => {
					const initial = sectionsAtPickup.current;
					sectionsAtPickup.current = null;
					if (
						!canceled &&
						isSortable(source) &&
						initial?.length === shownSections.length &&
						initial.every((id, index) => id === shownSections[index])
					) {
						moveSection?.(source.initialIndex, source.index);
					}
				}}
			>
				{shownSections.map((section) => (
					<Fragment key={section}>{sections[section]}</Fragment>
				))}
			</DragDropProvider>
		</ChatOverviewCardShell>
	);
};

type SubagentsSectionProps = Omit<
	ChatOverviewCardSectionProps,
	"detail" | "children"
> & { subagents: readonly OverviewSubagent[] };

/**
 * Up to five subagents: the ones that need the user first, then the others
 * that are not idle, then the idle ones, so the cap hides idle ones first.
 * The heading counts every subagent.
 */
const SubagentsSection: React.FC<SubagentsSectionProps> = ({
	subagents,
	...sectionProps
}) => {
	const activeCount = subagents.filter(({ status }) => !isIdle(status)).length;
	const mostUrgentFirst = subagents.toSorted(
		(a, b) => getSubagentRank(a.status) - getSubagentRank(b.status),
	);
	return (
		<ChatOverviewCardSection
			{...sectionProps}
			detail={getSubagentsDetail(activeCount, subagents.length)}
		>
			{mostUrgentFirst.slice(0, OVERVIEW_MAX_SUBAGENT_ROWS).map((subagent) => {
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
		</ChatOverviewCardSection>
	);
};

/**
 * Counts the active (not idle) subagents, or says that all of them are idle,
 * so the heading never reads as a double negative like "0 of 4 not idle".
 */
const getSubagentsDetail = (activeCount: number, total: number): string => {
	if (activeCount > 0) {
		return `${activeCount} of ${total} active`;
	}
	return total === 1 ? "Idle" : `All ${total} idle`;
};

const isIdle = (status: ChatStatus): boolean => status === "waiting";

const needsUser = (status: ChatStatus): boolean =>
	status === "error" || status === "requires_action";

const getSubagentRank = (status: ChatStatus): number => {
	if (needsUser(status)) {
		return 0;
	}
	return isIdle(status) ? 2 : 1;
};

const hasChanges = ({ additions, deletions }: DiffStats) =>
	additions > 0 || deletions > 0;

const EmptyChangesSection: React.FC = () => {
	const headingId = useId();
	return (
		<section
			aria-labelledby={headingId}
			className="flex items-center justify-between gap-2 px-3 py-2"
		>
			<h3
				id={headingId}
				className="m-0 text-xs font-normal text-content-secondary"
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

type OverviewListSectionProps<T> = ChatOverviewCardSectionProps & {
	items: readonly T[];
	render: (item: T) => React.ReactNode;
};

/**
 * A titled list: the first rows, a toggle for the rest, then `children`.
 * The toggle stays rendered so it keeps focus, and hidden text adds the
 * section to its name.
 */
const OverviewListSection = <T,>({
	items,
	render,
	children,
	...sectionProps
}: OverviewListSectionProps<T>) => {
	const [showAll, setShowAll] = useState(false);
	const hiddenCount = items.length - OVERVIEW_MAX_LIST_ROWS;
	return (
		<ChatOverviewCardSection {...sectionProps}>
			{(showAll ? items : items.slice(0, OVERVIEW_MAX_LIST_ROWS)).map(render)}
			{hiddenCount > 0 && (
				<Button
					variant="outline"
					size="sm"
					aria-expanded={showAll}
					onClick={() => setShowAll(!showAll)}
					className="mx-1.5 mt-1"
				>
					{showAll ? "Show fewer" : `Show ${hiddenCount} more`}
					<span className="sr-only">
						{" "}
						{overviewSectionNames[sectionProps.section].toLowerCase()}
					</span>
				</Button>
			)}
			{children}
		</ChatOverviewCardSection>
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
