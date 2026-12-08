import { RestrictToVerticalAxis } from "@dnd-kit/abstract/modifiers";
import { Accessibility } from "@dnd-kit/dom";
import {
	DragDropProvider,
	type DragEndEvent,
	type DragOverEvent,
	type DragStartEvent,
} from "@dnd-kit/react";
import { isSortable, useSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	ArrowDownIcon,
	ArrowUpIcon,
	ChevronDownIcon,
	GripVerticalIcon,
	type LucideIcon,
} from "lucide-react";
import { useId } from "react";
import type { ChatOverviewSection } from "#/api/typesGenerated";
import { Button, type ButtonProps } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import { refocusKeyboardDragHandle } from "../utils/keyboardDragFocus";

const draggedSectionName = (
	data: Record<string, unknown> | undefined,
): string => (typeof data?.name === "string" ? data.name : "Section");

/** Names the section in the drag announcements, where the default names its ID. */
const sectionDragAccessibility = Accessibility.configure({
	announcements: {
		dragstart: ({ operation: { source } }: DragStartEvent) =>
			`Picked up ${draggedSectionName(source?.data)}.`,
		dragover: ({ operation: { source, target } }: DragOverEvent) =>
			isSortable(target)
				? `${draggedSectionName(source?.data)} is at position ${target.index + 1}.`
				: undefined,
		dragend: ({ operation: { source }, canceled }: DragEndEvent) =>
			canceled
				? `Moving ${draggedSectionName(source?.data)} was canceled.`
				: `${draggedSectionName(source?.data)} was dropped.`,
	},
	screenReaderInstructions: {
		draggable:
			"To pick up a section, press Space. Use the arrow keys to move it, Space to drop it, or Escape to cancel.",
	},
});

type SortableOverviewSectionsProps = React.PropsWithChildren<{
	/** Both indexes count the sections the card shows. */
	onMove?: (fromIndex: number, toIndex: number) => void;
}>;

/** Lets the sections inside it be dragged to another place, up or down. */
export const SortableOverviewSections: React.FC<
	SortableOverviewSectionsProps
> = ({ onMove, children }) => (
	<DragDropProvider
		plugins={(defaults) => [
			...defaults.filter((plugin) => plugin !== Accessibility),
			sectionDragAccessibility,
		]}
		modifiers={[RestrictToVerticalAxis]}
		onDragOver={(_event, manager) => refocusKeyboardDragHandle(manager)}
		onDragEnd={({ operation: { source }, canceled }) => {
			if (
				canceled ||
				!isSortable(source) ||
				source.index === source.initialIndex
			) {
				return;
			}
			onMove?.(source.initialIndex, source.index);
		}}
	>
		{children}
	</DragDropProvider>
);

/** `index` and `count` count the sections the card shows. */
export type OverviewSectionState = {
	id: ChatOverviewSection;
	index: number;
	count: number;
	isCollapsed: boolean;
	onToggle: () => void;
	/** Absent when the section cannot move, which hides its reorder controls. */
	onMove?: SortableOverviewSectionsProps["onMove"];
};

type OverviewSectionProps = React.PropsWithChildren<
	OverviewSectionState & {
		title: string;
		/**
		 * The section's plain name, for its reorder controls and the drag
		 * announcements. Defaults to the title.
		 */
		name?: string;
	}
>;

/**
 * The heading collapses and expands the section's rows. The controls after
 * it move the section to another place in the card: the arrows by one place,
 * and the handle by dragging.
 */
export const OverviewSection: React.FC<OverviewSectionProps> = ({
	id,
	index,
	count,
	title,
	name = title,
	isCollapsed,
	onToggle,
	onMove,
	children,
}) => {
	const headingId = useId();
	const { ref, handleRef, isDragging } = useSortable({
		id,
		index,
		disabled: !onMove,
		data: { name },
	});
	return (
		<Collapsible asChild open={!isCollapsed} onOpenChange={onToggle}>
			<section
				ref={ref}
				aria-labelledby={headingId}
				className={cn(
					"group/section flex flex-col px-2.5 py-2",
					isDragging &&
						"rounded-lg bg-surface-secondary shadow-md ring-1 ring-border",
				)}
			>
				<div className="flex items-center justify-between gap-1">
					<h3 id={headingId} className="m-0 flex min-w-0 text-sm font-normal">
						<CollapsibleTrigger
							className={cn(
								"group flex min-w-0 items-center gap-1 rounded-md px-1.5 py-1 text-left",
								"text-content-secondary hover:text-content-primary",
								"focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
							)}
						>
							<span className="truncate">{title}</span>
							<ChevronDownIcon
								aria-hidden
								className="size-4 shrink-0 transition-transform group-data-[state=closed]:-rotate-90"
							/>
						</CollapsibleTrigger>
					</h3>
					{onMove && (
						<div
							className={cn(
								"flex shrink-0 items-center opacity-0",
								"group-hover/section:opacity-100 has-focus-visible:opacity-100 [@media(hover:none)]:opacity-100",
								isDragging && "opacity-100",
							)}
						>
							{/* Hidden in a drag, when `index` is still the place it began. */}
							<div className={cn("flex", isDragging && "invisible")}>
								<MoveSectionButton
									label={`Move ${name} up`}
									icon={ArrowUpIcon}
									isDisabled={index === 0}
									onMove={() => onMove(index, index - 1)}
								/>
								<MoveSectionButton
									label={`Move ${name} down`}
									icon={ArrowDownIcon}
									isDisabled={index === count - 1}
									onMove={() => onMove(index, index + 1)}
								/>
							</div>
							<SectionControl
								ref={handleRef}
								aria-label={`Reorder ${name}`}
								className="cursor-grab active:cursor-grabbing"
							>
								<GripVerticalIcon aria-hidden />
							</SectionControl>
						</div>
					)}
				</div>
				<CollapsibleContent className="flex flex-col">
					{children}
				</CollapsibleContent>
			</section>
		</Collapsible>
	);
};

type MoveSectionButtonProps = {
	label: string;
	icon: LucideIcon;
	/** The section is already first, or last, so it cannot move this way. */
	isDisabled: boolean;
	onMove: () => void;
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
		onClick={isDisabled ? undefined : onMove}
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
