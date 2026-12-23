import {
	act,
	fireEvent,
	render as renderReact,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HttpResponse, http } from "msw";
import { MemoryRouter } from "react-router";
import type { ChatStatus } from "#/api/typesGenerated";
import { TooltipProvider } from "#/components/Tooltip/Tooltip";
import { MockChatDiffStatus } from "#/testHelpers/chatEntities";
import { mockDragLayout, stubDragDom } from "#/testHelpers/dragDrop";
import { render } from "#/testHelpers/renderHelpers";
import { MockResizeObserver } from "#/testHelpers/resizeObserver";
import { server } from "#/testHelpers/server";
import type { OverviewAttachment } from "../utils/overviewAttachments";
import {
	type OverviewSectionId,
	overviewSectionIds,
} from "../utils/overviewSections";
import {
	type ChatOverview,
	ChatOverviewCardView,
	type OverviewTarget,
} from "./ChatOverviewCardView";
import { viewIdFor } from "./GitPanel/gitViews";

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
	branches: [{ ...MockChatDiffStatus, pull_request_title: "Queue jobs" }],
	subagents: [{ id: "child-1", title: "Find the flake", status: "running" }],
	attachments: [
		{
			key: "1:0",
			role: "assistant",
			source: "agent",
			file: { type: "file", media_type: "text/html", name: "plan.html" },
			href: "/files/plan.html",
		},
	],
	hasEvictedAttachments: false,
};

const mockNotes: OverviewAttachment = {
	key: "notes.md",
	role: "assistant",
	source: "agent",
	file: {
		type: "file",
		media_type: "text/markdown",
		name: "notes.md",
		file_id: "notes.md",
	},
	href: "/files/notes.md",
};

const mockScreenshot: OverviewAttachment = {
	...mockNotes,
	key: "queue.png",
	file: { ...mockNotes.file, media_type: "image/png", name: "queue.png" },
	href: "/files/queue.png",
};

const mockReports: OverviewAttachment[] = ["q1.pdf", "q2.pdf", "q3.pdf"].map(
	(name) => ({
		...mockNotes,
		key: name,
		file: { ...mockNotes.file, media_type: "application/pdf", name },
		href: `/files/${name}`,
	}),
);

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

