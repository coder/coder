import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useMutation, useQueryClient } from "react-query";
import { API } from "#/api/api";
import {
	chatAutomationsForChatKey,
	updateChatAutomation,
} from "#/api/queries/chatAutomations";
import type { ChatMessage } from "#/api/typesGenerated";
import { toast } from "#/components/Toaster/toast";
import {
	MockChat,
	MockChatAttachment,
	MockChatAutomation,
	MockChatDiffStatus,
	MockChatMessage,
	MockNewChatAutomation,
	mockChatCost,
} from "#/testHelpers/chatEntities";
import { mockDragLayout, stubDragDom } from "#/testHelpers/dragDrop";
import { MockUserPreferenceSettings } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import {
	getPersistedCollapsedSections,
	setPersistedSectionCollapsed,
} from "../utils/overviewCardStorage";
import {
	createChatStore,
	isPendingRowID,
	selectOrderedMessageIDs,
} from "./ChatConversation/chatStore";
import { ChatOverviewCard, getOverviewCost } from "./ChatOverviewCard";

const renderOverviewCard = (
	store = createChatStore(),
	hasMoreMessages = false,
) =>
	renderWithAuth(
		<ChatOverviewCard
			id="overview"
			chat={{ ...MockChat, diff_statuses: [MockChatDiffStatus] }}
			store={store}
			workspace={undefined}
			workspaceAgent={undefined}
			isWorkspaceUnavailable={false}
			gitWatcher={{
				repositories: new Map([
					[
						"/home/coder/coder",
						{
							repo_root: "/home/coder/coder",
							branch: "main",
							unified_diff: "+added\n",
						},
					],
				]),
			}}
			hasMoreMessages={hasMoreMessages}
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

describe("ChatOverviewCard live attachments", () => {
	const renderWithAttachments = async (messages: ChatMessage[]) => {
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		const store = createChatStore();
		store.upsertDurableMessages(messages);
		renderOverviewCard(store);
		// Loading the saved order replaces the initial rows with sortable ones.
		await screen.findByRole("button", { name: "Reorder Attachments" });
		return store;
	};

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each([
		{ type: "text/plain", count: 3, trigger: "report-0", dialog: "report-0" },
		{
			type: "image/png",
			count: 6,
			trigger: "View report-0",
			dialog: "Image preview",
		},
	])(
		"keeps the $type preview and its focus target when a newer file pushes it past the cap",
		async ({ type, count, trigger, dialog }) => {
			const user = userEvent.setup();
			const mockMessages = Array.from({ length: count + 1 }, (_, index) => ({
				...MockChatMessage,
				id: index + 1,
				content: [
					{
						...MockChatAttachment.file,
						file_id: `file-${index}`,
						media_type: type,
						name: `report-${index}`,
					},
				],
			}));
			vi.spyOn(API.experimental, "getChatFileText").mockResolvedValue("Notes");
			const store = await renderWithAttachments(mockMessages.slice(0, count));
			const opener = screen.getByRole("button", { name: trigger });
			await user.click(opener);
			const preview = await screen.findByRole("dialog", { name: dialog });

			act(() => store.upsertDurableMessages(mockMessages.slice(count)));

			expect(preview).toHaveFocus();
			await user.keyboard("{Escape}");
			await waitFor(() => expect(opener).toHaveFocus());
		},
	);

	it("moves between the previews of its images and files with the arrow keys", async () => {
		const user = userEvent.setup();
		vi.spyOn(API.experimental, "getChatFileText").mockResolvedValue("Notes");
		await renderWithAttachments([
			{
				...MockChatMessage,
				content: [
					{ ...MockChatAttachment.file, file_id: "notes", name: "notes.txt" },
					{
						...MockChatAttachment.file,
						file_id: "chart",
						media_type: "image/png",
						name: "chart.png",
					},
				],
			},
		]);
		await user.click(screen.getByRole("button", { name: "notes.txt" }));
		await screen.findByRole("dialog", { name: "notes.txt" });

		// The images come before the files, so the last file wraps to the image.
		await user.keyboard("{ArrowRight}");
		await screen.findByRole("dialog", { name: "Image preview" });
		await user.keyboard("{Escape}");

		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: "View chart.png" }),
			).toHaveFocus(),
		);
	});

	it("stays on All when a source disappears and later returns", async () => {
		const user = userEvent.setup();
		const mockUpload = {
			...MockChatMessage,
			content: [MockChatAttachment.file],
		};
		const mockReport: ChatMessage = {
			...MockChatMessage,
			id: 2,
			role: "assistant",
			content: [
				{ ...MockChatAttachment.file, file_id: "report", name: "report.txt" },
			],
		};
		const store = await renderWithAttachments([mockUpload, mockReport]);
		const filter = screen.getByRole("button", {
			name: "Filter attachments: All",
		});
		await user.click(filter);
		await user.click(
			await screen.findByRole("menuitemradio", { name: /^Agent/ }),
		);
		expect(filter).toHaveAccessibleName("Filter attachments: Agent");

		act(() => store.upsertDurableMessages([{ ...mockReport, content: [] }]));
		act(() => store.upsertDurableMessages([{ ...mockReport, id: 3 }]));

		await user.click(
			screen.getByRole("button", { name: /Filter attachments/ }),
		);
		expect(
			await screen.findByRole("menuitemradio", { name: /^All/ }),
		).toBeChecked();
	});
});

