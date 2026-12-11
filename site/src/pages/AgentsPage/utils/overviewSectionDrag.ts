import { Accessibility, type DragDropManager } from "@dnd-kit/dom";
import type {
	DragEndEvent,
	DragOverEvent,
	DragStartEvent,
} from "@dnd-kit/react";
import { isSortable } from "@dnd-kit/react/sortable";

/** What each section attaches to its drag, for the announcements. */
export type OverviewSectionDragData = { name: string };

const nameOf = (
	source: DragStartEvent["operation"]["source"],
): string | undefined => {
	const name: unknown = source?.data.name;
	return typeof name === "string" ? name : undefined;
};

/**
 * Announces a section drag by the section's name. dnd-kit's default text
 * reads out the section IDs instead.
 */
export const overviewSectionDragAccessibility = Accessibility.configure({
	screenReaderInstructions: {
		draggable:
			"To open a menu that moves the section up or down, press Enter. To pick it up, press Space, then use the arrow keys to move it, Space to drop it, or Escape to cancel.",
	},
	announcements: {
		dragstart: ({ operation: { source } }: DragStartEvent) => {
			const name = nameOf(source);
			return name && `Picked up section ${name}.`;
		},
		dragover: (
			{ operation: { source, target } }: DragOverEvent,
			manager: DragDropManager,
		) => {
			const name = nameOf(source);
			if (!name || !isSortable(target)) {
				return undefined;
			}
			const sectionCount = [...manager.registry.draggables].length;
			return `Section ${name} is at position ${target.index + 1} of ${sectionCount}.`;
		},
		dragend: ({ operation: { source }, canceled }: DragEndEvent) => {
			const name = nameOf(source);
			if (!name) {
				return undefined;
			}
			return canceled
				? `Moving section ${name} was canceled.`
				: `Section ${name} was dropped.`;
		},
	},
});
