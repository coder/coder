import type React from "react";

// Holds the tabindex a control had before its row left the Tab order, or ""
// when it had no tabindex attribute.
const SAVED_TAB_INDEX_ATTRIBUTE = "data-row-tab-index";

const getRowControls = (root: Element): HTMLElement[] =>
	Array.from(
		root.querySelectorAll<HTMLElement>("a[href], button, input, [tabindex]"),
	).filter(
		(element) =>
			(element.tabIndex >= 0 ||
				element.hasAttribute(SAVED_TAB_INDEX_ATTRIBUTE)) &&
			!element.matches(":disabled"),
	);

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
			const controls = getRowControls(cell);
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
export const handleTableRowNavigation = (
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
	const controls = getRowControls(cell);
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

const setInTabOrder = (control: HTMLElement, inTabOrder: boolean) => {
	const saved = control.getAttribute(SAVED_TAB_INDEX_ATTRIBUTE);
	if (inTabOrder && saved !== null) {
		if (saved === "") {
			control.removeAttribute("tabindex");
		} else {
			control.setAttribute("tabindex", saved);
		}
		control.removeAttribute(SAVED_TAB_INDEX_ATTRIBUTE);
	} else if (!inTabOrder && control.tabIndex >= 0) {
		control.setAttribute(
			SAVED_TAB_INDEX_ATTRIBUTE,
			control.getAttribute("tabindex") ?? "",
		);
		control.setAttribute("tabindex", "-1");
	}
};

/**
 * A tbody ref callback that keeps only the active row's controls in the Tab
 * order, so Tab leaves the table after one row. The row that last had focus is
 * active, or the first row with controls.
 */
export const attachTableRowTabStop = (tbody: HTMLTableSectionElement) => {
	let activeRow: HTMLTableRowElement | undefined;
	const sync = () => {
		observer.disconnect();
		const rows = Array.from(tbody.rows).filter(
			(row) => getRowControls(row).length > 0,
		);
		// If the active row is gone or has no enabled controls, the first row holds
		// the tab stop.
		const tabStopRow =
			activeRow && rows.includes(activeRow) ? activeRow : rows[0];
		for (const row of rows) {
			for (const control of getRowControls(row)) {
				setInTabOrder(control, row === tabStopRow);
			}
		}
		observer.observe(tbody, {
			subtree: true,
			childList: true,
			attributeFilter: ["disabled", "href", "tabindex"],
		});
	};
	// Rerun when React adds rows, enables controls, or resets a tabindex.
	const observer = new MutationObserver(sync);
	const onFocusIn = (event: FocusEvent) => {
		const row =
			event.target instanceof Element ? event.target.closest("tr") : null;
		if (row && row !== activeRow && row.parentElement === tbody) {
			activeRow = row;
			sync();
		}
	};

	sync();
	tbody.addEventListener("focusin", onFocusIn);
	return () => {
		observer.disconnect();
		tbody.removeEventListener("focusin", onFocusIn);
	};
};