const renderCard = (overview = mockChatOverview) => {
	const onOpenTarget = vi.fn<(target: OverviewTarget) => void>();
	const onToggleSection = vi.fn<(section: OverviewSectionId) => void>();
	const onReorderSections = vi.fn<(order: OverviewSectionId[]) => void>();
	const { router } = render(
		<ChatOverviewCardView
			overview={overview}
			sectionOrder={overviewSectionIds}
			onReorderSections={onReorderSections}
			collapsedSections={[]}
			onToggleSection={onToggleSection}
			onOpenTarget={onOpenTarget}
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

const LiveCardWrapper: React.FC<React.PropsWithChildren> = ({ children }) => (
	<MemoryRouter>
		<TooltipProvider>{children}</TooltipProvider>
	</MemoryRouter>
);

describe("ChatOverviewCardView live section order", () => {
	beforeEach(stubDragDom);

	it("does not save a drop after a repository appears mid-drag", async () => {
		const user = userEvent.setup();
		const onReorderSections = vi.fn();
		const card = (overview: ChatOverview) => (
			<ChatOverviewCardView
				overview={overview}
				sectionOrder={overviewSectionIds}
				onReorderSections={onReorderSections}
				collapsedSections={[]}
				onToggleSection={vi.fn()}
				onOpenTarget={vi.fn()}
			/>
		);
		const { rerender } = renderReact(card({ ...mockChatOverview, repos: [] }), {
			wrapper: LiveCardWrapper,
		});
		const handles = screen.getAllByRole("button", { name: /^Reorder / });
		mockDragLayout((element) => {
			const held = handles.filter((handle) => element.contains(handle));
			return DOMRect.fromRect({
				y: held.length === 1 ? handles.indexOf(held[0]) * 40 : 0,
				width: 240,
				height: held.length === 1 ? 40 : 400,
			});
		});
		act(() =>
			screen.getByRole("button", { name: "Reorder Subagents" }).focus(),
		);
		await user.keyboard("[Space][ArrowDown]");
		await screen.findByText("Section Subagents is at position 3 of 3.");
		rerender(card(mockChatOverview));
		await user.keyboard("[Space]");
		await screen.findByText("Section Subagents was dropped.");
		expect(onReorderSections).not.toHaveBeenCalled();
	});
});

describe("ChatOverviewCardView", () => {
	it("opens the PR diff from the keyboard", async () => {
		const user = userEvent.setup();
		const { onOpenTarget } = renderCard();
		screen.getByRole("button", { name: /#123 Queue jobs/ }).focus();
		await user.keyboard("{Enter}");
		expect(onOpenTarget).toHaveBeenCalledExactlyOnceWith({
			tabId: "git",
			view: { type: "remote", refId: viewIdFor(MockChatDiffStatus) },
		});
	});

	it("opens the pull request from the context menu", async () => {
		const user = userEvent.setup();
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const { onOpenTarget } = renderCard();
		await user.pointer({
			keys: "[MouseRight]",
			target: screen.getByRole("button", { name: /#123 Queue jobs/ }),
		});
		await user.click(
			await screen.findByRole("menuitem", { name: "Open pull request" }),
		);
		expect(open).toHaveBeenCalledExactlyOnceWith(
			MockChatDiffStatus.url,
			"_blank",
			"noopener,noreferrer",
		);
		expect(onOpenTarget).not.toHaveBeenCalled();
	});

	it.each([
		{ platform: "MacIntel", key: "Meta" },
		{ platform: "Linux x86_64", key: "Control" },
	])(
		"opens the pull request on $key-click on $platform",
		async ({ platform, key }) => {
			vi.stubGlobal("navigator", { ...navigator, platform });
			const user = userEvent.setup();
			const open = vi.spyOn(window, "open").mockReturnValue(null);
			const { onOpenTarget } = renderCard();
			const row = screen.getByRole("button", { name: /#123 Queue jobs/ });
			await user.keyboard(`{${key}>}`);
			await user.pointer({ keys: "[MouseLeft>]", target: row });
			expect(open).toHaveBeenCalledExactlyOnceWith(
				MockChatDiffStatus.url,
				"_blank",
				"noopener,noreferrer",
			);
			await user.pointer({ keys: "[/MouseLeft]", target: row });
			expect(open).toHaveBeenCalledExactlyOnceWith(
				MockChatDiffStatus.url,
				"_blank",
				"noopener,noreferrer",
			);
			expect(onOpenTarget).not.toHaveBeenCalled();
		},
	);

	it("leaves Control-click on macOS to the context menu", async () => {
		vi.stubGlobal("navigator", { ...navigator, platform: "MacIntel" });
		const user = userEvent.setup();
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		renderCard();
		await user.keyboard("{Control>}");
		await user.pointer({
			keys: "[MouseLeft>]",
			target: screen.getByRole("button", { name: /#123 Queue jobs/ }),
		});
		expect(open).not.toHaveBeenCalled();
	});

	it("opens the pull request on Control+Space", async () => {
		vi.stubGlobal("navigator", { ...navigator, platform: "Linux x86_64" });
		const user = userEvent.setup();
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const { onOpenTarget } = renderCard();
		screen.getByRole("button", { name: /#123 Queue jobs/ }).focus();
		await user.keyboard("{Control>}[Space]{/Control}");
		expect(open).toHaveBeenCalledExactlyOnceWith(
			MockChatDiffStatus.url,
			"_blank",
			"noopener,noreferrer",
		);
		expect(onOpenTarget).not.toHaveBeenCalled();
	});

	it("opens the repository's changes from its row", async () => {
		const user = userEvent.setup();
		const { onOpenTarget } = renderCard();

		await user.click(screen.getByRole("button", { name: /^coder/ }));

		expect(onOpenTarget).toHaveBeenCalledExactlyOnceWith({
			tabId: "git",
			view: { type: "local", repoRoot: "/home/coder/coder" },
		});
	});

	it.each<{ name: string | RegExp; section: OverviewSectionId }>([
		{ name: "Repositories", section: "repositories" },
		{ name: "1 branch", section: "pull_requests" },
		{ name: /^Subagents/, section: "subagents" },
		{ name: "1 attachment", section: "attachments" },
	])(
		"toggles the $section section from its heading",
		async ({ name, section }) => {
			const user = userEvent.setup();
			const { onToggleSection } = renderCard();

			await user.click(screen.getByRole("button", { name }));

			expect(onToggleSection).toHaveBeenCalledExactlyOnceWith(section);
		},
	);

	it("moves a section one place from its handle's menu, but not past the first place", async () => {
		const user = userEvent.setup();
		const { onReorderSections } = renderCard();

		await user.click(
			screen.getByRole("button", { name: "Reorder Repositories" }),
		);
		await user.click(screen.getByRole("menuitem", { name: "Move up" }));
		expect(onReorderSections).not.toHaveBeenCalled();

		await user.click(screen.getByRole("menuitem", { name: "Move down" }));
		expect(onReorderSections).toHaveBeenCalledExactlyOnceWith([
			"automations",
			"pull_requests",
			"repositories",
			"subagents",
			"attachments",
		]);
	});

	it("opens its menu from a screen reader's click after a press closed it", async () => {
		const user = userEvent.setup();
		const { onReorderSections } = renderCard();
		const handle = screen.getByRole("button", { name: "Reorder Repositories" });
		// The closing press's click never reaches the handle.
		await user.click(handle);
		await user.click(handle);

		// Assistive technology clicks with no pointer press and a click count
		// of 0.
		fireEvent.click(handle);
		await user.click(
			await screen.findByRole("menuitem", { name: "Move down" }),
		);

		expect(onReorderSections).toHaveBeenCalledExactlyOnceWith([
			"automations",
			"pull_requests",
			"repositories",
			"subagents",
			"attachments",
		]);
	});

	it("keeps focus when a live update joins separate groups from the same repository", async () => {
		const user = userEvent.setup();
		const mockOtherPR = {
			...MockChatDiffStatus,
			git_branch: "fix/timing",
			pr_number: 124,
			url: "https://github.example.com/coder/coder/pull/124",
		};
		const mockDocsPR = {
			...MockChatDiffStatus,
			remote_origin: "https://github.example.com/coder/docs.git",
			pr_number: 125,
			url: "https://github.example.com/coder/docs/pull/125",
		};
		const onOpenTarget = vi.fn();
		const card = (primaryBranch: ChatOverview["primaryBranch"]) => (
			<ChatOverviewCardView
				overview={{
					...mockChatOverview,
					branches: [mockOtherPR, mockDocsPR, MockChatDiffStatus],
					primaryBranch,
				}}
				sectionOrder={overviewSectionIds}
				collapsedSections={[]}
				onToggleSection={vi.fn()}
				onReorderSections={undefined}
				onOpenTarget={onOpenTarget}
			/>
		);
		const { rerender } = renderReact(card(MockChatDiffStatus), {
			wrapper: LiveCardWrapper,
		});
		screen.getByRole("button", { name: /#124/ }).focus();
		rerender(card(mockOtherPR));
		await user.keyboard("{Enter}");
		expect(onOpenTarget).toHaveBeenCalledExactlyOnceWith({
			tabId: "git",
			view: { type: "remote", refId: viewIdFor(mockOtherPR) },
		});
	});

	it("opens the right diff for matching PR numbers and paths on different hosts", async () => {
		const user = userEvent.setup();
		const mockOtherPR = {
			...MockChatDiffStatus,
			remote_origin: "git@github.example.com:coder/coder.git",
			url: "https://github.example.com/coder/coder/pull/123",
		};
		const { onOpenTarget } = renderCard({
			...mockChatOverview,
			branches: [mockOtherPR, MockChatDiffStatus],
		});
		const section = within(
			screen.getByRole("region", { name: "2 branches in 2 repos" }),
		);
		await user.click(
			section.getByRole("button", {
				name: /#123.*github\.example\.com\/coder\/coder/,
			}),
		);
		expect(onOpenTarget).toHaveBeenCalledExactlyOnceWith({
			tabId: "git",
			view: { type: "remote", refId: viewIdFor(mockOtherPR) },
		});
	});

	it("opens the right diff for matching PR numbers across repos and a merged PR past the cap", async () => {
		const user = userEvent.setup();
		const mockDocsPR = {
			...MockChatDiffStatus,
			remote_origin: "https://github.example.com/coder/docs.git",
			url: "https://github.example.com/coder/docs/pull/123",
			approved: true,
		};
		const mockBranch = {
			...MockChatDiffStatus,
			git_branch: "fix/cache",
			url: "https://github.example.com/coder/coder/tree/fix/cache",
			pr_number: undefined,
			pull_request_state: undefined,
			pull_request_title: "",
		};
		const mockMergedPR = {
			...MockChatDiffStatus,
			git_branch: "fix/docs",
			pr_number: 124,
			url: "https://github.example.com/coder/coder/pull/124",
			pull_request_state: "merged",
		};
		const { onOpenTarget } = renderCard({
			...mockChatOverview,
			branches: [mockDocsPR, MockChatDiffStatus, mockBranch, mockMergedPR],
		});
		const section = within(
			screen.getByRole("region", { name: "4 branches in 2 repos" }),
		);
		await user.click(
			section.getByRole("button", { name: /#123.*coder\/coder/ }),
		);
		expect(onOpenTarget).toHaveBeenLastCalledWith({
			tabId: "git",
			view: { type: "remote", refId: viewIdFor(MockChatDiffStatus) },
		});
		await user.tab();
		expect(
			section.getByRole("button", { name: /#123.*coder\/docs/ }),
		).toHaveFocus();
		await user.click(
			section.getByRole("button", { name: "Show 1 more branch" }),
		);
		await user.click(section.getByRole("button", { name: /#124/ }));
		expect(onOpenTarget).toHaveBeenLastCalledWith({
			tabId: "git",
			view: { type: "remote", refId: viewIdFor(mockMergedPR) },
		});
		await user.tab();
		expect(
			section.getByRole("button", { name: "Show fewer branches" }),
		).toHaveFocus();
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

	it("lists active subagents first and fills the five slots with recent history", async () => {
		const user = userEvent.setup();
		const { router } = renderCard(
			withSubagentStatuses([
				"waiting",
				"running",
				"error",
				"waiting",
				"requires_action",
				"waiting",
				"error",
			]),
		);

		const section = screen.getByRole("region", {
			name: "Subagents · 2 of 7 active",
		});
		const children = within(section);
		expect(
			children.getAllByRole("link").map((link) => link.textContent),
		).toEqual([4, 1, 0, 2, 3].map((index) => `Subagent ${index}`));
		children.getByRole("link", { name: /Subagent 4/ }).focus();
		for (const index of [1, 0, 2, 3]) {
			await user.tab();
			expect(
				children.getByRole("link", { name: new RegExp(`Subagent ${index}$`) }),
			).toHaveFocus();
		}
		await user.keyboard("{Enter}");
		expect(router.state.location.pathname).toBe("/agents/child-3");
	});

	it("shows a truncated row's full label in a tooltip on hover", async () => {
		const user = userEvent.setup();
		const measureText = stubTextWidths();
		renderCard();
		measureText({ scrollWidth: 200, clientWidth: 100 });

		const row = screen.getByRole("button", { name: /#123 Queue jobs/ });
		await user.hover(row);

		await waitFor(() =>
			expect(row).toHaveAccessibleDescription("#123 Queue jobs In review"),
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

		act(() =>
			screen.getByRole("button", { name: "Reorder Repositories" }).focus(),
		);
		await user.tab();

		expect(screen.getByRole("button", { name: "1 branch" })).toHaveFocus();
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
		render(
			<ChatOverviewCardView
				overview={{ ...mockChatOverview, attachments: [] }}
				sectionOrder={overviewSectionIds}
				onReorderSections={vi.fn()}
				collapsedSections={[]}
				onToggleSection={vi.fn()}
				earlierAttachmentsRequest={{
					isLoading: false,
					error: new Error("Failed to get chat attachments."),
					isRetrying: false,
					retry,
				}}
				onOpenTarget={vi.fn()}
			/>,
		);

		const section = screen.getByRole("region", { name: "Attachments" });
		await user.click(within(section).getByRole("button", { name: "Retry" }));
		expect(retry).toHaveBeenCalledOnce();
	});
});

describe("ChatOverviewCardView attachments", () => {
	it("loads a text file's contents when its row is selected", async () => {
		const user = userEvent.setup();
		const onTextRequest = vi.fn();
		server.use(
			http.get("/api/v2/chats/files/notes.md", () => {
				onTextRequest();
				return HttpResponse.text("# Notes");
			}),
		);
		renderCard({ ...mockChatOverview, attachments: [mockNotes] });

		await user.click(screen.getByRole("button", { name: "notes.md" }));

		await waitFor(() => expect(onTextRequest).toHaveBeenCalledOnce());
	});

	it.each([
		{ focused: "preview", role: "button", name: "View queue.png" },
		{ focused: "download", role: "link", name: "Download queue.png" },
	])(
		"moves the focus from an image that fails to load to its file row, past the cap, from its $focused",
		({ role, name }) => {
			renderCard({
				...mockChatOverview,
				attachments: [...mockReports, mockScreenshot],
			});
			const thumbnail = screen.getByRole("button", { name: "View queue.png" });
			act(() => screen.getByRole(role, { name }).focus());

			fireEvent.error(within(thumbnail).getByRole("img"));

			expect(
				screen.getByRole("link", { name: "Download queue.png" }),
			).toHaveFocus();
		},
	);
});
