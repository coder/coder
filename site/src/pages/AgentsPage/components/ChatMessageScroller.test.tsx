import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLayoutEffect } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
	flushLayout,
	history,
	nextRow,
	prompt,
	renderTranscript,
	row,
	scrollByWheel,
	setupMessageScrollerLayout,
	VisibleRows,
	viewport,
	visibleRowsAfterLayout,
} from "#/testHelpers/messageScrollerLayout";
import { MessageScroller, useMessageScroller } from "#/vendor/message-scroller";
import { ChatMessageScroller } from "./ChatMessageScroller";

// jsdom does no layout, so give the messages viewport a height and content
// that overflows it.
const isViewport = (element: Element) =>
	element.getAttribute("aria-label") === "Messages";

const mockOverflowingViewport = () => {
	vi.spyOn(Element.prototype, "clientHeight", "get").mockImplementation(
		function (this: Element) {
			return isViewport(this) ? 100 : 0;
		},
	);
	vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(
		function (this: Element) {
			return isViewport(this) ? 1000 : 0;
		},
	);
	// jsdom runs a frame's callbacks in one task, so EarlierMessages' older-page
	// request fires before the re-render that cancels it in a browser.
	vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) =>
		window.setTimeout(() => callback(performance.now())),
	);
	vi.stubGlobal("cancelAnimationFrame", (handle: number) =>
		window.clearTimeout(handle),
	);
	// The scroller only calls scrollTo's options form.
	vi.spyOn(Element.prototype, "scrollTo").mockImplementation(function (
		this: Element,
		options?: ScrollToOptions | number,
	) {
		if (typeof options === "object") {
			this.scrollTop = options.top ?? 0;
		}
	});
};

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

const nextFrames = () =>
	act(
		() =>
			new Promise<void>((resolve) => {
				requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
			}),
	);

// Without the viewportRef guard only autoScroll: false fails, because with
// autoScroll the scroller follows the end once the viewport attaches.
it.each([true, false])(
	"opens at the end without loading older messages when a transcript mounts after its scroller provider (autoScroll: %s)",
	async (autoScroll) => {
		mockOverflowingViewport();
		const onFetchMoreMessages = vi.fn();
		const page = (transcript?: React.ReactNode) => (
			<MessageScroller.Provider
				autoScroll={autoScroll}
				defaultScrollPosition="end"
			>
				{transcript}
			</MessageScroller.Provider>
		);

		// The provider mounts while the page shows its loading view.
		const { rerender, getByLabelText } = render(page());
		rerender(
			page(
				<ChatMessageScroller
					hasMoreMessages
					isFetchingMoreMessages={false}
					hasFetchMoreError={false}
					hasTranscriptRows
					onFetchMoreMessages={onFetchMoreMessages}
				>
					{["1", "2", "3"].map((id) => (
						<MessageScroller.Item key={id} messageId={id}>
							message {id}
						</MessageScroller.Item>
					))}
				</ChatMessageScroller>,
			),
		);
		await nextFrames();

		const viewport = getByLabelText("Messages");
		expect(viewport.scrollTop).toBe(
			viewport.scrollHeight - viewport.clientHeight,
		);
		expect(onFetchMoreMessages).not.toHaveBeenCalled();
	},
);

type JumpOnCommitProps = {
	messageId: string;
};

const JumpOnCommit: React.FC<JumpOnCommitProps> = ({ messageId }) => {
	const { scrollToMessage } = useMessageScroller();
	useLayoutEffect(() => {
		scrollToMessage(messageId);
	}, [messageId, scrollToMessage]);
	return null;
};