describe("ChatOverviewCard earlier attachments", () => {
	const mockOldestLoadedMessage: ChatMessage = { ...MockChatMessage, id: 41 };
	const mockNewestLoadedMessage: ChatMessage = {
		...MockChatMessage,
		id: 42,
		role: "assistant",
	};
	const requestBeforeOldestLoadedMessage = [
		MockChat.id,
		{ before_id: mockOldestLoadedMessage.id },
		expect.any(AbortSignal),
	];

	const renderWithLoadedMessages = (hasMoreMessages = true) => {
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		const store = createChatStore();
		store.upsertDurableMessages([
			mockOldestLoadedMessage,
			mockNewestLoadedMessage,
		]);
		renderOverviewCard(store, hasMoreMessages);
		return store;
	};

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it.each([
		{
			name: "asks for attachments before the loaded page",
			hasMoreMessages: true,
			calls: [requestBeforeOldestLoadedMessage],
		},
		{
			name: "skips the request when all are loaded",
			hasMoreMessages: false,
			calls: [],
		},
	])("$name", async ({ hasMoreMessages, calls }) => {
		const getChatAttachments = vi
			.spyOn(API.experimental, "getChatAttachments")
			.mockResolvedValue({ attachments: [MockChatAttachment] });

		renderWithLoadedMessages(hasMoreMessages);
		await screen.findByRole("button", { name: "Repositories" });

		expect(getChatAttachments.mock.calls).toEqual(calls);
	});

	it("asks for attachments before the oldest stored message while it is edited", async () => {
		const getChatAttachments = vi
			.spyOn(API.experimental, "getChatAttachments")
			.mockResolvedValue({ attachments: [MockChatAttachment] });
		const store = renderWithLoadedMessages();

		act(() => {
			void store.runPendingAction(
				{
					kind: "edit",
					editedMessageID: mockOldestLoadedMessage.id,
					content: [{ type: "text", text: "edited" }],
				},
				() => new Promise(() => {}),
			);
		});
		// The oldest shown ID is not a valid before_id.
		expect(
			selectOrderedMessageIDs(store.getSnapshot()).every(isPendingRowID),
		).toBe(true);

		await waitFor(() => expect(getChatAttachments).toHaveBeenCalled());
		expect(getChatAttachments.mock.calls).toEqual([
			requestBeforeOldestLoadedMessage,
		]);
	});

	it("keeps the failure while the retry runs and retries once", async () => {
		const user = userEvent.setup();
		const getChatAttachments = vi
			.spyOn(API.experimental, "getChatAttachments")
			.mockRejectedValueOnce(new Error("attachments unavailable"))
			.mockReturnValue(new Promise(() => {}));

		renderWithLoadedMessages();
		await user.click(await screen.findByRole("button", { name: "Retry" }));
		// The retry is pending, so another click must not start a third request.
		await user.click(screen.getByRole("button", { name: /Retry/ }));

		expect(getChatAttachments.mock.calls).toEqual([
			requestBeforeOldestLoadedMessage,
			requestBeforeOldestLoadedMessage,
		]);
	});
});

