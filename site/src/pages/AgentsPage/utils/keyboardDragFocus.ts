import type { DragDropManager } from "@dnd-kit/react";
import { isSortable } from "@dnd-kit/react/sortable";

/**
 * dnd-kit sorts by moving the dragged element once the drag renders, which
 * takes the focus from a keyboard drag, so the handle takes it back after
 * that move.
 */
export const refocusKeyboardDragHandle = (manager: DragDropManager): void => {
	const { source, activatorEvent } = manager.dragOperation;
	const handle = source?.handle;
	if (
		!(activatorEvent instanceof KeyboardEvent) ||
		!isSortable(source) ||
		!(handle instanceof HTMLElement)
	) {
		return;
	}
	void manager.renderer.rendering.then(() => setTimeout(() => handle.focus()));
};
