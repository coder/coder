import { useSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	ArrowDownIcon,
	ArrowUpIcon,
	ChevronDownIcon,
	ChevronRightIcon,
	FolderGit2Icon,
	GripVerticalIcon,
} from "lucide-react";
import { useId, useRef, useState } from "react";
import { Button } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import type { OverviewBranchRepo } from "../utils/overviewBranches";
import type { OverviewSectionDragData } from "../utils/overviewSectionDrag";
import {
	type OverviewSectionId,
	overviewSectionNames,
} from "../utils/overviewSections";

type MoveSection = (from: number, to: number) => void;

/** Rows a list section shows until its toggle shows all of them. */
export const OVERVIEW_MAX_LIST_ROWS = 3;

/** What every section of the card takes, whatever its rows are. */
export type ChatOverviewCardSectionProps = React.PropsWithChildren<{
	section: OverviewSectionId;
	/** The section's place among the sections the card shows. */
	index: number;
	/** How many sections the card shows. */
	count: number;
	/**
	 * Moves the shown section at one index to another. Absent when the order
	 * cannot change, which leaves the section without reorder controls.
	 */
	onMove: MoveSection | undefined;
	/** The heading's text, in place of the section's name. */
	title?: string;
	/** Follows the section's name in its heading. */
	detail?: string;
	/** Controls for the section's rows, at the right of the heading. */
	actions?: React.ReactNode;
	collapsed: boolean;
	onToggle: () => void;
}>;

/**
 * A named section whose heading shows and hides its rows. With `onMove`, a
 * handle beside the heading reorders the section: dragging it moves the
 * section anywhere, and its menu moves the section one place.
 */
export const ChatOverviewCardSection: React.FC<
	ChatOverviewCardSectionProps
> = ({ onMove, ...props }) =>
	onMove ? (
		<SortableSection {...props} onMove={onMove} />
	) : (
		<SectionFrame {...props} />
	);

type SortableSectionProps = Omit<ChatOverviewCardSectionProps, "onMove"> & {
	onMove: MoveSection;
};

// dnd-kit makes a sortable without a handle a drag button as a whole, so only
// a section that renders its handle registers as one.
const SortableSection: React.FC<SortableSectionProps> = ({
	index,
	count,
	onMove,
	...props
}) => {
	const name = overviewSectionNames[props.section];
	const { ref, handleRef, isDragging, isDropping } = useSortable({
		id: props.section,
		index,
		data: { name } satisfies OverviewSectionDragData,
	});
	const [isMenuOpen, setIsMenuOpen] = useState(false);
	const [keepsHandleShownWhileMenuOpen, setKeepsHandleShownWhileMenuOpen] =
		useState(false);
	const changeMenuOpen = (open: boolean) => {
		setIsMenuOpen(open);
		if (open) {
			setKeepsHandleShownWhileMenuOpen(true);
		}
	};
	const wasMenuOpenAtPress = useRef(false);
	const [keepsHandleShownAfterMove, setKeepsHandleShownAfterMove] =
		useState(false);
	const moveByMenu = (to: number) => {
		setKeepsHandleShownAfterMove(true);
		onMove(index, to);
	};
	return (
		<SectionFrame
			{...props}
			sectionRef={ref}
			isDragging={isDragging}
			controls={
				<div
					className={cn(
						"invisible flex shrink-0 items-center transition-[visibility] duration-150",
						"group-hover/section:visible group-hover/section:transition-none",
						"group-has-focus-visible/section:visible group-has-focus-visible/section:transition-none",
						"[@media(hover:none)]:visible",
						(isDragging ||
							isDropping ||
							keepsHandleShownWhileMenuOpen ||
							keepsHandleShownAfterMove) &&
							"visible transition-none",
					)}
					onBlur={(event) => {
						if (!event.currentTarget.contains(event.target)) {
							return;
						}
						// Setting the state when it is already false still renders,
						// which hides the handle before a drop returns the focus.
						if (
							keepsHandleShownAfterMove &&
							!event.currentTarget.contains(event.relatedTarget)
						) {
							setKeepsHandleShownAfterMove(false);
						}
					}}
				>
					<DropdownMenu open={isMenuOpen} onOpenChange={changeMenuOpen}>
						<DropdownMenuTrigger asChild>
							<Button
								ref={handleRef}
								variant="subtle"
								size="icon"
								aria-label={`Reorder ${name}`}
								aria-roledescription="draggable menu button"
								className="size-6 cursor-grab px-0"
								onPointerDown={(event) => {
									wasMenuOpenAtPress.current = isMenuOpen;
									event.preventDefault();
								}}
								// A click count of 0 has no press before it, as from a screen
								// reader. Space never clicks: dnd-kit cancels its keydown to
								// pick up or drop a keyboard drag, so browsers skip the click.
								onClick={(event) => {
									if (event.detail === 0 || !wasMenuOpenAtPress.current) {
										changeMenuOpen(true);
									}
								}}
							>
								<GripVerticalIcon aria-hidden />
							</Button>
						</DropdownMenuTrigger>
						<DropdownMenuContent
							align="end"
							onCloseAutoFocus={() => setKeepsHandleShownWhileMenuOpen(false)}
						>
							<DropdownMenuItem
								disabled={index === 0}
								onSelect={() => moveByMenu(index - 1)}
							>
								<ArrowUpIcon aria-hidden />
								Move up
							</DropdownMenuItem>
							<DropdownMenuItem
								disabled={index === count - 1}
								onSelect={() => moveByMenu(index + 1)}
							>
								<ArrowDownIcon aria-hidden />
								Move down
							</DropdownMenuItem>
						</DropdownMenuContent>
					</DropdownMenu>
				</div>
			}
		/>
	);
};

