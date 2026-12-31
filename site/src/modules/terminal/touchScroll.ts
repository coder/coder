import type { IModes } from "@xterm/xterm";

type TouchScrollTerminal = {
	readonly element: HTMLElement | undefined;
	readonly rows: number;
	readonly modes: Pick<IModes, "mouseTrackingMode">;
	readonly buffer: {
		readonly active: { readonly type: "normal" | "alternate" };
	};
};

/**
 * Makes a vertical swipe scroll programs that draw on the alternate screen
 * or turn on mouse reporting, such as tmux, vim and full-screen TUIs.
 *
 * xterm.js 5.5 ignores touch while mouse reporting is on, and its own touch
 * scrolling only moves the scrollback, which the alternate screen does not
 * have. Its wheel listener already handles both cases: it sends a wheel
 * report in the encoding the program asked for, or up and down arrows. This
 * turns each row of finger travel into one line-mode wheel event on the
 * terminal element so that listener does the work. On the normal buffer
 * with mouse reporting off, xterm's own touch scrolling stays in charge.
 *
 * HACK: xterm.js 6.1 scrolls this way natively
 * (https://github.com/xtermjs/xterm.js/pull/5685). Remove this once the
 * terminal moves to it.
 *
 * Returns a function that removes the listeners.
 */
export const attachTouchScroll = (
	terminal: TouchScrollTerminal,
): (() => void) => {
	const element = terminal.element;
	if (!element) {
		return () => {};
	}

	let lastY: number | undefined;
	let travel = 0;

	const onTouchStart = (event: TouchEvent) => {
		lastY = event.touches.length === 1 ? event.touches[0].clientY : undefined;
		travel = 0;
	};

	const onTouchMove = (event: TouchEvent) => {
		if (lastY === undefined) {
			return;
		}
		const touch = event.touches[0];
		const programHandlesScroll =
			terminal.modes.mouseTrackingMode !== "none" ||
			terminal.buffer.active.type === "alternate";
		if (!programHandlesScroll) {
			lastY = touch.clientY;
			return;
		}

		// A finger moving up reveals newer output, like a positive deltaY.
		travel += lastY - touch.clientY;
		lastY = touch.clientY;
		event.preventDefault();

		const rowHeight = element.clientHeight / terminal.rows;
		if (!Number.isFinite(rowHeight) || rowHeight <= 0) {
			travel = 0;
			return;
		}
		const rows = Math.trunc(travel / rowHeight);
		travel -= rows * rowHeight;
		for (let i = 0; i < Math.abs(rows); i++) {
			element.dispatchEvent(
				new WheelEvent("wheel", {
					bubbles: true,
					cancelable: true,
					clientX: touch.clientX,
					clientY: touch.clientY,
					deltaMode: WheelEvent.DOM_DELTA_LINE,
					deltaY: Math.sign(rows),
				}),
			);
		}
	};

	const onTouchEnd = () => {
		lastY = undefined;
		travel = 0;
	};

	element.addEventListener("touchstart", onTouchStart, { passive: true });
	element.addEventListener("touchmove", onTouchMove, { passive: false });
	element.addEventListener("touchend", onTouchEnd);
	element.addEventListener("touchcancel", onTouchEnd);

	return () => {
		element.removeEventListener("touchstart", onTouchStart);
		element.removeEventListener("touchmove", onTouchMove);
		element.removeEventListener("touchend", onTouchEnd);
		element.removeEventListener("touchcancel", onTouchEnd);
	};
};
