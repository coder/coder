import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ChatOverviewSection, ChatStatus } from "#/api/typesGenerated";
import { MockChatDiffStatus } from "#/testHelpers/chatEntities";
import { mockDragLayout, stubDragDom } from "#/testHelpers/dragDrop";
import { render } from "#/testHelpers/renderHelpers";
import { MockResizeObserver } from "#/testHelpers/resizeObserver";
import { defaultOverviewSectionOrder } from "../utils/overviewSectionOrder";
import {
	type ChatOverview,
	ChatOverviewCardView,
	type OverviewTarget,
} from "./ChatOverviewCardView";

const mockChatOverview: ChatOverview = {
	cost: { total_cost_micros: 1_250_000, unpriced_request_count: 0 },
	isSubagent: false,
	repos: [
		{
			root: "/home/coder/coder",
			name: "coder",
			branch: "ci/queue-only-jobs",
			additions: 82,
			deletions: 33,
		},
	],
	pullRequests: [
		{
			number: "123",
			status: { ...MockChatDiffStatus, pull_request_title: "Queue jobs" },
		},
	],
	subagents: [{ id: "child-1", title: "Find the flake", status: "running" }],
	attachments: [
		{
			key: "1:0",
			role: "assistant",
			file: { type: "file", media_type: "text/html", name: "plan.html" },
			href: "/files/plan.html",
		},
	],
};

const mockCleanRepo: ChatOverview["repos"][number] = {
	root: "/home/coder/clean",
	name: "clean",
	branch: "main",
	additions: 0,
	deletions: 0,
};

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

/**
 * jsdom has no layout, so the test sets the text widths each row measures,
 * then reports a resize to every row.
 */
const stubTextWidths = () => {
	MockResizeObserver.reset();
	vi.stubGlobal("ResizeObserver", MockResizeObserver);
	return (widths: { scrollWidth: number; clientWidth: number }) => {
		vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(
			widths.scrollWidth,
		);
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(
			widths.clientWidth,
		);
		act(() => {
			for (const observer of MockResizeObserver.instances) {
				observer.simulateResize(widths.clientWidth);
			}
		});
	};
};

const renderCard = (
	overview = mockChatOverview,
	props: Partial<React.ComponentProps<typeof ChatOverviewCardView>> = {},
) => {
	const onOpenTarget = vi.fn<(target: OverviewTarget) => void>();
	const onToggleSection = vi.fn<(section: ChatOverviewSection) => void>();
	const onReorderSections = vi.fn<(order: ChatOverviewSection[]) => void>();
	const { router } = render(
		<ChatOverviewCardView
			overview={overview}
			sectionOrder={defaultOverviewSectionOrder}
			onReorderSections={onReorderSections}
			collapsedSections={[]}
			onToggleSection={onToggleSection}
			onOpenTarget={onOpenTarget}
			{...props}
		/>,
	);
	return { onOpenTarget, onToggleSection, onReorderSections, router };
};

const withSubagentStatuses = (statuses: ChatStatus[]): ChatOverview => ({
	...mockChatOverview,
	subagents: statuses.map((status, index) => ({
		id: `child-${index}`,
		title: `Subagent ${index}`,
		status,
	})),
});

