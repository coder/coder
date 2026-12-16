import { composeStories } from "@storybook/react-vite";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { CHAT_SEARCH_LIMIT } from "#/api/queries/chats";
import type { Chat } from "#/api/typesGenerated";
import { MockChat } from "#/testHelpers/chatEntities";
import { createTestQueryClient } from "#/testHelpers/renderHelpers";
import * as stories from "./ChatSearchDialog.stories";

const {
	Results,
	BooleanFilterPill,
	ParameterizedFilterPill,
	DiffURLFilterPill,
	TypedFilterAutoDetection,
	CombinedFilterAndText,
} = composeStories(stories);

const mockChats: Chat[] = [
	{
		...MockChat,
		id: "chat-1",
		title: "Fix race condition in auth middleware",
		last_turn_summary: "Added migration script",
	},
	{
		...MockChat,
		id: "chat-2",
		title: "Fix flaky workspace search story",
		last_turn_summary: "Updated keyboard interactions",
	},
];

const renderDialog = (Story: typeof Results) => {
	const queryClient = createTestQueryClient();
	return render(
		<QueryClientProvider client={queryClient}>
			<MemoryRouter initialEntries={["/agents"]}>
				<Story />
			</MemoryRouter>
		</QueryClientProvider>,
	);
};

describe("ChatSearchDialog", () => {
	beforeEach(() => {
		vi.spyOn(API.experimental, "getChats").mockResolvedValue(mockChats);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("queries getChats with a free-text search term", async () => {
		const user = userEvent.setup();
		renderDialog(Results);

		await user.type(
			screen.getByRole("combobox", { name: "Search chats" }),
			"Fix",
		);

		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: 'search:"Fix"' },
				expect.any(AbortSignal),
			);
		});
	});

	it("queries getChats when selecting a boolean filter from the dropdown", async () => {
		const user = userEvent.setup();
		renderDialog(BooleanFilterPill);

		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "Unread" }));

		await screen.findByRole("button", { name: "Remove has_unread filter" });
		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "has_unread:true" },
				expect.any(AbortSignal),
			);
		});
	});

	it("commits a parameterized filter with a trailing space", async () => {
		const user = userEvent.setup();
		renderDialog(ParameterizedFilterPill);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "PR status" }));
		await user.click(searchInput);
		await user.type(searchInput, "open ");

		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "pr_status:open" },
				expect.any(AbortSignal),
			);
		});
		expect(searchInput).toHaveValue("");
	});

	it("commits a parameterized filter on Enter", async () => {
		const user = userEvent.setup();
		renderDialog(ParameterizedFilterPill);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "PR status" }));
		await user.click(searchInput);
		await user.type(searchInput, "closed");
		await user.keyboard("{Enter}");

		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "pr_status:closed" },
				expect.any(AbortSignal),
			);
		});
		expect(searchInput).toHaveValue("");
	});

	it("keeps comma-separated PR status continuations in one filter across Space", async () => {
		const user = userEvent.setup();
		renderDialog(ParameterizedFilterPill);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "PR status" }));
		await user.type(searchInput, "open,");
		await user.keyboard(" ");
		await user.type(searchInput, "merged");
		await user.keyboard("{Enter}");

		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "pr_status:open,merged" },
				expect.any(AbortSignal),
			);
		});
		expect(API.experimental.getChats).not.toHaveBeenCalledWith(
			{ limit: CHAT_SEARCH_LIMIT, q: 'pr_status:open search:"merged"' },
			expect.any(AbortSignal),
		);
	});

	it("normalizes a committed diff_url filter with https://", async () => {
		const user = userEvent.setup();
		const diffURL =
			"github.com/coder/coder/pull/26016/files/1234567890abcdef1234567890abcdef1234567890abcdef";
		renderDialog(DiffURLFilterPill);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "Diff URL" }));
		await user.click(searchInput);
		await user.type(searchInput, `${diffURL} `);

		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: `diff_url:"https://${diffURL}"` },
				expect.any(AbortSignal),
			);
		});
		expect(screen.getByText(`diff_url:${diffURL}`)).toHaveAttribute(
			"title",
			`diff_url:${diffURL}`,
		);
	});

	it("commits a typed filter without a trailing space on Enter", async () => {
		const user = userEvent.setup();
		renderDialog(TypedFilterAutoDetection);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.type(searchInput, "has_unread:true");
		await user.keyboard("{Enter}");

		expect(searchInput).toHaveValue("");
		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "has_unread:true" },
				expect.any(AbortSignal),
			);
		});
	});

	it("extracts a mid-string typed filter and preserves surrounding search text", async () => {
		const user = userEvent.setup();
		renderDialog(TypedFilterAutoDetection);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.type(searchInput, "fix has_unread:true auth");

		expect(searchInput).toHaveValue("fix auth");
		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: 'has_unread:true search:"fix auth"' },
				expect.any(AbortSignal),
			);
		});
	});

	it("does not commit an unbalanced quoted filter until the closing quote", async () => {
		const user = userEvent.setup();
		renderDialog(TypedFilterAutoDetection);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.type(searchInput, 'pr_status:"open ');
		expect(searchInput).toHaveValue('pr_status:"open ');

		await user.type(searchInput, 'merged" ');
		expect(searchInput).toHaveValue("");
		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "pr_status:open,merged" },
				expect.any(AbortSignal),
			);
		});
	});

	it("rejects an empty comma-only incomplete filter and commits once valid", async () => {
		const user = userEvent.setup();
		renderDialog(ParameterizedFilterPill);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "PR status" }));
		await user.type(searchInput, ",,");
		await user.keyboard("{Enter}");

		expect(searchInput).toHaveValue(",,");

		await user.clear(searchInput);
		await user.type(searchInput, "open");
		await user.keyboard("{Enter}");
		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "pr_status:open" },
				expect.any(AbortSignal),
			);
		});
		expect(API.experimental.getChats).not.toHaveBeenCalledWith(
			{ limit: CHAT_SEARCH_LIMIT, q: "pr_status:" },
			expect.any(AbortSignal),
		);
	});

	it("replaces an active filter pill when typing a duplicate key", async () => {
		const user = userEvent.setup();
		renderDialog(BooleanFilterPill);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "Unread" }));
		await user.type(searchInput, "has_unread:false ");

		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: "has_unread:false" },
				expect.any(AbortSignal),
			);
		});
		expect(screen.queryByText("has_unread:true")).toBeNull();
	});

	it("combines a selected filter pill with free-text search", async () => {
		const user = userEvent.setup();
		renderDialog(CombinedFilterAndText);

		const searchInput = screen.getByRole("combobox", { name: "Search chats" });
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: "Unread" }));
		await user.click(searchInput);
		await user.type(searchInput, "Fix");

		await waitFor(() => {
			expect(API.experimental.getChats).toHaveBeenCalledWith(
				{ limit: CHAT_SEARCH_LIMIT, q: 'has_unread:true search:"Fix"' },
				expect.any(AbortSignal),
			);
		});
	});
});