describe("following new messages", () => {
	setupMessageScrollerLayout();

	it.each([
		["a short reply", 100],
		["a reply that only overflows the reserved peek", 300],
	] as const)(
		"keeps the prompt in view while loading history above %s",
		async (_, replyHeight) => {
			const load = vi.fn();
			const transcript = (hasMore: boolean) => (
				<MessageScroller.Provider autoScroll scrollPreviousItemPeek={80}>
					<VisibleRows />
					<ChatMessageScroller
						hasTranscriptRows
						hasMoreMessages={hasMore}
						isFetchingMoreMessages={false}
						hasFetchMoreError={false}
						onFetchMoreMessages={load}
					>
						{!hasMore && history}
						{prompt}
						{row("reply", replyHeight)}
					</ChatMessageScroller>
				</MessageScroller.Provider>
			);
			const { rerender } = render(transcript(true));
			expect(await visibleRowsAfterLayout()).toEqual(["prompt", "reply"]);
			expect(load).toHaveBeenCalledTimes(1);
			rerender(transcript(false));
			expect(await visibleRowsAfterLayout()).toEqual(["prompt", "reply"]);
		},
	);

	it("resumes following if the focused transcript control disappears", async () => {
		const controls = (
			<MessageScroller.Item
				key="controls"
				messageId="controls"
				data-height={100}
			>
				<input aria-label="Branch" />
				<input aria-label="Commit message" />
			</MessageScroller.Item>
		);
		const user = userEvent.setup();
		const update = renderTranscript([history, controls]);
		await flushLayout();
		viewport().focus();
		await user.tab();
		const output = row("output", 500);
		await update([history, controls, output]);
		const reading = viewport().scrollTop;
		await user.tab({ shift: true });
		expect(viewport()).toHaveFocus();
		expect(viewport().scrollTop).toBe(reading);
		await user.tab();
		await user.tab();
		expect(await visibleRowsAfterLayout()).toContain("controls");

		await update([history, output, nextRow]);
		expect(await visibleRowsAfterLayout()).toContain("next");
	});

	it.each(["a long pinned reply", "history"])(
		"keeps the reader in place after tabbing from %s to the final control",
		async (from) => {
			const user = userEvent.setup();
			const update = renderTranscript([history]);
			const rows = [
				history,
				from === "history" ? null : prompt,
				row("reply", 700),
				<MessageScroller.Item key="branch" messageId="branch" data-height={100}>
					<input aria-label="Branch" />
				</MessageScroller.Item>,
			];
			await update(rows);
			await flushLayout();
			if (from === "history") {
				scrollByWheel(-600);
			}
			expect(await visibleRowsAfterLayout()).not.toContain("branch");
			await user.tab();
			await user.tab();
			expect(screen.getByRole("textbox", { name: "Branch" })).toHaveFocus();
			// jsdom does not scroll the focused control into view.
			const messages = viewport();
			messages.scrollTop = messages.scrollHeight;
			fireEvent.scroll(messages);
			await update([...rows, row("output", 500)]);
			expect(await visibleRowsAfterLayout()).toContain("branch");
			await user.tab();
			expect(await visibleRowsAfterLayout()).toContain("branch");
		},
	);

	it("keeps a jump made in the same commit that removes the pinned prompt", async () => {
		const update = renderTranscript([history, nextRow]);
		await update([history, nextRow, row("last", 500, true)]);
		expect(await visibleRowsAfterLayout()).toEqual(["last"]);
		scrollByWheel(-600);
		await flushLayout();

		await update([
			history,
			nextRow,
			<JumpOnCommit key="jump" messageId="next" />,
		]);
		expect(await visibleRowsAfterLayout()).toEqual(["next"]);
	});

	it("starts an explicit jump from the browser's clamped position after a resize", async () => {
		const update = renderTranscript([history, row("next", 500)]);
		await flushLayout();
		await update([history, nextRow]);
		// Commit the browser's clamp before the resize observer runs.
		const messages = viewport();
		messages.scrollTop = messages.scrollHeight;
		const start = messages.scrollTop;
		const scrollTo = vi.mocked(Element.prototype.scrollTo).mockClear();
		scrollTo.mockImplementationOnce(() => {});

		await update([
			history,
			nextRow,
			<JumpOnCommit key="jump" messageId="next" />,
		]);

		expect(scrollTo).toHaveBeenLastCalledWith(
			expect.objectContaining({ top: 1000 }),
		);
		expect(messages.scrollTop).toBe(start);
	});

	it("pins a new prompt inserted above the last jump destination", async () => {
		const update = renderTranscript([history]);
		const last = row("next", 100, true);
		await update([history, last]);
		await update([history, last, <JumpOnCommit key="jump" messageId="next" />]);
		expect(await visibleRowsAfterLayout()).toEqual(["next"]);

		await update([history, prompt, nextRow]);
		expect(await visibleRowsAfterLayout()).toEqual(["prompt", "next"]);
	});

	it("keeps a shorter confirmed prompt in place before the next resize", async () => {
		const update = renderTranscript([history]);
		await update([history, row("pending", 180, "pending")]);
		await flushLayout();
		const pinned = viewport().scrollTop;

		await update([history, prompt, nextRow]);
		expect(viewport().scrollTop).toBe(pinned);
	});

	it("returns to the pinned prompt and short reply when scrolling to the bottom", async () => {
		const user = userEvent.setup();
		const update = renderTranscript([history]);
		await update([history, prompt, nextRow]);
		await flushLayout();
		scrollByWheel(-500);
		await flushLayout();
		await user.click(screen.getByRole("button", { name: "Scroll to bottom" }));
		expect(await visibleRowsAfterLayout()).toEqual(["prompt", "next"]);
	});

	it.each(["with", "before"])(
		"pins a live edit when the previous prompt disappears %s its replacement",
		async (timing) => {
			const update = renderTranscript([history]);
			await update([history, prompt, nextRow]);
			await flushLayout();
			if (timing === "before") {
				await update([history]);
				await flushLayout();
			}

			await update([history, row("edited", 40, "follow"), nextRow]);
			expect(await visibleRowsAfterLayout()).toEqual(["edited", "next"]);
		},
	);

	it.each([
		["clamps history to", -200],
		["leaves the reader just above", -340],
	])(
		"does not follow a replacement when removing the old turn %s the bottom",
		async (_, delta) => {
			const update = renderTranscript([history]);
			await update([history, prompt, nextRow]);
			await flushLayout();
			scrollByWheel(delta);
			await flushLayout();

			await update([history]);
			const reading = await visibleRowsAfterLayout();
			await update([history, row("edited", 40, "follow"), nextRow]);
			expect(await visibleRowsAfterLayout()).toEqual(reading);
		},
	);

	it.each([
		["scroll anchoring keeps the code in place", -1, "incoming"],
		["the pan ends without scrolling", -1, "incoming"],
		["the viewport moves opposite the pan", 1, "incoming"],
		["the viewport scrolls a frame later", -55, "history-9"],
	] as const)(
		"handles a diagonal gesture when %s",
		async (action, deltaY, expected) => {
			const update = renderTranscript([history]);
			const reply = (
				<MessageScroller.Item
					key="reply"
					messageId="reply"
					data-height={100}
					role="figure"
					aria-label="Code"
				/>
			);
			let rows = [...history, prompt, reply];
			await update(rows);
			await flushLayout();
			const messages = viewport();
			fireEvent.scroll(messages);
			const code = screen.getByRole("figure", { name: "Code" });
			fireEvent.wheel(code, { deltaX: 100, deltaY });
			if (action === "scroll anchoring keeps the code in place") {
				code.scrollLeft += 100;
				fireEvent.scroll(code);
				// Move 55px of content from above the code to below it. A browser
				// adjusts scrollTop to keep the code at the same viewport position.
				rows = [
					...history.slice(0, -1),
					row("history-9", 45),
					prompt,
					reply,
					row("output", 55),
				];
				await update(rows);
			} else if (action === "the pan ends without scrolling") {
				await nextFrames();
			} else if (action === "the viewport scrolls a frame later") {
				await act(() => new Promise(requestAnimationFrame));
			}
			messages.scrollTop -= 55;
			fireEvent.scroll(messages);
			await update([...rows, row("incoming", 40, "follow")]);
			expect((await visibleRowsAfterLayout())[0]).toBe(expected);
		},
	);

	it.each(["reading history", "panning horizontally"])(
		"stays put after a shorter turn replaces a tall one while %s",
		async (action) => {
			const update = renderTranscript([
				history,
				row("original", 40),
				row("reply", 600),
			]);
			await flushLayout();
			scrollByWheel(-200);
			if (action === "panning horizontally") {
				fireEvent.wheel(viewport(), { deltaX: 100, deltaY: -1 });
			}
			const edited = row("edited", 40, "replacement");
			await update([history, edited, nextRow]);
			fireEvent.scroll(viewport());
			const reading = await visibleRowsAfterLayout();
			await update([history, edited, nextRow, row("incoming", 40, "follow")]);
			expect(await visibleRowsAfterLayout()).toEqual(reading);
		},
	);

	it("keeps the pending prompt in view when another prompt arrives with auto-scroll off", async () => {
		const update = renderTranscript([history], { autoScroll: false });
		const pending = row("pending", 40, "pending");
		await update([history, pending]);
		await flushLayout();

		await update([history, pending, row("incoming", 40, "follow"), nextRow]);
		expect(await visibleRowsAfterLayout()).toContain("pending");
	});

	it("lets the reader reach restored history after a failed edit with auto-scroll off", async () => {
		const user = userEvent.setup();
		const update = renderTranscript([history], { autoScroll: false });
		await update([history, row("pending", 40, "pending")]);
		await flushLayout();
		await update([history, row("answer", 700), nextRow]);
		expect(await visibleRowsAfterLayout()).not.toContain("next");

		await user.click(screen.getByRole("button", { name: "Scroll to bottom" }));
		expect(await visibleRowsAfterLayout()).toContain("next");
	});

	it("stays at the latest reply when several prompts arrive together", async () => {
		const update = renderTranscript([history]);
		const turns = [
			history,
			prompt,
			row("answer", 500),
			row("second-prompt", 40, true),
		];
		await update([...turns, row("streaming", 100)]);
		expect(await visibleRowsAfterLayout()).toContain("streaming");
		await update([...turns, row("completed", 100)]);
		expect(await visibleRowsAfterLayout()).toContain("completed");
	});

	it.each([
		["holds the prompt when a tall reply arrives at once", 600, "prompt"],
		// The reply overflows the reserved space but stays within the handoff band.
		["follows new output when the reply just overflows", 330, "next"],
	])(
		"after scrolling back to the prompt, %s",
		async (_, replyHeight, expectedRow) => {
			const update = renderTranscript([history]);
			await update([history, prompt]);
			await flushLayout();

			for (const deltaY of [-100, 100]) {
				scrollByWheel(deltaY);
				await flushLayout();
			}

			const reply = row("reply", replyHeight);
			await update([history, prompt, reply]);
			await flushLayout();
			await update([history, prompt, reply, nextRow]);

			expect(await visibleRowsAfterLayout()).toContain(expectedRow);
		},
	);
});
