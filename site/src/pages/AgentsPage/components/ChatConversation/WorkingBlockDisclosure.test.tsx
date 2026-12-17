import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { useState } from "react";
import { QueryClientProvider } from "react-query";
import { defaultUrlTransform } from "streamdown";
import { preferenceSettingsKey } from "#/api/queries/users";
import {
	flushLayout,
	history,
	nextRow,
	PROMPT_HEIGHT,
	prompt,
	renderTranscript,
	row,
	scrollByWheel,
	setupMessageScrollerLayout,
	VIEWPORT_HEIGHT,
	viewport,
	visibleRowsAfterLayout,
} from "#/testHelpers/messageScrollerLayout";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import { MessageScroller, useMessageScroller } from "#/vendor/message-scroller";
import { DEFAULT_SCROLL_PREVIOUS_ITEM_PEEK } from "#/vendor/message-scroller/types";
import {
	FIXTURE_NOW,
	MockCollapsedStepsPreferences,
	MockWorkingBlock,
} from "./storyFixtures";
import {
	didPrependIntoBlock,
	formatLiveElapsed,
	WorkingBlockDisclosure,
} from "./WorkingBlockDisclosure";
import { getPeekRows } from "./WorkingBlockPeek";
import type { WorkingBlock } from "./workingBlockGrouping";

const mockLiveBlock: WorkingBlock = {
	...MockWorkingBlock,
	state: "working",
	endedAt: undefined,
	slices: [
		{ rowIndex: 0, pieceRange: { start: 0, end: 1 }, key: "live-assistant" },
	],
};

const mockPeekRows = getPeekRows(
	mockLiveBlock,
	[{ type: "live", key: "live-assistant" }],
	{
		blocks: [{ type: "tool", id: "read" }],
		tools: [
			{
				id: "read",
				name: "read_file",
				args: { path: "src/main.ts" },
				status: "completed",
				isError: false,
			},
		],
		status: { phase: "idle", hasAccumulatedOutput: false },
	},
	() => ({
		organizationId: "organization-id",
		subagentTitles: new Map(),
		subagentVariants: new Map(),
		urlTransform: defaultUrlTransform,
		mcpServers: [],
		hasUserResponseAfterAskQuestion: false,
	}),
);

const createPreferencesClient = () => {
	const queryClient = createTestQueryClient();
	queryClient.setQueryDefaults(preferenceSettingsKey, {
		staleTime: Number.POSITIVE_INFINITY,
	});
	queryClient.setQueryData(
		preferenceSettingsKey,
		MockCollapsedStepsPreferences,
	);
	return queryClient;
};

const ControlledDisclosure = (
	props: Partial<React.ComponentProps<typeof WorkingBlockDisclosure>>,
) => {
	const [uncontrolledExpanded, setUncontrolledExpanded] = useState(false);
	return (
		<WorkingBlockDisclosure
			block={MockWorkingBlock}
			{...props}
			expanded={props.expanded ?? uncontrolledExpanded}
			onExpandedChange={(next) => {
				setUncontrolledExpanded(next);
				props.onExpandedChange?.(next);
			}}
		>
			<ul aria-label="Steps">
				<li>Read src/main.ts</li>
			</ul>
		</WorkingBlockDisclosure>
	);
};

describe("WorkingBlockDisclosure", () => {
	it("toggles with Enter and Space and keeps focus on the summary", async () => {
		const user = userEvent.setup();
		const onExpandedChange = vi.fn();
		render(<ControlledDisclosure onExpandedChange={onExpandedChange} />);
		const summary = screen.getByRole("button", {
			name: "Worked for 12s (2 steps)",
		});

		await user.tab();
		expect(summary).toHaveFocus();

		await user.keyboard("{Enter}");
		expect(onExpandedChange).toHaveBeenLastCalledWith(true);

		await user.keyboard(" ");
		expect(onExpandedChange).toHaveBeenLastCalledWith(false);
		expect(summary).toHaveFocus();
	});

	it("advances the live label with the clock", () => {
		vi.useFakeTimers();
		vi.setSystemTime(FIXTURE_NOW);

		try {
			render(
				<ControlledDisclosure
					block={{ ...MockWorkingBlock, state: "working", endedAt: undefined }}
				/>,
			);
			screen.getByRole("button", { name: "Working for 12s (2 steps)" });

			act(() => {
				vi.advanceTimersByTime(1000);
			});
			screen.getByRole("button", { name: "Working for 13s (2 steps)" });
		} finally {
			vi.useRealTimers();
		}
	});
});

