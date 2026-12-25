import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, vi } from "vitest";
import { MockResizeObserver } from "#/testHelpers/resizeObserver";
import {
	MessageScroller,
	useMessageScrollerVisibility,
} from "#/vendor/message-scroller";

/** Height in pixels of the simulated transcript viewport. */
export const VIEWPORT_HEIGHT = 400;
export const VIEWPORT_WIDTH = 800;
export const SCROLLBAR_WIDTH = 10;

export const isViewport = (element: Element | null) =>
	element?.getAttribute("role") === "region";

let rowHeightOf: ((messageId: string) => number) | undefined;

const sizeOf = (element: Element, dimension: "height" | "width") => {
	if (!(element instanceof HTMLElement) || element.hidden) {
		return 0;
	}
	const declared = element.dataset[dimension] ?? element.style[dimension];
	const { messageId } = element.dataset;
	if (!declared && dimension === "height" && messageId && rowHeightOf) {
		return rowHeightOf(messageId);
	}
	return Number.parseFloat(declared) || 0;
};

const contentStart = (content: Element | null) =>
	content instanceof HTMLElement
		? Number.parseFloat(content.style.marginBlockStart) || 0
		: 0;

const contentHeight = (viewport: Element) =>
	Array.from(viewport.firstElementChild?.children ?? []).reduce(
		(sum, row) => sum + sizeOf(row, "height"),
		contentStart(viewport.firstElementChild),
	);

const maxScrollTop = (viewport: Element) =>
	Math.max(0, contentHeight(viewport) - VIEWPORT_HEIGHT);

/** A transcript row with a simulated pixel height and optional scroll anchor. */
export const row = (
	id: string,
	height: number,
	scrollAnchor: React.ComponentProps<
		typeof MessageScroller.Item
	>["scrollAnchor"] = false,
) => (
	<MessageScroller.Item
		key={id}
		messageId={id}
		scrollAnchor={scrollAnchor}
		data-height={height}
	/>
);
export const history = Array.from({ length: 10 }, (_, index) =>
	row(`history-${index}`, 100),
);
/** Height in pixels of the pinned prompt fixture. */
export const PROMPT_HEIGHT = 40;
export const prompt = row("prompt", PROMPT_HEIGHT, true);
export const nextRow = row("next", 100);

let visibleRows: readonly string[] = [];

/** Render inside MessageScroller.Provider to capture visible message IDs. */
export const VisibleRows: React.FC = () => {
	visibleRows = useMessageScrollerVisibility().visibleMessageIds;
	return null;
};

export const currentVisibleRows = () => visibleRows;

type TranscriptOptions = Pick<
	React.ComponentProps<typeof MessageScroller.Provider>,
	"autoScroll" | "scrollMargin"
>;

export const viewport = () => screen.getByRole("region", { name: "Messages" });

/** The last enabled jump in each direction connects the two newest prompts. */
export const latestPromptJump = (direction: "previous" | "next") => {
	const button = within(viewport())
		.getAllByRole<HTMLButtonElement>("button", {
			name: new RegExp(`^Jump to ${direction} user message`),
		})
		.findLast((button) => !button.disabled);
	if (!button) {
		throw new Error(`No enabled jump to the ${direction} user message`);
	}
	return button;
};

/** Simulates a wheel gesture and the resulting scroll, which jsdom omits. */
export const scrollByWheel = (deltaY: number) => {
	const messages = viewport();
	fireEvent.wheel(messages, { deltaY });
	messages.scrollTop += deltaY;
	fireEvent.scroll(messages);
};

type TranscriptProps = TranscriptOptions & {
	children: React.ReactNode;
	contentKey?: string;
};

const Transcript: React.FC<TranscriptProps> = ({
	children,
	contentKey = "content",
	...options
}) => (
	<MessageScroller.Provider autoScroll defaultScrollPosition="end" {...options}>
		<VisibleRows />
		<MessageScroller.Root>
			<MessageScroller.Viewport>
				<MessageScroller.Content key={contentKey}>
					{children}
				</MessageScroller.Content>
			</MessageScroller.Viewport>
			<MessageScroller.Button behavior="auto">
				Scroll to bottom
			</MessageScroller.Button>
		</MessageScroller.Root>
	</MessageScroller.Provider>
);

