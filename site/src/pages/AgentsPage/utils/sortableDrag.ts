import {
	type DragDropManager,
	PointerActivationConstraints,
} from "@dnd-kit/dom";
import { KeyboardSensor, PointerSensor } from "@dnd-kit/react";
import { isSortable } from "@dnd-kit/react/sortable";

/**
 * Sensors for a drag handle that also responds to a click and to Enter: a
 * mouse drag starts after 5 pixels, a touch drag after a long press, and a
 * keyboard drag only on Space.
 */
export const clickableHandleDragSensors = [
	PointerSensor.configure({
		activationConstraints: (event) =>
			event.pointerType === "touch"
				? [new PointerActivationConstraints.Delay({ value: 200, tolerance: 5 })]
				: [new PointerActivationConstraints.Distance({ value: 5 })],
	}),
	KeyboardSensor.configure({
		keyboardCodes: {
			...KeyboardSensor.defaults.keyboardCodes,
			start: ["Space"],
		},
	}),
];

/**
 * dnd-kit sorts a list by moving the dragged element once the drag renders,
 * which takes the focus from a keyboard drag, so the handle takes it back
 * after that move.
 */
export const refocusKeyboardSortableDrag = (manager: DragDropManager): void => {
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
