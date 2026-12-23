import { cn } from "cn";
import { isFromPortal } from "./useClickable";

type TableRowClickHandlers = Pick<
	React.ComponentProps<"tr">,
	"onClick" | "onDoubleClick" | "onAuxClick"
>;

type UseClickableTableRowResult = TableRowClickHandlers & {
	className: string;
	hover: true;
	onClick: React.MouseEventHandler<HTMLTableRowElement>;
	onAuxClick: React.MouseEventHandler<HTMLTableRowElement>;
};

type UseClickableTableRowConfig = TableRowClickHandlers & {
	onClick: React.MouseEventHandler<HTMLTableRowElement>;
	onMiddleClick?: React.MouseEventHandler<HTMLTableRowElement>;
};

/**
 * Mouse-only row shortcut. Pair it with a `TableRowLink` or button in the row
 * for keyboard and screen reader users.
 */
export const useClickableTableRow = ({
	onClick,
	onDoubleClick,
	onMiddleClick,
	onAuxClick: externalOnAuxClick,
}: UseClickableTableRowConfig): UseClickableTableRowResult => {
	return {
		onClick: (event) => {
			if (!isFromPortal(event)) {
				onClick(event);
			}
		},
		className: cn([
			"cursor-pointer outline-none hover:outline-solid hover:outline-1 -outline-offset-1 outline-border-secondary",
			"first:rounded-t-md last:rounded-b-md",
		]),
		hover: true,
		onDoubleClick:
			onDoubleClick &&
			((event) => {
				if (!isFromPortal(event)) {
					onDoubleClick(event);
				}
			}),
		onAuxClick: (event) => {
			// A middle-click paste (Linux) into a portaled dialog's input would
			// otherwise open the row's link in a new tab.
			if (isFromPortal(event)) {
				return;
			}
			// Regardless of which callback gets called, the hook won't stop the event
			// from bubbling further up the DOM
			const isMiddleMouseButton = event.button === 1;
			if (isMiddleMouseButton) {
				onMiddleClick?.(event);
			} else {
				externalOnAuxClick?.(event);
			}
		},
	};
};