/** Returns an async update function that waits for the scroller to observe new rows. */
export const renderTranscript = (
	children: React.ReactNode,
	options?: TranscriptOptions,
) => {
	const { rerender } = render(<Transcript {...options}>{children}</Transcript>);
	return (next: React.ReactNode, contentKey?: string) =>
		act(async () =>
			rerender(
				<Transcript {...options} contentKey={contentKey}>
					{next}
				</Transcript>,
			),
		);
};

// A browser reports layout changes to the scroller's ResizeObservers, and the
// scroller publishes the rows the reader sees on a later animation frame.
export const flushLayout = async () => {
	for (const observer of MockResizeObserver.instances) {
		observer.simulateResize(0);
	}
	await act(() => new Promise(requestAnimationFrame));
	await act(() => new Promise(requestAnimationFrame));
};

export const visibleRowsAfterLayout = async () => {
	await flushLayout();
	return visibleRows;
};

/**
 * Installs the layout mocks for the enclosing describe block. Rows stack by
 * data-height, falling back to rowHeight by message ID. The viewport clamps
 * scrollTop and reserves space for a classic scrollbar.
 */
export const setupMessageScrollerLayout = ({
	rowHeight,
}: {
	rowHeight?: (messageId: string) => number;
} = {}) => {
	beforeEach(() => {
		rowHeightOf = rowHeight;
		const scrollTops = new WeakMap<Element, number>();
		MockResizeObserver.reset();
		vi.spyOn(Element.prototype, "scrollTo").mockImplementation(function (
			this: Element,
			options?: ScrollToOptions | number,
			y?: number,
		) {
			const top = typeof options === "number" ? y : options?.top;
			if (top !== undefined) {
				this.scrollTop = top;
			}
		});
		vi.stubGlobal("ResizeObserver", MockResizeObserver);
		// jsdom runs requestAnimationFrame on the global setInterval. A frame
		// requested under fake timers, as motion does, leaves that loop on
		// the fake clock and stalls every later frame in the same file.
		vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) =>
			setTimeout(() => callback(performance.now()), 16),
		);
		vi.stubGlobal("cancelAnimationFrame", clearTimeout);
		vi.spyOn(Element.prototype, "clientHeight", "get").mockImplementation(
			function (this: Element) {
				return isViewport(this) ? VIEWPORT_HEIGHT : 0;
			},
		);
		vi.spyOn(Element.prototype, "clientWidth", "get").mockImplementation(
			function (this: Element) {
				return isViewport(this) ? VIEWPORT_WIDTH - SCROLLBAR_WIDTH : 0;
			},
		);
		vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(
			function (this: HTMLElement) {
				return isViewport(this) ? VIEWPORT_WIDTH : 0;
			},
		);
		vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(
			function (this: Element) {
				return isViewport(this)
					? Math.max(contentHeight(this), VIEWPORT_HEIGHT)
					: 0;
			},
		);
		// A shrink clamps only what reads return. Until the next write, growth
		// scrolls the view back down, as Chromium's scroll anchoring does.
		vi.spyOn(Element.prototype, "scrollTop", "get").mockImplementation(
			function (this: Element) {
				const stored = scrollTops.get(this) ?? 0;
				if (!isViewport(this)) {
					return stored;
				}
				return Math.min(stored, maxScrollTop(this));
			},
		);
		vi.spyOn(Element.prototype, "scrollTop", "set").mockImplementation(
			function (this: Element, top: number) {
				const max = isViewport(this) ? maxScrollTop(this) : top;
				scrollTops.set(this, Math.max(0, Math.min(top, max)));
			},
		);
		vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(
			function (this: Element) {
				if (isViewport(this)) {
					return new DOMRect(0, 0, VIEWPORT_WIDTH, VIEWPORT_HEIGHT);
				}
				const content = this.parentElement;
				const region = content?.parentElement ?? null;
				if (!content || !region || !isViewport(region)) {
					return new DOMRect();
				}
				const rows = Array.from(content.children);
				const top = rows
					.slice(0, rows.indexOf(this))
					.reduce(
						(sum, row) => sum + sizeOf(row, "height"),
						contentStart(content),
					);
				return new DOMRect(
					0,
					top - region.scrollTop,
					sizeOf(this, "width"),
					sizeOf(this, "height"),
				);
			},
		);
	});

	afterEach(() => {
		rowHeightOf = undefined;
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});
};
