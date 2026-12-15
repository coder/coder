import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import { toast } from "#/components/Toaster/toast";
import {
	MockChat,
	MockChatDiffStatus,
	mockChatCost,
} from "#/testHelpers/chatEntities";
import { mockDragLayout, stubDragDom } from "#/testHelpers/dragDrop";
import { MockUserPreferenceSettings } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import {
	getPersistedCollapsedSections,
	setPersistedSectionCollapsed,
} from "../utils/overviewCardStorage";
import { createChatStore } from "./ChatConversation/chatStore";
import { ChatOverviewCard, getOverviewCost } from "./ChatOverviewCard";

const renderOverviewCard = () =>
	renderWithAuth(
		<ChatOverviewCard
			id="overview"
			chat={{ ...MockChat, diff_statuses: [MockChatDiffStatus] }}
			store={createChatStore()}
			workspace={undefined}
			workspaceAgent={undefined}
			isWorkspaceUnavailable={false}
			repositories={
				new Map([
					[
						"/home/coder/coder",
						{
							repo_root: "/home/coder/coder",
							branch: "main",
							unified_diff: "+added\n",
						},
					],
				])
			}
			hasMoreMessages={false}
			onOpenTarget={vi.fn()}
		/>,
	);

describe("getOverviewCost", () => {
	const cost = mockChatCost("root", 1_250_000);

	it.each([
		{
			name: "AI Gateway is off",
			showCost: false,
			data: cost,
			isError: false,
			expected: undefined,
		},
		{
			name: "the request is pending",
			showCost: true,
			data: undefined,
			isError: false,
			expected: undefined,
		},
		{
			name: "the request failed",
			showCost: true,
			data: undefined,
			isError: true,
			expected: "unavailable",
		},
		{
			name: "a refetch failed",
			showCost: true,
			data: cost,
			isError: true,
			expected: cost,
		},
		{
			name: "the chat has no requests",
			showCost: true,
			data: { ...cost, request_count: 0 },
			isError: false,
			expected: undefined,
		},
	])(
		"returns $expected when $name",
		({ showCost, data, isError, expected }) => {
			expect(getOverviewCost(showCost, { data, isError })).toEqual(expected);
		},
	);
});

describe("ChatOverviewCard collapsed sections", () => {
	afterEach(() => {
		localStorage.clear();
	});

	it("remembers a section collapsed from its heading for this chat", async () => {
		const user = userEvent.setup();
		renderOverviewCard();

		await user.click(
			await screen.findByRole("button", { name: "Repositories" }),
		);
		expect(getPersistedCollapsedSections(MockChat.id)).toEqual([
			"repositories",
		]);

		await user.click(screen.getByRole("button", { name: "Repositories" }));
		expect(getPersistedCollapsedSections(MockChat.id)).toEqual([]);
	});

	it("collapses the section it shows expanded after another tab collapsed it", async () => {
		const user = userEvent.setup();
		renderOverviewCard();
		const heading = await screen.findByRole("button", {
			name: "Repositories",
		});
		setPersistedSectionCollapsed(MockChat.id, "repositories", true);
		setPersistedSectionCollapsed(MockChat.id, "attachments", true);

		await user.click(heading);

		expect(getPersistedCollapsedSections(MockChat.id)).toEqual([
			"repositories",
			"attachments",
		]);
	});

	it("still toggles the heading when storage is full", async () => {
		const user = userEvent.setup();
		renderOverviewCard();
		const heading = await screen.findByRole("button", { name: "Repositories" });
		const write = vi
			.spyOn(Storage.prototype, "setItem")
			.mockImplementation(() => {
				throw new DOMException("Storage full", "QuotaExceededError");
			});
		try {
			await user.click(heading);
			expect(heading).toHaveAttribute("aria-expanded", "false");
			await user.click(heading);
			expect(heading).toHaveAttribute("aria-expanded", "true");
		} finally {
			write.mockRestore();
		}
	});
});

describe("ChatOverviewCard section order", () => {
	beforeEach(stubDragDom);

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each([false, true])(
		"saves a section moved with the keyboard (failure: %s)",
		async (fails) => {
			const user = userEvent.setup();
			vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
				MockUserPreferenceSettings,
			);
			const update = vi.spyOn(API, "updateUserPreferenceSettings");
			if (fails) {
				update.mockRejectedValue(new Error("Save rejected"));
			} else {
				update.mockResolvedValue(MockUserPreferenceSettings);
			}
			const errorToast = vi.spyOn(toast, "error");
			renderOverviewCard();
			// dnd-kit picks the drop target from measured boxes, so the sections
			// stack in document order and ArrowDown reaches the next one.
			const handles = await screen.findAllByRole("button", {
				name: /^Reorder /,
			});
			mockDragLayout((element) => {
				const held = handles.filter((handle) => element.contains(handle));
				const top = held.length === 1 ? handles.indexOf(held[0]) * 40 : 0;
				return DOMRect.fromRect({
					y: top,
					width: 240,
					height: held.length === 1 ? 40 : 400,
				});
			});

			act(() => handles[0].focus());
			await user.keyboard("[Space]");
			await user.keyboard("[ArrowDown]");
			await screen.findByText("Section Repositories is at position 2 of 2.");
			await user.keyboard("[Space]");

			await waitFor(() =>
				expect(update).toHaveBeenCalledExactlyOnceWith({
					chat_overview_section_order: [
						"pull_requests",
						"repositories",
						"subagents",
						"attachments",
					],
				}),
			);
			if (fails) {
				await waitFor(() =>
					expect(errorToast).toHaveBeenCalledWith("Save rejected"),
				);
			}
		},
	);

	it("keeps the focus on the handle whose menu moves its section with the keyboard", async () => {
		const user = userEvent.setup();
		let saved = MockUserPreferenceSettings;
		const load = vi
			.spyOn(API, "getUserPreferenceSettings")
			.mockImplementation(async () => saved);
		vi.spyOn(API, "updateUserPreferenceSettings").mockImplementation(
			async (request) => {
				saved = {
					...saved,
					chat_overview_section_order: [
						...(request.chat_overview_section_order ?? []),
					],
				};
				return saved;
			},
		);
		renderOverviewCard();
		const handle = await screen.findByRole("button", {
			name: "Reorder Repositories",
		});

		act(() => handle.focus());
		await user.keyboard("{Enter}");
		// Move up is disabled for the first section, so the menu focuses Move down.
		await waitFor(() =>
			expect(screen.getByRole("menuitem", { name: "Move down" })).toHaveFocus(),
		);
		await user.keyboard("{Enter}");
		// The saved order loads again once the move is saved and shown.
		await waitFor(() => expect(load).toHaveBeenCalledTimes(2));

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "Reorder Repositories" }),
			).toHaveFocus(),
		);
	});
});
