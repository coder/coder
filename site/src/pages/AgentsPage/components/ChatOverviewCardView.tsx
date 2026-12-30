import { RestrictToVerticalAxis } from "@dnd-kit/abstract/modifiers";
import { Accessibility } from "@dnd-kit/dom";
import { DragDropProvider } from "@dnd-kit/react";
import { isSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	CircleCheckIcon,
	ClockIcon,
	FolderGit2Icon,
	GitBranchIcon,
	type LucideIcon,
	ZapIcon,
} from "lucide-react";
import { Fragment, useId, useRef } from "react";
import { Link } from "react-router";
import type {
	Chat,
	ChatAutomation,
	ChatDiffStatus,
	ChatStatus,
} from "#/api/typesGenerated";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useIsTruncated } from "../hooks/useIsTruncated";
import {
	buildAgentAutomationEditPath,
	buildAgentChatPath,
} from "../utils/navigation";
import type { OverviewAttachment } from "../utils/overviewAttachments";
import {
	getOverviewBranches,
	type OverviewBranch,
} from "../utils/overviewBranches";
import { overviewSectionDragAccessibility } from "../utils/overviewSectionDrag";
import {
	moveOverviewSection,
	type OverviewSectionId,
} from "../utils/overviewSections";
import {
	clickableHandleDragSensors,
	refocusKeyboardSortableDrag,
} from "../utils/sortableDrag";
import {
	ChatOverviewCardAttachments,
	type OverviewEarlierAttachmentsRequest,
} from "./ChatOverviewCardAttachments";
import {
	ChatOverviewCardSection,
	type ChatOverviewCardSectionProps,
	OverviewListSection,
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
import { DiffStatBadge, DiffStatsText } from "./DiffViewer/DiffStats";
import type { DiffStats, GitView } from "./GitPanel/gitViews";
import { OverviewErrorAlert } from "./OverviewErrorAlert";
import { OverviewPullRequestMenu } from "./OverviewPullRequestMenu";

/**
 * Subagent rows the card shows, with no toggle: a chat can have 100+
 * subagents, and the chat tree in the sidebar already lists all of them.
 */
const OVERVIEW_MAX_SUBAGENT_ROWS = 5;

/** Where a card row leads: the Git tab in the right panel, and its view. */
export type OverviewTarget = { tabId: "git"; view: GitView };

type OverviewSubagent = Pick<Chat, "id" | "title" | "status">;

type OverviewRepo = {
	root: string;
	/** The row label. `root` stays the row's key, so names may repeat. */
	name: string;
} & (
	| { lastKnown: true }
	| (DiffStats & {
			lastKnown?: false;
			/** Empty for a detached HEAD. */
			branch: string;
	  })
);

/**
 * Card data. Empty lists hide their sections, and an absent cost or
 * workspace hides its cell.
 */
export type ChatOverview = {
	automations?:
		| (Pick<
				ChatAutomation,
				"kind" | "organization_id" | "id" | "name" | "enabled"
		  > & {
				createdChat: boolean;
		  })[]
		| { status: "unavailable"; isRetrying: boolean; retry: () => void };
	/** Absent without AI Gateway or before the first request. */
	cost?: OverviewCost;
	/** The cost covers the parent chat and its other subagents too. */
	isSubagent: boolean;
	/** Absent while the chat has no workspace, or it is still loading. */
	workspace?: OverviewWorkspace;
	repos: OverviewRepo[];
	branches: readonly ChatDiffStatus[];
	/** The ref with the most recent Git report. */
	primaryBranch?: ChatDiffStatus;
	/** Child chats, with their live status. */
	subagents: OverviewSubagent[];
	/** The files still stored for the chat's messages, newest first. */
	attachments: OverviewAttachment[];
	/** The chat's attachment limit has removed some of its earlier files. */
	hasEvictedAttachments: boolean;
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
	earlierAttachmentsRequest?: OverviewEarlierAttachmentsRequest;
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
	const branchSection = getOverviewBranches(
		overview.branches,
		overview.primaryBranch,
	);
	const hasContent: Record<OverviewSectionId, boolean> = {
		automations: Array.isArray(overview.automations)
			? overview.automations.length > 0
			: overview.automations?.status === "unavailable",
		repositories: overview.repos.length > 0,
		pull_requests: branchSection.rows.length > 0,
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
		automations: (
			<AutomationsSection
				{...getSectionProps("automations")}
				automations={overview.automations}
			/>
		),
		repositories: (
			<OverviewListSection
				{...getSectionProps("repositories")}
				items={overview.repos}
				render={(repo) => (
					<RepoRow key={repo.root} repo={repo} onOpenTarget={onOpenTarget} />
				)}
			/>
		),
		pull_requests: (
			<OverviewListSection
				{...getSectionProps("pull_requests")}
				title={branchSection.title}
				actions={
					<span className="shrink-0 text-xs text-content-secondary">
						{branchSection.summary}
					</span>
				}
				items={branchSection.rows}
				render={(row, index) => (
					<BranchRow
						key={row.id}
						row={row}
						showRepoNames={branchSection.showRepoNames}
						previous={branchSection.rows[index - 1]}
						onOpenTarget={onOpenTarget}
					/>
				)}
			/>
		),
		subagents: (
			<SubagentsSection
				{...getSectionProps("subagents")}
				subagents={overview.subagents}
			/>
		),
		attachments: (
			<ChatOverviewCardAttachments
				{...getSectionProps("attachments")}
				attachments={overview.attachments}
				hasEvictedAttachments={overview.hasEvictedAttachments}
				earlierAttachmentsRequest={earlierAttachmentsRequest}
			/>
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

type RepoRowProps = {
	repo: OverviewRepo;
	onOpenTarget: ChatOverviewCardViewProps["onOpenTarget"];
};

const RepoRow: React.FC<RepoRowProps> = ({ repo, onOpenTarget }) => (
	<OverviewRow
		icon={FolderGit2Icon}
		label={repo.name}
		subtitle={
			repo.lastKnown ? "Last known repository" : repo.branch || "No branch"
		}
		detail={
			!repo.lastKnown && (
				<span className="shrink-0 tabular-nums">
					<RepoDiffStat {...repo} />
				</span>
			)
		}
		onClick={
			!repo.lastKnown && hasChanges(repo)
				? () =>
						onOpenTarget({
							tabId: "git",
							view: { type: "local", repoRoot: repo.root },
						})
				: undefined
		}
	/>
);

type BranchRowProps = {
	row: OverviewBranch;
	previous: OverviewBranch | undefined;
	showRepoNames: boolean;
	onOpenTarget: ChatOverviewCardViewProps["onOpenTarget"];
};

// Keep the repository label beside its first row rather than wrapping a
// group. A live reorder can split or join groups without remounting rows.
const BranchRow: React.FC<BranchRowProps> = ({
	row,
	previous,
	showRepoNames,
	onOpenTarget,
}) => {
	const repoLabel = showRepoNames
		? (row.repo?.label ?? "Unknown repository")
		: undefined;
	const startsGroup = !previous || previous.repo?.id !== row.repo?.id;
	return (
		<>
			{repoLabel && startsGroup && (
				<span
					aria-hidden
					className={cn(
						"mx-1.5 my-1 flex items-center gap-1 self-start rounded-md px-2 py-1",
						"bg-surface-tertiary text-xs text-content-secondary",
					)}
				>
					<FolderGit2Icon className="size-3 shrink-0" />
					<span className="wrap-anywhere">{repoLabel}</span>
				</span>
			)}
			<BranchAction
				row={row}
				repoLabel={repoLabel}
				onOpenTarget={onOpenTarget}
			/>
		</>
	);
};

type BranchActionProps = Pick<BranchRowProps, "row" | "onOpenTarget"> & {
	repoLabel: string | undefined;
};

const BranchAction: React.FC<BranchActionProps> = ({
	row,
	repoLabel,
	onOpenTarget,
}) => {
	const { state, status } = row;
	const baseIconConfig = getPRIconConfig(status) ?? {
		icon: GitBranchIcon,
		className: undefined,
		label: undefined,
	};
	const iconConfig =
		state === "approved"
			? {
					...baseIconConfig,
					icon: CircleCheckIcon,
					label: "Pull request approved",
				}
			: baseIconConfig;
	const isPullRequest = !["branch", "detached"].includes(state);
	const showStats = isPullRequest && hasChanges(status);
	return (
		<OverviewPullRequestMenu
			url={isPullRequest && row.isSelectable ? status.url : undefined}
		>
			<OverviewRow
				icon={iconConfig.icon}
				iconClassName={iconConfig.className}
				iconLabel={iconConfig.label}
				label={row.label}
				subtitle={row.subtitle}
				detail={
					<>
						{repoLabel && <span className="sr-only">{repoLabel}</span>}
						{showStats && (
							<span className="flex h-lh shrink-0 items-center self-start tabular-nums">
								<DiffStatsText
									additions={status.additions}
									deletions={status.deletions}
								/>
							</span>
						)}
					</>
				}
				onClick={
					row.isSelectable
						? () =>
								onOpenTarget({
									tabId: "git",
									view: { type: "remote", refId: row.id },
								})
						: undefined
				}
			/>
		</OverviewPullRequestMenu>
	);
};

type AutomationsSectionProps = Omit<
	ChatOverviewCardSectionProps,
	"children"
> & {
	automations: ChatOverview["automations"];
};

const AutomationsSection: React.FC<AutomationsSectionProps> = ({
	automations,
	...sectionProps
}) => {
	if (!Array.isArray(automations)) {
		return (
			<ChatOverviewCardSection {...sectionProps}>
				{automations?.status === "unavailable" && (
					<OverviewErrorAlert
						error="Failed to check automations"
						isRetrying={automations.isRetrying}
						onRetry={automations.retry}
					/>
				)}
			</ChatOverviewCardSection>
		);
	}
	return (
		<OverviewListSection
			{...sectionProps}
			items={automations}
			render={(item) => (
				<OverviewRow
					key={item.id}
					icon={item.kind === "schedule" ? ClockIcon : ZapIcon}
					iconLabel={item.kind === "schedule" ? "Scheduled" : "MCP event"}
					label={item.name}
					subtitle={item.createdChat ? "Created this chat" : undefined}
					to={buildAgentAutomationEditPath(item)}
					detail={
						!item.enabled && (
							<span className="text-xs text-content-secondary">Paused</span>
						)
					}
				/>
			)}
		/>
	);
};

type SubagentsSectionProps = Omit<
	ChatOverviewCardSectionProps,
	"detail" | "children"
> & { subagents: readonly OverviewSubagent[] };

const SubagentsSection: React.FC<SubagentsSectionProps> = ({
	subagents,
	...sectionProps
}) => {
	// Children arrive newest first. A stable sort lets old errors roll off
	// with the rest of the history without hiding active work.
	const mostUrgentFirst = subagents.toSorted(
		(a, b) => getSubagentRank(a.status) - getSubagentRank(b.status),
	);
	return (
		<ChatOverviewCardSection
			{...sectionProps}
			detail={getSubagentsDetail(subagents)}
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

const getSubagentsDetail = (subagents: readonly OverviewSubagent[]): string => {
	const activeCount = subagents.filter(({ status }) => isActive(status)).length;
	// An error is neither active nor idle.
	if (activeCount > 0 || subagents.some(({ status }) => status === "error")) {
		return `${activeCount} of ${subagents.length} active`;
	}
	return subagents.length === 1 ? "Idle" : `All ${subagents.length} idle`;
};

const isActive = (status: ChatStatus) =>
	status !== "waiting" && status !== "error";

const getSubagentRank = (status: ChatStatus): number => {
	if (status === "requires_action") return 0;
	return isActive(status) ? 1 : 2;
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
	const { isTruncated, observe: observeText } = useIsTruncated();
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
			{detail}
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
