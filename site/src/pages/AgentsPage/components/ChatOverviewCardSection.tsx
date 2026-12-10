import { useSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	ArrowDownIcon,
	ArrowUpIcon,
	ChevronDownIcon,
	ChevronRightIcon,
	GripVerticalIcon,
	type LucideIcon,
} from "lucide-react";
import { useId, useState } from "react";
import { Button, type ButtonProps } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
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
 * A named section whose heading shows and hides its rows. While the order can
 * change, controls beside the heading move the section to another place in
 * the card: the arrows by one place, and the handle by dragging.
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
	// Moving the section's element drops the focus, and React can only return
	// it to an arrow that is still shown. So after a keyboard press the
	// controls stay shown until the focus leaves them.
	const [keepsControlsShown, setKeepsControlsShown] = useState(false);
	const moveByArrow = (to: number, isKeyboardPress: boolean) => {
		setKeepsControlsShown(isKeyboardPress);
		onMove(index, to);
	};
	return (
		<SectionFrame
			{...props}
			sectionRef={ref}
			isDragging={isDragging}
			controls={
				// Hidden controls leave the tab order. Hiding waits 150ms, so Tab
				// can still reach them from the heading that showed them.
				<div
					className={cn(
						"invisible flex shrink-0 items-center transition-[visibility] duration-150",
						"group-hover/section:visible group-hover/section:transition-none",
						"group-has-focus-visible/section:visible group-has-focus-visible/section:transition-none",
						"[@media(hover:none)]:visible",
						(isDragging || isDropping || keepsControlsShown) &&
							"visible transition-none",
					)}
					onBlur={(event) => {
						// Setting the state when it is already false still renders,
						// which hides the handle before a drop returns the focus.
						if (
							keepsControlsShown &&
							!event.currentTarget.contains(event.relatedTarget)
						) {
							setKeepsControlsShown(false);
						}
					}}
				>
					{/* Hidden in a drag, when `index` is still the place it began. */}
					<div className={cn("flex", isDragging && "invisible")}>
						<MoveSectionButton
							label={`Move ${name} up`}
							icon={ArrowUpIcon}
							isDisabled={index === 0}
							onMove={(isKeyboardPress) =>
								moveByArrow(index - 1, isKeyboardPress)
							}
						/>
						<MoveSectionButton
							label={`Move ${name} down`}
							icon={ArrowDownIcon}
							isDisabled={index === count - 1}
							onMove={(isKeyboardPress) =>
								moveByArrow(index + 1, isKeyboardPress)
							}
						/>
					</div>
					<SectionControl
						ref={handleRef}
						aria-label={`Reorder ${name}`}
						className="cursor-grab"
					>
						<GripVerticalIcon aria-hidden />
					</SectionControl>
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
					"group/section flex flex-col bg-surface-tertiary px-1.5 py-2",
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
		className="mx-1.5 mt-1 border-border-secondary"
	>
		{showAll ? "Show fewer" : `Show ${hiddenCount} more`}
		<span className="sr-only">
			{" "}
			{overviewSectionNames[section].toLowerCase()}
		</span>
	</Button>
);

type MoveSectionButtonProps = {
	label: string;
	icon: LucideIcon;
	/** The section is already first, or last, so it cannot move this way. */
	isDisabled: boolean;
	onMove: (isKeyboardPress: boolean) => void;
};

/**
 * Moves the section one place without a drag. At the first or last place the
 * button is `aria-disabled` instead of `disabled`, so it keeps the focus after
 * it moves its section there.
 */
const MoveSectionButton: React.FC<MoveSectionButtonProps> = ({
	label,
	icon: Icon,
	isDisabled,
	onMove,
}) => (
	<SectionControl
		aria-label={label}
		aria-disabled={isDisabled}
		// A click that a key press sends has no click count.
		onClick={isDisabled ? undefined : (event) => onMove(event.detail === 0)}
	>
		<Icon aria-hidden />
	</SectionControl>
);

const SectionControl: React.FC<ButtonProps> = ({ className, ...props }) => (
	<Button
		variant="subtle"
		size="icon"
		className={cn("size-6 px-0", className)}
		{...props}
	/>
);