type SectionFrameProps = Pick<
	ChatOverviewCardSectionProps,
	| "section"
	| "title"
	| "detail"
	| "actions"
	| "collapsed"
	| "onToggle"
	| "children"
> & {
	sectionRef?: React.RefCallback<HTMLElement>;
	isDragging?: boolean;
	/** Sits at the right of the heading, after `actions`. */
	controls?: React.ReactNode;
};

const SectionFrame: React.FC<SectionFrameProps> = ({
	section,
	title,
	detail,
	actions,
	collapsed,
	onToggle,
	sectionRef,
	isDragging = false,
	controls,
	children,
}) => {
	const headingId = useId();
	const ChevronIcon = collapsed ? ChevronRightIcon : ChevronDownIcon;
	return (
		<Collapsible asChild open={!collapsed} onOpenChange={onToggle}>
			<section
				ref={sectionRef}
				aria-labelledby={headingId}
				className={cn(
					// Its own background keeps the section opaque while it is
					// dragged over its siblings.
					"group/section flex flex-col bg-surface-secondary px-1.5 py-2",
					isDragging && "opacity-50",
				)}
			>
				<div className="flex items-center gap-1 pr-1">
					<h3 id={headingId} className="m-0 flex min-w-0 flex-1">
						<CollapsibleTrigger className="flex min-w-0 cursor-pointer items-center gap-1 rounded-md px-1.5 text-left text-xs font-medium leading-6 text-content-secondary hover:text-content-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link">
							<span className="truncate">
								{title ?? overviewSectionNames[section]}
								{detail && ` · ${detail}`}
							</span>
							<ChevronIcon aria-hidden className="size-3.5 shrink-0" />
						</CollapsibleTrigger>
					</h3>
					{actions}
					{controls}
				</div>
				<CollapsibleContent className="flex flex-col">
					{children}
				</CollapsibleContent>
			</section>
		</Collapsible>
	);
};

type RepoGroup = OverviewBranchRepo & {
	/** A repository can head several groups, so each uses its first row's key. */
	groupKey: string;
};

type OverviewListSectionProps<T> = Omit<
	ChatOverviewCardSectionProps,
	"children"
> & {
	items: readonly T[];
	render: (item: T) => React.ReactNode;
	groupByRepo?: (item: T) => RepoGroup;
};

/**
 * Cap the list across repositories and group only adjacent rows so a busy
 * repo cannot hide a higher priority row. Keep the toggle mounted after
 * expansion so it retains focus.
 */
export const OverviewListSection = <T,>({
	items,
	render,
	groupByRepo,
	...sectionProps
}: OverviewListSectionProps<T>) => {
	const [showAll, setShowAll] = useState(false);
	const hiddenCount = items.length - OVERVIEW_MAX_LIST_ROWS;
	const visible = showAll ? items : items.slice(0, OVERVIEW_MAX_LIST_ROWS);
	const groups: (RepoGroup & { rows: T[] })[] = [];
	if (groupByRepo) {
		for (const item of visible) {
			const repo = groupByRepo(item);
			const last = groups.at(-1);
			if (last?.id === repo.id) {
				last.rows.push(item);
			} else {
				groups.push({ ...repo, rows: [item] });
			}
		}
	}
	return (
		<ChatOverviewCardSection {...sectionProps}>
			{groupByRepo
				? groups.map(({ groupKey, label, rows }) => (
						<div
							key={groupKey}
							role="group"
							aria-label={label}
							className="flex flex-col"
						>
							<span
								className={cn(
									"mx-1.5 my-1 flex items-center gap-1 self-start rounded-md px-2 py-1",
									"bg-surface-tertiary text-xs text-content-secondary",
								)}
							>
								<FolderGit2Icon aria-hidden className="size-3 shrink-0" />
								<span className="wrap-anywhere">{label}</span>
							</span>
							{rows.map(render)}
						</div>
					))
				: visible.map(render)}
			{hiddenCount > 0 && (
				<ChatOverviewCardRowsToggle
					section={sectionProps.section}
					hiddenCount={hiddenCount}
					showAll={showAll}
					onToggle={() => setShowAll(!showAll)}
				/>
			)}
		</ChatOverviewCardSection>
	);
};

const rowNames: Record<OverviewSectionId, string> = {
	repositories: "repository",
	pull_requests: "branch",
	subagents: "subagent",
	attachments: "attachment",
};

type ChatOverviewCardRowsToggleProps = {
	section: OverviewSectionId;
	hiddenCount: number;
	showAll: boolean;
	onToggle: () => void;
};

/**
 * Shows and hides the rows past a section's cap. Hidden text adds the section
 * to its name.
 */
export const ChatOverviewCardRowsToggle: React.FC<
	ChatOverviewCardRowsToggleProps
> = ({ section, hiddenCount, showAll, onToggle }) => (
	<Button
		variant="outline"
		size="sm"
		aria-expanded={showAll}
		onClick={onToggle}
		className="mx-1.5 mt-1"
	>
		{showAll ? "Show fewer" : `Show ${hiddenCount} more`}{" "}
		<span className="sr-only">
			{hiddenCount === 1 && !showAll
				? rowNames[section]
				: overviewSectionNames[section].toLowerCase()}
		</span>
	</Button>
);
