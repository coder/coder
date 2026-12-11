import { useSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	ArrowDownIcon,
	ArrowUpIcon,
	ChevronDownIcon,
	ChevronRightIcon,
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
import type { OverviewSectionDragData } from "../utils/overviewSectionDrag";
import {
	type OverviewSectionId,
	overviewSectionNames,
} from "../utils/overviewSections";

type MoveSection = (from: number, to: number) => void;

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
	/** Follows the section's name in its heading. */
	detail?: string;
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
								// A screen reader clicks with no press first. Space never
								// clicks here: dnd-kit cancels its keydown to pick up or drop
								// a keyboard drag, and browsers then skip the click.
								onClick={() => {
									const pressClosedMenu = wasMenuOpenAtPress.current;
									wasMenuOpenAtPress.current = false;
									if (!pressClosedMenu) {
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
	"section" | "detail" | "collapsed" | "onToggle" | "children"
> & {
	sectionRef?: React.RefCallback<HTMLElement>;
	isDragging?: boolean;
	/** Sits at the right of the heading. */
	controls?: React.ReactNode;
};

const SectionFrame: React.FC<SectionFrameProps> = ({
	section,
	detail,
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
								{overviewSectionNames[section]}
								{detail && ` · ${detail}`}
							</span>
							<ChevronIcon aria-hidden className="size-3.5 shrink-0" />
						</CollapsibleTrigger>
					</h3>
					{controls}
				</div>
				<CollapsibleContent className="flex flex-col">
					{children}
				</CollapsibleContent>
			</section>
		</Collapsible>
	);
};