type BlockRowProps = {
	expandedHeight: number;
	defaultExpanded?: boolean;
	width?: number;
	/** Shows a live block's peek while it is collapsed. */
	peeking?: boolean;
};

const BlockRow: React.FC<BlockRowProps> = ({
	expandedHeight,
	defaultExpanded = false,
	width,
	peeking = false,
}) => {
	const [expanded, setExpanded] = useState(defaultExpanded);
	const [queryClient] = useState(createPreferencesClient);
	const showsPeek = peeking && !expanded;
	return (
		<MessageScroller.Item
			messageId="block"
			data-height={expanded ? expandedHeight : showsPeek ? 72 : 40}
			data-width={width}
		>
			<QueryClientProvider client={queryClient}>
				<ControlledDisclosure
					block={peeking ? mockLiveBlock : MockWorkingBlock}
					peekRows={showsPeek ? mockPeekRows : undefined}
					expanded={expanded}
					onExpandedChange={setExpanded}
				/>
			</QueryClientProvider>
		</MessageScroller.Item>
	);
};

const summaryButton = () =>
	screen.getByRole("button", { name: "Worked for 12s (2 steps)" });

type JumpRowProps = {
	messageId: string;
};

const JumpRow: React.FC<JumpRowProps> = ({ messageId }) => {
	const { scrollToMessage } = useMessageScroller();
	return (
		<MessageScroller.Item messageId="jump" data-height={0}>
			<button type="button" onClick={() => scrollToMessage(messageId)}>
				Jump to {messageId}
			</button>
		</MessageScroller.Item>
	);
};

type RevealTranscriptProps = {
	expandedHeight: number;
	width?: number;
};

const RevealTranscript: React.FC<RevealTranscriptProps> = ({
	expandedHeight,
	width,
}) => (
	<>
		{history}
		<BlockRow expandedHeight={expandedHeight} width={width} />
		{row("answer", 100)}
		<JumpRow messageId="history-9" />
	</>
);

