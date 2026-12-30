import { Component } from "react";
import type { TimelineRow } from "./timelineRows";
import { rowMessageIds, type TimelineItem } from "./workingBlockGrouping";

type KeyedItem = TimelineItem & { itemKey: string };

const memberIdsOf = (item: TimelineItem, rows: readonly TimelineRow[]) =>
	item.type === "block"
		? item.block.memberIds
		: rowMessageIds(rows[item.slice.rowIndex]);

type FoldFocusRestorerProps = {
	items: readonly KeyedItem[];
	rows: readonly TimelineRow[];
};

type LostFocus = {
	control: Element;
	scrollerContent: Element;
	memberIds: readonly number[];
};

/**
 * An ended turn's fold unmounts the content the reader had focused. A class,
 * so getSnapshotBeforeUpdate reads that focus before the commit.
 */
export class FoldFocusRestorer extends Component<FoldFocusRestorerProps> {
	getSnapshotBeforeUpdate(previous: FoldFocusRestorerProps): LostFocus | null {
		const control = document.activeElement;
		const itemElement = control?.closest("[data-message-id]");
		if (!control || !itemElement?.parentElement) {
			return null;
		}
		const itemKey = itemElement.getAttribute("data-message-id");
		const focusedItem = previous.items.find((item) => item.itemKey === itemKey);
		if (!focusedItem) {
			return null;
		}
		return {
			control,
			scrollerContent: itemElement.parentElement,
			memberIds: memberIdsOf(focusedItem, previous.rows),
		};
	}

	componentDidUpdate(
		previous: FoldFocusRestorerProps,
		_state: unknown,
		focus: LostFocus | null,
	) {
		if (
			!focus ||
			focus.control.isConnected ||
			document.activeElement !== document.body
		) {
			return;
		}
		let belongsToFocusedItem = (id: number) => focus.memberIds.includes(id);
		if (focus.memberIds.length === 0) {
			// An item of only the live row has no persisted rows yet. The
			// stream persists as rows newer than any rendered before.
			const newestId = previous.items.reduce(
				(newest, item) => Math.max(newest, ...memberIdsOf(item, previous.rows)),
				-1,
			);
			belongsToFocusedItem = (id) => id > newestId;
		}
		const fold = this.props.items.find(
			(item) =>
				item.type === "block" &&
				item.block.turnKey !== undefined &&
				item.block.memberIds.some(belongsToFocusedItem),
		);
		if (!fold) {
			return;
		}
		const foldElement = Array.from(focus.scrollerContent.children).find(
			(element) => element.getAttribute("data-message-id") === fold.itemKey,
		);
		// A block's summary is its first disclosure button.
		foldElement
			?.querySelector<HTMLElement>("button[aria-expanded]")
			?.focus({ preventScroll: true });
	}

	render() {
		return null;
	}
}