describe("ChatOverviewCardView", () => {
	it.each<{ name: RegExp; tab: OverviewTarget["tabId"] }>([
		{ name: /Cost/, tab: "summary" },
		{ name: /^coder/, tab: "git" },
		{ name: /#123 Queue jobs/, tab: "git" },
		{ name: /plan\.html/, tab: "summary" },
	])("opens the $tab tab from the row named $name", async ({ name, tab }) => {
		const user = userEvent.setup();
		const { onOpenTarget } = renderCard();

		await user.click(screen.getByRole("button", { name }));

		expect(onOpenTarget).toHaveBeenCalledExactlyOnceWith({ tabId: tab });
	});

	it("opens nothing from a repository without changes", async () => {
		const user = userEvent.setup();
		const { onOpenTarget } = renderCard({
			...mockChatOverview,
			repos: [mockCleanRepo],
		});

		await user.click(screen.getByText("clean"));

		expect(onOpenTarget).not.toHaveBeenCalled();
	});

	it("opens the child chat from a subagent row", async () => {
		const user = userEvent.setup();
		const { onOpenTarget, router } = renderCard();

		await user.click(screen.getByRole("link", { name: /Find the flake/ }));

		expect(router.state.location.pathname).toBe("/agents/child-1");
		expect(onOpenTarget).not.toHaveBeenCalled();
	});

	it("lists at most 5 non-idle subagents, the ones that need the user first", () => {
		renderCard(
			withSubagentStatuses([
				"running",
				"waiting",
				"running",
				"interrupting",
				"running",
				"error",
				"waiting",
				"requires_action",
			]),
		);

		const section = screen.getByRole("region", {
			name: "Subagents · 6 of 8 not idle",
		});
		const links = within(section).getAllByRole("link");
		expect(links.map((link) => link.textContent)).toEqual(
			[5, 7, 0, 2, 3].map((index) => `Subagent ${index}`),
		);
	});

	it("counts idle subagents instead of showing the empty state", () => {
		renderCard(withSubagentStatuses(["waiting", "waiting", "waiting"]));

		expect(
			screen.getByRole("region", { name: "Subagents · 0 of 3 not idle" }),
		).toHaveAccessibleName();
	});

	it("shows a truncated row's full label in a tooltip on hover", async () => {
		const user = userEvent.setup();
		const measureText = stubTextWidths();
		renderCard();
		measureText({ scrollWidth: 200, clientWidth: 100 });

		const row = screen.getByRole("button", { name: /#123 Queue jobs/ });
		await user.hover(row);

		await waitFor(() =>
			expect(row).toHaveAccessibleDescription("#123 Queue jobs"),
		);
	});

	it("adds no tooltip to a row whose label fits", () => {
		const measureText = stubTextWidths();
		renderCard();
		measureText({ scrollWidth: 100, clientWidth: 100 });

		const row = screen.getByRole("button", { name: /#123 Queue jobs/ });
		act(() => row.focus());

		expect(row).not.toHaveAccessibleDescription();
	});

	it("skips a repository without changes in the tab order", async () => {
		const user = userEvent.setup();
		renderCard({
			...mockChatOverview,
			cost: undefined,
			repos: [mockCleanRepo],
		});

		screen.getByRole("button", { name: "Reorder Repositories" }).focus();

		await user.tab();
		expect(screen.getByRole("button", { name: "Pull requests" })).toHaveFocus();
	});

	it("opens a truncated subagent row's tooltip from the keyboard", async () => {
		const measureText = stubTextWidths();
		renderCard({ ...mockChatOverview, cost: undefined, repos: [] });
		measureText({ scrollWidth: 200, clientWidth: 100 });

		const row = screen.getByRole("link", { name: /Find the flake/ });
		act(() => row.focus());

		await waitFor(() =>
			expect(row).toHaveAccessibleDescription("Find the flake"),
		);
	});

	it("shows a failed earlier attachments request with a retry", async () => {
		const user = userEvent.setup();
		const retry = vi.fn();
		renderCard(
			{ ...mockChatOverview, attachments: [] },
			{
				earlierAttachmentsRequest: {
					error: new Error("Failed to get chat attachments."),
					isRetrying: false,
					retry,
				},
			},
		);

		const section = screen.getByRole("region", { name: "Attachments" });
		await user.click(within(section).getByRole("button", { name: "Retry" }));
		expect(retry).toHaveBeenCalledOnce();
	});

	it("toggles a collapsed section from its heading", async () => {
		const user = userEvent.setup();
		const { onToggleSection } = renderCard(mockChatOverview, {
			collapsedSections: ["pull_requests"],
		});

		await user.click(
			screen.getByRole("button", { name: "Pull requests", expanded: false }),
		);
		expect(onToggleSection).toHaveBeenCalledExactlyOnceWith("pull_requests");
	});

	it("moves a section one place from its arrows, but not past the first place", async () => {
		const user = userEvent.setup();
		const { onReorderSections } = renderCard();

		await user.click(
			screen.getByRole("button", { name: "Move Repositories up" }),
		);
		expect(onReorderSections).not.toHaveBeenCalled();

		await user.click(screen.getByRole("button", { name: "Move Subagents up" }));
		expect(onReorderSections).toHaveBeenCalledExactlyOnceWith([
			"repositories",
			"subagents",
			"pull_requests",
			"attachments",
		]);
	});

	describe("with a drag", () => {
		beforeEach(stubDragDom);

		// dnd-kit's keyboard sensor picks the drop target from measured rects,
		// so the sections stack in the order the card has them at that time.
		// A drag moves the section and holds its place with a hidden copy.
		const layoutSections = () => {
			const card = screen.getByRole("complementary", { name: "Overview" });
			const sectionHeight = 40;
			mockDragLayout((element) => {
				const index = within(card)
					.getAllByRole("region", { hidden: true })
					.findIndex((section) => section.contains(element));
				return index === -1
					? DOMRect.fromRect({ width: 300, height: 600 })
					: DOMRect.fromRect({
							y: index * sectionHeight,
							width: 300,
							height: sectionHeight,
						});
			});
		};

		it("moves a section to where a keyboard drag drops it", async () => {
			const user = userEvent.setup();
			const { onReorderSections } = renderCard();
			layoutSections();

			screen.getByRole("button", { name: "Reorder Repositories" }).focus();
			await user.keyboard("[Space]");
			await user.keyboard("[ArrowDown]");
			await user.keyboard("[ArrowDown]");
			await user.keyboard("[Space]");

			await waitFor(() =>
				expect(onReorderSections).toHaveBeenCalledExactlyOnceWith([
					"pull_requests",
					"subagents",
					"repositories",
					"attachments",
				]),
			);
		});

		it("keeps the order when Escape cancels a keyboard drag", async () => {
			const user = userEvent.setup();
			const { onReorderSections } = renderCard();
			layoutSections();

			screen.getByRole("button", { name: "Reorder Repositories" }).focus();
			await user.keyboard("[Space]");
			await user.keyboard("[ArrowDown]");
			await user.keyboard("[Escape]");

			await waitFor(() =>
				expect(screen.getByRole("status")).toHaveTextContent(
					"Moving Repositories was canceled.",
				),
			);
			expect(onReorderSections).not.toHaveBeenCalled();
		});
	});
});