describe("ChatOverviewCard automations", () => {
	beforeEach(() => {
		vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
			MockUserPreferenceSettings,
		);
		vi.spyOn(API, "getExperiments").mockResolvedValue(["chat-automations"]);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("keeps the failed lookup retryable for a chat with no known creator automation", async () => {
		const user = userEvent.setup();
		const getChatAutomations = vi
			.spyOn(API.experimental, "getChatAutomationsForChat")
			.mockRejectedValueOnce(new Error("automations unavailable"))
			.mockReturnValue(new Promise(() => {}));

		renderOverviewCard();
		await screen.findByRole("button", { name: "Reorder Automations" });
		await user.click(await screen.findByRole("button", { name: "Retry" }));
		// A retry keeps its control visible, but another click must not refetch.
		await user.click(screen.getByRole("button", { name: /Retry/ }));

		expect(getChatAutomations.mock.calls).toEqual([
			[MockChat.id, expect.any(AbortSignal)],
			[MockChat.id, expect.any(AbortSignal)],
		]);
	});

	it.each([
		{
			name: "targeting this chat",
			tabs: 2,
			id: MockChatAutomation.id,
			expand: false,
		},
		{
			name: "that created this chat",
			tabs: 3,
			id: MockNewChatAutomation.id,
			expand: false,
		},
		{
			name: "beyond the initial three rows",
			tabs: 5,
			id: "fourth",
			expand: true,
		},
	])(
		"opens settings for the automation $name",
		async ({ tabs, id, expand }) => {
			vi.spyOn(API.experimental, "getChatAutomationsForChat").mockResolvedValue(
				[
					MockChatAutomation,
					MockNewChatAutomation,
					{ ...MockChatAutomation, id: "third" },
					{ ...MockChatAutomation, id: "fourth" },
				],
			);
			const user = userEvent.setup();
			const { router } = renderWithAuth(
				<ChatOverviewCard
					id="overview"
					chat={{
						...MockChat,
						organization_id: MockChatAutomation.organization_id,
						automation_id: MockNewChatAutomation.id,
					}}
					store={createChatStore()}
					workspace={undefined}
					workspaceAgent={undefined}
					isWorkspaceUnavailable={false}
					gitWatcher={{ repositories: new Map() }}
					hasMoreMessages={false}
					onOpenTarget={vi.fn()}
				/>,
				{
					extraRoutes: [
						{
							path: "/agents/automations/:organization/:automation/edit",
							element: <div />,
						},
					],
				},
			);
			await screen.findByRole("button", { name: "Reorder Automations" });
			if (expand) {
				await user.click(
					screen.getByRole("button", { name: "Show 1 more automation" }),
				);
			}
			if (id === MockNewChatAutomation.id) {
				await user.click(
					screen.getByRole("link", {
						name: /Release notes.*Created this chat/,
					}),
				);
			} else {
				act(() => screen.getByRole("button", { name: "Automations" }).focus());
				// Tab past the reorder handle into the automation links.
				await user.keyboard(`{Tab>${tabs}}{Enter}`);
			}
			expect(router.state.location.pathname).toBe(
				`/agents/automations/${MockChatAutomation.organization_id}/${id}/edit`,
			);
		},
	);

	it("keeps only the creator actionable after a target moves and its refresh fails", async () => {
		const chat = {
			...MockChat,
			organization_id: MockChatAutomation.organization_id,
			automation_id: MockNewChatAutomation.id,
		};
		const retargeted = {
			...MockChatAutomation,
			target_chat_id: "another-chat",
			target_chat: {
				id: "another-chat",
				title: "Another chat",
				archived: false,
			},
		};
		const getChatAutomations = vi
			.spyOn(API.experimental, "getChatAutomationsForChat")
			.mockResolvedValueOnce([MockChatAutomation, MockNewChatAutomation])
			.mockRejectedValue(new Error("refresh unavailable"));
		vi.spyOn(API.experimental, "updateChatAutomation").mockResolvedValue(
			retargeted,
		);
		const user = userEvent.setup();
		const RetargetControl = () => {
			const queryClient = useQueryClient();
			const mutation = useMutation(
				updateChatAutomation(
					queryClient,
					chat.organization_id,
					MockChatAutomation.id,
				),
			);
			return (
				<button
					type="button"
					onClick={() => mutation.mutate({ target_chat_id: "another-chat" })}
				>
					Retarget automation
				</button>
			);
		};
		const { router, queryClient } = renderWithAuth(
			<>
				<RetargetControl />
				<ChatOverviewCard
					id="overview"
					chat={chat}
					store={createChatStore()}
					workspace={undefined}
					workspaceAgent={undefined}
					isWorkspaceUnavailable={false}
					repositories={new Map()}
					hasMoreMessages={false}
					onOpenTarget={vi.fn()}
				/>
			</>,
			{
				extraRoutes: [
					{
						path: "/agents/automations/:organization/:automation/edit",
						element: <div />,
					},
				],
			},
		);
		await screen.findByRole("link", { name: /Daily PR review/ });
		await user.click(
			screen.getByRole("button", { name: "Retarget automation" }),
		);
		await waitFor(() => expect(getChatAutomations).toHaveBeenCalledTimes(2));
		const chatKey = chatAutomationsForChatKey(chat.organization_id, chat.id);
		await waitFor(() =>
			expect(queryClient.getQueryState(chatKey)?.status).toBe("error"),
		);
		expect(queryClient.getQueryData(chatKey)).toEqual([
			retargeted,
			MockNewChatAutomation,
		]);

		act(() => screen.getByRole("button", { name: "Automations" }).focus());
		await user.keyboard("{Tab>2}{Enter}");
		expect(router.state.location.pathname).toBe(
			`/agents/automations/${chat.organization_id}/${MockNewChatAutomation.id}/edit`,
		);
	});
});

describe("ChatOverviewCard collapsed sections", () => {
	afterEach(() => {
		localStorage.clear();
		vi.restoreAllMocks();
	});

	it.each([
		{ name: "Repositories", section: "repositories" },
		{ name: "Automations", section: "automations" },
	])(
		"remembers $name collapsed from its heading for this chat",
		async ({ name, section }) => {
			vi.spyOn(API, "getUserPreferenceSettings").mockResolvedValue(
				MockUserPreferenceSettings,
			);
			vi.spyOn(API, "getExperiments").mockResolvedValue(["chat-automations"]);
			vi.spyOn(API.experimental, "getChatAutomationsForChat").mockResolvedValue(
				[{ ...MockChatAutomation, organization_id: MockChat.organization_id }],
			);
			const user = userEvent.setup();
			renderOverviewCard();
			await screen.findByRole("button", { name: `Reorder ${name}` });

			await user.click(screen.getByRole("button", { name }));
			expect(getPersistedCollapsedSections(MockChat.id)).toEqual([
				section,
				"pull_requests",
			]);

			await user.click(screen.getByRole("button", { name }));
			expect(getPersistedCollapsedSections(MockChat.id)).toEqual([
				"pull_requests",
			]);
		},
	);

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
			"pull_requests",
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
						"automations",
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
