import { act, render, screen } from "@testing-library/react";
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

	it("keeps a jump made in the same commit that removes the previous destination", async () => {
		const last = row("last", 500);
		const update = renderTranscript([history, nextRow, last]);
		await update([
			history,
			nextRow,
			last,
			<JumpOnCommit key="jump" messageId="last" />,
		]);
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

	it("pins a new prompt inserted above the last jump destination", async () => {
		const update = renderTranscript([history, nextRow]);
		await update([
			history,
			nextRow,
			<JumpOnCommit key="jump" messageId="next" />,
		]);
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
		await update([
			history,
			prompt,
			nextRow,
			<MessageScroller.Item key="controls">
				<MessageScroller.Button behavior="auto">
					Scroll to bottom
				</MessageScroller.Button>
			</MessageScroller.Item>,
		]);
		await flushLayout();
		scrollByWheel(-500);
		await flushLayout();
		await user.click(screen.getByRole("button", { name: "Scroll to bottom" }));
		expect(await visibleRowsAfterLayout()).toEqual(["prompt", "next"]);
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
		// 330px exceeds the reserved 296px by less than the 64px handoff band.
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
