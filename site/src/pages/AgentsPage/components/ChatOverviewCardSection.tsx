import { useSortable } from "@dnd-kit/react/sortable";
import { cn } from "cn";
import {
	ChevronDownIcon,
	ChevronRightIcon,
	GripVerticalIcon,
} from "lucide-react";
import { useId } from "react";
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

/** What every section of the card takes, whatever its rows are. */
export type ChatOverviewCardSectionProps = React.PropsWithChildren<{
	section: OverviewSectionId;
	/** The section's place among the sections the card shows. */
	index: number;
	/** Follows the section's name in its heading. */
	detail?: string;
	collapsed: boolean;
	onToggle: () => void;
}>;

/**
 * A named section whose heading shows and hides its rows. The handle beside
 * the heading drags the section to another place in the card.
 */
export const ChatOverviewCardSection: React.FC<
	ChatOverviewCardSectionProps
> = ({ section, index, detail, collapsed, onToggle, children }) => {
	const headingId = useId();
	const name = overviewSectionNames[section];
	const { ref, handleRef, isDragging, isDropping } = useSortable({
		id: section,
		index,
		data: { name } satisfies OverviewSectionDragData,
	});
	const ChevronIcon = collapsed ? ChevronRightIcon : ChevronDownIcon;
	return (
		<Collapsible asChild open={!collapsed} onOpenChange={onToggle}>
			<section
				ref={ref}
				aria-labelledby={headingId}
				className={cn(
					"group/section flex flex-col bg-surface-secondary px-1.5 py-2",
					isDragging && "opacity-50",
				)}
			>
				<div className="flex items-center gap-1 pr-1.5">
					<h3 id={headingId} className="m-0 flex min-w-0 flex-1">
						<CollapsibleTrigger className="flex min-w-0 cursor-pointer items-center gap-1 rounded-md px-1.5 text-left text-xs font-medium leading-6 text-content-secondary hover:text-content-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link">
							<span className="truncate">
								{name}
								{detail && ` · ${detail}`}
							</span>
							<ChevronIcon aria-hidden className="size-3.5 shrink-0" />
						</CollapsibleTrigger>
					</h3>
					{/* Hidden handles leave the tab order. Hiding waits 150ms, so
					    Tab can still reach the handle from the heading that was
					    showing it. */}
					<button
						ref={handleRef}
						type="button"
						aria-label={`Reorder ${name}`}
						className={cn(
							"invisible flex size-6 shrink-0 cursor-grab items-center justify-center rounded-md text-content-secondary transition-[visibility] duration-150",
							"hover:text-content-primary focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link",
							"group-hover/section:visible group-hover/section:transition-none",
							"group-has-focus-visible/section:visible group-has-focus-visible/section:transition-none",
							"[@media(hover:none)]:visible",
							(isDragging || isDropping) && "visible transition-none",
						)}
					>
						<GripVerticalIcon aria-hidden className="size-4" />
					</button>
				</div>
				<CollapsibleContent className="flex flex-col">
					{children}
				</CollapsibleContent>
			</section>
		</Collapsible>
	);
};