describe("WorkingBlockDisclosure in a MessageScroller", () => {
	setupMessageScrollerLayout();

	it.each([
		["its summary", false, () => summaryButton()],
		// The peek unmounts as the block expands.
		["its peek", true, () => screen.getByText("Read main.ts")],
	] as const)(
		"scrolls to the end of a block that expands past the view from %s",
		async (_name, peeking, target) => {
			const user = userEvent.setup();
			renderTranscript([
				history,
				<BlockRow key="block" expandedHeight={300} peeking={peeking} />,
				row("answer", 100),
			]);

			await user.click(target());

			expect(await visibleRowsAfterLayout()).toEqual(["history-9", "block"]);
		},
	);

	it("drops the reveal margin when jumping to the bottom without a pinned prompt", async () => {
		const user = userEvent.setup();
		renderTranscript(
			[
				history,
				<BlockRow key="block" expandedHeight={200} />,
				row("answer", 40),
			],
			{ scrollMargin: 80 },
		);
		await user.click(summaryButton());
		await flushLayout();
		scrollByWheel(-400);
		await flushLayout();

		await user.click(screen.getByRole("button", { name: "Scroll to bottom" }));
		expect(await visibleRowsAfterLayout()).toEqual([
			"history-9",
			"block",
			"answer",
		]);
	});

	it("scrolls a block taller than the view only until its summary reaches the top", async () => {
		const user = userEvent.setup();
		const update = renderTranscript(<RevealTranscript expandedHeight={600} />);

		await user.click(summaryButton());
		await flushLayout();
		expect(viewport().scrollTop).toBe(1000);

		// Find in page scrolls the view into the block, and then a step grows.
		viewport().scrollTop = 1100;
		fireEvent.scroll(viewport());
		await update(<RevealTranscript expandedHeight={700} />);
		await flushLayout();
		expect(viewport().scrollTop).toBe(1100);
	});

	it.each([
		["glides", "no-preference", "smooth"],
		["jumps", "reduce", "auto"],
	] as const)(
		"%s to the end of an expanded block when the reader's motion preference is %s",
		async (_name, preference, behavior) => {
			vi.stubGlobal("matchMedia", (query: string) => ({
				matches: query === `(prefers-reduced-motion: ${preference})`,
			}));
			const scrollTo = vi.spyOn(Element.prototype, "scrollTo");
			const user = userEvent.setup();
			renderTranscript(<RevealTranscript expandedHeight={300} />);

			await user.click(summaryButton());

			expect(scrollTo).toHaveBeenLastCalledWith(
				expect.objectContaining({ behavior }),
			);
		},
	);

	it("keeps the end of a revealed block in view as its steps finish loading", async () => {
		const user = userEvent.setup();
		const update = renderTranscript(<RevealTranscript expandedHeight={300} />);
		await user.click(summaryButton());
		await flushLayout();

		// Lazy images in two of the steps load, one after the other.
		await update(<RevealTranscript expandedHeight={320} />);
		await flushLayout();
		await update(<RevealTranscript expandedHeight={380} />);

		expect(await visibleRowsAfterLayout()).toEqual(["block"]);
	});

	it.each([
		[
			"the reader presses a scroll key",
			(user: UserEvent) => user.keyboard("{PageUp}"),
		],
		[
			"the view scrolls up without a gesture",
			() => {
				viewport().scrollTop = 800;
				fireEvent.scroll(viewport());
			},
		],
		[
			"the reader jumps to another row",
			(user: UserEvent) =>
				user.click(screen.getByRole("button", { name: "Jump to history-9" })),
		],
		[
			"a while passes",
			() => {
				const now = performance.now.bind(performance);
				vi.spyOn(performance, "now").mockImplementation(() => now() + 60_000);
			},
		],
		[
			"the block re-wraps at a new width",
			(_user: UserEvent, update: ReturnType<typeof renderTranscript>) =>
				update(<RevealTranscript expandedHeight={300} width={600} />),
		],
	])("stops revealing a block once %s", async (_name, intervene) => {
		const user = userEvent.setup();
		const update = renderTranscript(<RevealTranscript expandedHeight={300} />);
		await user.click(summaryButton());
		await flushLayout();
		await intervene(user, update);
		const before = await visibleRowsAfterLayout();

		await update(<RevealTranscript expandedHeight={500} />);

		expect(await visibleRowsAfterLayout()).toEqual(before);
	});

	it("does not scroll back up to the end of a revealed block that grows in view", async () => {
		const user = userEvent.setup();
		const update = renderTranscript(<RevealTranscript expandedHeight={300} />);
		await user.click(summaryButton());
		await flushLayout();
		// Find in page scrolls the view down, leaving the block's end in view.
		viewport().scrollTop = 1000;
		fireEvent.scroll(viewport());
		const before = await visibleRowsAfterLayout();

		await update(<RevealTranscript expandedHeight={350} />);

		expect(await visibleRowsAfterLayout()).toEqual(before);
	});

	it("stays put when an expanded block still ends in view", async () => {
		const user = userEvent.setup();
		renderTranscript([
			history,
			<BlockRow key="block" expandedHeight={200} />,
			Array.from({ length: 5 }, (_, index) => row(`after-${index}`, 100)),
		]);
		fireEvent.wheel(viewport());
		viewport().scrollTop = 900;
		fireEvent.scroll(viewport());

		await user.click(summaryButton());

		expect(await visibleRowsAfterLayout()).toEqual([
			"history-9",
			"block",
			"after-0",
		]);
	});

	it("follows new output after expanding the last block of an anchored turn", async () => {
		const user = userEvent.setup();
		const update = renderTranscript([history]);
		const blockRow = <BlockRow key="block" expandedHeight={600} />;
		await update([history, prompt, blockRow]);

		await user.click(summaryButton());
		await update([history, prompt, blockRow, nextRow]);

		expect(await visibleRowsAfterLayout()).toContain("next");
	});

	it.each([
		["", [], 140],
		[" above a later row of its turn", [row("narration", 40)], 100],
	])(
		"follows new output after the last block of an anchored turn expands in view%s",
		async (_name, rowsBelow, replyHeight) => {
			const user = userEvent.setup();
			const update = renderTranscript([history]);
			const blockRow = <BlockRow key="block" expandedHeight={200} />;
			await update([history, prompt, blockRow, rowsBelow]);
			const before = await visibleRowsAfterLayout();

			await user.click(summaryButton());
			expect(await visibleRowsAfterLayout()).toEqual(before);
			// The turn grows past the tail spacer but stays in the handoff band.
			const reply = row("reply", replyHeight);
			await update([history, prompt, blockRow, rowsBelow, reply]);
			await flushLayout();
			await update([history, prompt, blockRow, rowsBelow, reply, nextRow]);

			expect(await visibleRowsAfterLayout()).toContain("next");
		},
	);

	it("keeps the current prompt selected when a new one arrives after a short block collapses", async () => {
		const user = userEvent.setup();
		const update = renderTranscript([history]);
		const rows = [
			history,
			prompt,
			<BlockRow key="block" expandedHeight={200} />,
		];
		await update(rows);
		await user.click(summaryButton());
		await flushLayout();
		await user.click(summaryButton());
		await flushLayout();

		await update([...rows, row("incoming", 40, "follow")]);
		expect(await visibleRowsAfterLayout()).toContain("prompt");
	});

	const exactFitHeight =
		VIEWPORT_HEIGHT - DEFAULT_SCROLL_PREVIOUS_ITEM_PEEK - PROMPT_HEIGHT;

	it("follows new output after the last block of an anchored turn expands to fill the view", async () => {
		const user = userEvent.setup();
		const update = renderTranscript([history]);
		const blockRow = <BlockRow key="block" expandedHeight={exactFitHeight} />;
		await update([history, prompt, blockRow]);

		await user.click(summaryButton());
		await update([history, prompt, blockRow, nextRow]);

		expect(await visibleRowsAfterLayout()).toContain("next");
	});

	it.each([
		["fills the view", exactFitHeight, []],
		// At 350px the block fits alone but not below the pinned prompt.
		["reveals its end above the answer", 350, [nextRow]],
	])(
		"restores the prompt after a block %s and collapses",
		async (_, height, below) => {
			const user = userEvent.setup();
			const update = renderTranscript([history]);
			await update([
				history,
				prompt,
				<BlockRow key="block" expandedHeight={height} />,
				below,
			]);
			const pinned = await visibleRowsAfterLayout();

			await user.click(summaryButton());
			await flushLayout();
			await user.click(summaryButton());

			expect(await visibleRowsAfterLayout()).toEqual(pinned);
		},
	);

	const renderJumpTranscript = async (
		messageId: string,
		beforePrompt?: React.ReactNode,
	) => {
		const update = renderTranscript([history]);
		await update([
			history,
			beforePrompt,
			prompt,
			<BlockRow key="block" expandedHeight={350} />,
			nextRow,
			<JumpRow key="jump" messageId={messageId} />,
		]);
		await flushLayout();
		return screen.getByRole("button", { name: `Jump to ${messageId}` });
	};

	it.each([
		["prompt", null],
		// The note fits inside the peek above a newly pinned prompt.
		["note", row("note", 40)],
	] as const)(
		"preserves a jump to the %s when the expanded block collapses",
		async (messageId, beforePrompt) => {
			const user = userEvent.setup();
			const jump = await renderJumpTranscript(messageId, beforePrompt);
			await user.click(summaryButton());
			await flushLayout();
			await user.click(jump);
			await flushLayout();
			const jumped = viewport().scrollTop;

			await user.click(summaryButton());
			await flushLayout();
			expect(viewport().scrollTop).toBe(jumped);
		},
	);

	it.each([
		["stays closed", "history-9", false],
		["collapses on return", "history-3", true],
	] as const)(
		"can scroll back to the pinned prompt after a jump into history if the block %s",
		async (_, messageId, expand) => {
			const user = userEvent.setup();
			const jump = await renderJumpTranscript(messageId);
			const pinned = viewport().scrollTop;
			if (expand) {
				await user.click(summaryButton());
				await flushLayout();
			}
			await user.click(jump);
			await flushLayout();
			expect(viewport().scrollTop).toBeLessThan(pinned);

			scrollByWheel(1000);
			await flushLayout();
			if (expand) {
				await user.click(summaryButton());
				await flushLayout();
			}
			expect(viewport().scrollTop).toBe(pinned);
		},
	);

	it("keeps the reader above the prompt when a tall block collapses", async () => {
		const user = userEvent.setup();
		const update = renderTranscript([history]);
		await update([
			history,
			prompt,
			<BlockRow key="block" expandedHeight={600} />,
			nextRow,
		]);
		await user.click(summaryButton());
		await flushLayout();
		scrollByWheel(-240);
		await flushLayout();
		const reading = viewport().scrollTop;

		await user.click(summaryButton());
		await flushLayout();
		expect(viewport().scrollTop).toBe(reading);
	});

	it.each([
		["the pinned prompt", prompt, "history-9", 0],
		// Leave the disclosure above the jump destination within reach.
		["a history jump", row("note", 40), "note", 64],
	] as const)(
		"keeps an earlier block in view after returning to %s",
		async (_, target, messageId, scrollMargin) => {
			const user = userEvent.setup();
			const block = <BlockRow key="block" expandedHeight={200} />;
			const jump = <JumpRow key="jump" messageId={messageId} />;
			const update = renderTranscript([history, block], { scrollMargin });
			await update([history, block, target, jump]);
			await flushLayout();
			await user.click(
				screen.getByRole("button", { name: `Jump to ${messageId}` }),
			);
			await flushLayout();
			scrollByWheel(-100);
			await flushLayout();
			scrollByWheel(1000);
			await flushLayout();
			const reading = viewport().scrollTop;

			await act(() => user.click(summaryButton()));
			await flushLayout();
			expect(viewport().scrollTop).toBe(reading);
			await update([history, block, target, nextRow, jump]);
			expect((await visibleRowsAfterLayout())[0]).toBe("block");
		},
	);

	it("keeps the reader in place when the last block collapses", async () => {
		const user = userEvent.setup();
		const blockRow = (
			<BlockRow key="block" expandedHeight={600} defaultExpanded />
		);
		const update = renderTranscript([history, blockRow]);

		await user.click(summaryButton());
		await update([history, blockRow, nextRow]);

		expect(await visibleRowsAfterLayout()).not.toContain("next");
	});
});

describe("formatLiveElapsed", () => {
	it.each([
		[0, "0s"],
		[12_000, "12s"],
		[60_000, "1m 00s"],
		[66_000, "1m 06s"],
		[1_106_000, "18m 26s"],
		[3_600_000, "1h 00m"],
		[3_900_000, "1h 05m"],
		[-5_000, "0s"],
	])("formats %dms as %s", (ms, expected) => {
		expect(formatLiveElapsed(ms)).toBe(expected);
	});
});

describe("didPrependIntoBlock", () => {
	it.each([
		["older members joining the front", [3, 5], [1, 3, 5], true],
		[
			"a merged first row growing under a stable key",
			[7, 9],
			[4, 5, 7, 9],
			true,
		],
		["unchanged members", [3, 5], [3, 5], false],
		["appended members", [3, 5], [3, 5, 7], false],
		["replaced members", [3, 5], [1, 2], false],
		["the live row becoming its persisted step", [], [7], false],
	])("%s", (_name, previous, next, expected) => {
		expect(didPrependIntoBlock(previous, next)).toBe(expected);
	});
});
