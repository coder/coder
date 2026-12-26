import { fireEvent } from "@testing-library/react";
import type { IModes } from "@xterm/xterm";
import { afterEach, describe, expect, it } from "vitest";
import { attachTouchScroll } from "./touchScroll";

const ROWS = 10;
const ROW_HEIGHT = 20;

type Setup = {
	mouseTrackingMode?: IModes["mouseTrackingMode"];
	bufferType?: "normal" | "alternate";
	height?: number;
};

let detach: (() => void) | undefined;

afterEach(() => {
	detach?.();
	detach = undefined;
	document.body.replaceChildren();
});

const setup = ({
	mouseTrackingMode = "none",
	bufferType = "normal",
	height = ROWS * ROW_HEIGHT,
}: Setup) => {
	const element = document.createElement("div");
	Object.defineProperty(element, "clientHeight", { value: height });
	document.body.append(element);
	detach = attachTouchScroll({
		element,
		rows: ROWS,
		modes: { mouseTrackingMode },
		buffer: { active: { type: bufferType } },
	});
	const wheelDeltas: number[] = [];
	element.addEventListener("wheel", (event) => {
		expect(event.deltaMode).toBe(WheelEvent.DOM_DELTA_LINE);
		wheelDeltas.push(event.deltaY);
	});
	return { element, wheelDeltas };
};

const swipe = (element: HTMLElement, fromY: number, toY: number) => {
	fireEvent.touchStart(element, { touches: [{ clientX: 5, clientY: fromY }] });
	const notPrevented = fireEvent.touchMove(element, {
		touches: [{ clientX: 5, clientY: toY }],
	});
	fireEvent.touchEnd(element, { touches: [] });
	return notPrevented;
};

describe("attachTouchScroll", () => {
	it("sends one wheel step per row toward older output when the finger moves down", () => {
		const { element, wheelDeltas } = setup({ mouseTrackingMode: "vt200" });
		const notPrevented = swipe(element, 0, 3 * ROW_HEIGHT + 5);
		expect(wheelDeltas).toEqual([-1, -1, -1]);
		expect(notPrevented).toBe(false);
	});

	it("sends wheel steps toward newer output when the finger moves up on the alternate screen", () => {
		const { element, wheelDeltas } = setup({ bufferType: "alternate" });
		swipe(element, 100, 100 - 2 * ROW_HEIGHT);
		expect(wheelDeltas).toEqual([1, 1]);
	});

	it("carries partial rows across moves in one swipe", () => {
		const { element, wheelDeltas } = setup({ bufferType: "alternate" });
		fireEvent.touchStart(element, { touches: [{ clientX: 5, clientY: 0 }] });
		fireEvent.touchMove(element, { touches: [{ clientX: 5, clientY: 15 }] });
		expect(wheelDeltas).toEqual([]);
		fireEvent.touchMove(element, { touches: [{ clientX: 5, clientY: 30 }] });
		expect(wheelDeltas).toEqual([-1]);
	});

	it("sends nothing before the terminal has a height", () => {
		const { element, wheelDeltas } = setup({
			mouseTrackingMode: "vt200",
			height: 0,
		});
		swipe(element, 0, 3 * ROW_HEIGHT);
		expect(wheelDeltas).toEqual([]);
	});

	it("leaves the normal buffer to xterm's own touch scrolling", () => {
		const { element, wheelDeltas } = setup({});
		const notPrevented = swipe(element, 0, 3 * ROW_HEIGHT);
		expect(wheelDeltas).toEqual([]);
		expect(notPrevented).toBe(true);
	});

	it("ignores multi-finger gestures", () => {
		const { element, wheelDeltas } = setup({ mouseTrackingMode: "any" });
		const twoFingers = [
			{ clientX: 5, clientY: 0 },
			{ clientX: 50, clientY: 0 },
		];
		fireEvent.touchStart(element, { touches: twoFingers });
		fireEvent.touchMove(element, {
			touches: twoFingers.map((touch) => ({ ...touch, clientY: 100 })),
		});
		expect(wheelDeltas).toEqual([]);
	});

	it("stops listening once detached", () => {
		const { element, wheelDeltas } = setup({ mouseTrackingMode: "vt200" });
		detach?.();
		detach = undefined;
		swipe(element, 0, 3 * ROW_HEIGHT);
		expect(wheelDeltas).toEqual([]);
	});
});
