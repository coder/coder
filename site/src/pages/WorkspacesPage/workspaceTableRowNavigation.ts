import type React from "react";

const WORKSPACE_TABLE_FOCUSABLE_SELECTORS = [
	"a[href]",
	"button",
	"input",
	"[tabindex]",
];

const getWorkspaceTableFocusables = (root: Element): HTMLElement[] =>
	Array.from(
		root.querySelectorAll<HTMLElement>(WORKSPACE_TABLE_FOCUSABLE_SELECTORS),
	).filter((element) => element.tabIndex >= 0 && !element.matches(":disabled"));

type Column = {
	cellIndex: number;
	controlIndex: number;
	// The last cell holds right-aligned row actions whose count varies, so a move
	// from its last control targets the last control.
	fromEnd: boolean;
};

const findTargetControl = (
	row: HTMLTableRowElement,
	{ cellIndex, controlIndex, fromEnd }: Column,
): HTMLElement | undefined => {
	const cells = Array.from(row.cells);
	// Prefer the same cell, then the nearest cell, checking left before right.
	for (let distance = 0; distance < cells.length; distance++) {
		for (const index of [cellIndex - distance, cellIndex + distance]) {
			const cell = cells[index];
			if (!cell) {
				continue;
			}
			const controls = getWorkspaceTableFocusables(cell);
			if (controls.length > 0) {
				const lastIndex = controls.length - 1;
				return controls[
					fromEnd ? lastIndex : Math.min(controlIndex, lastIndex)
				];
			}
		}
	}
	return undefined;
};

// Keeps the column when a move lands in another cell because the target row
// has no control in it.
const columnMemory = new WeakMap<
	HTMLTableSectionElement,
	Column & { control: HTMLElement }
>();

/**
 * Attach to a tbody's onKeyDownCapture so ArrowUp and ArrowDown reach it before
 * controls that bind them, such as menu triggers, which never receive them.
 * Rows must not contain text entry controls.
 */
export const handleWorkspaceTableRowNavigation = (
	event: React.KeyboardEvent<HTMLTableSectionElement>,
) => {
	if (event.key !== "ArrowDown" && event.key !== "ArrowUp") {
		return;
	}
	const target = event.target;
	if (
		event.altKey ||
		event.ctrlKey ||
		event.metaKey ||
		event.shiftKey ||
		!(target instanceof HTMLElement)
	) {
		return;
	}

	// Portaled menus and dialogs bubble through the row in React, but their
	// targets are not in a row of this tbody.
	const tbody = event.currentTarget;
	const cell = target.closest("td, th");
	const row = cell?.parentElement;
	const rows = Array.from(tbody.rows);
	const rowIndex = row instanceof HTMLTableRowElement ? rows.indexOf(row) : -1;
	if (!(cell instanceof HTMLTableCellElement) || rowIndex === -1) {
		return;
	}
	event.stopPropagation();

	const memory = columnMemory.get(tbody);
	const controls = getWorkspaceTableFocusables(cell);
	const column: Column =
		memory?.control === target
			? memory
			: {
					cellIndex: cell.cellIndex,
					controlIndex: Math.max(controls.indexOf(target), 0),
					fromEnd: !cell.nextElementSibling && controls.at(-1) === target,
				};

	const direction = event.key === "ArrowDown" ? 1 : -1;
	for (
		let index = rowIndex + direction;
		index >= 0 && index < rows.length;
		index += direction
	) {
		const control = findTargetControl(rows[index], column);
		if (control) {
			event.preventDefault();
			columnMemory.set(tbody, { ...column, control });
			control.focus();
			return;
		}
	}
};
