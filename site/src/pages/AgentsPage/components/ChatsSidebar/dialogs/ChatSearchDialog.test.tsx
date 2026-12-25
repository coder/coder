import { composeStories } from "@storybook/react-vite";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { CHAT_SEARCH_LIMIT } from "#/api/queries/chats";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ChatSearchDialog.stories";

const {
	Results,
	BooleanFilterPill,
	ParameterizedFilterPill,
	DiffURLFilterPill,
	TypedFilterAutoDetection,
	CombinedFilterAndText,
} = composeStories(stories);

const openSearch = async (Story: typeof Results, filter?: string) => {
	const user = userEvent.setup();
	render(<Story />);
	const input = screen.getByRole("combobox", { name: "Search chats" });
	if (filter) {
		await user.click(screen.getByRole("button", { name: "Toggle filters" }));
		await user.click(await screen.findByRole("button", { name: filter }));
	}
	await waitFor(() => expect(input).toHaveFocus());
	return { user, input };
};

const expectSearch = (q: string) =>
	waitFor(() => {
		expect(API.experimental.getChats).toHaveBeenLastCalledWith(
			{ limit: CHAT_SEARCH_LIMIT, q },
			expect.any(AbortSignal),
		);
	});

describe("ChatSearchDialog", () => {
	beforeEach(() => {
		vi.spyOn(API.experimental, "getChats").mockResolvedValue([]);
	});

	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("queries getChats with a free-text search term", async () => {
		const { user } = await openSearch(Results);
		await user.keyboard("Fix");
		await expectSearch('search:"Fix"');
	});

	it("applies the Unread dropdown filter and replaces it with a typed duplicate key", async () => {
		const { user, input } = await openSearch(BooleanFilterPill, "Unread");
		await expectSearch("has_unread:true");
		await user.keyboard("has_unread:false ");
		expect(input).toHaveValue("");
		await expectSearch("has_unread:false");
	});

	it("applies the Has workspace dropdown filter in one click", async () => {
		await openSearch(BooleanFilterPill, "Has workspace");
		await expectSearch("has_workspace:true");
	});

	it("commits a parameterized filter with a trailing space", async () => {
		const { user, input } = await openSearch(
			ParameterizedFilterPill,
			"PR status",
		);
		await user.keyboard("open ");
		expect(input).toHaveValue("");
		await expectSearch("pr_status:open");
	});

	it("rejects a comma-only PR status and commits a valid value on Enter", async () => {
		const { user, input } = await openSearch(
			ParameterizedFilterPill,
			"PR status",
		);
		await user.keyboard(",,{Enter}");
		expect(input).toHaveValue(",,");
		await user.clear(input);
		await user.keyboard("closed{Enter}");
		expect(input).toHaveValue("");
		await expectSearch("pr_status:closed");
		expect(API.experimental.getChats).not.toHaveBeenCalledWith(
			{ limit: CHAT_SEARCH_LIMIT, q: "pr_status:" },
			expect.any(AbortSignal),
		);
	});

	it("keeps comma-separated PR status continuations in one filter across Space", async () => {
		const { user, input } = await openSearch(
			ParameterizedFilterPill,
			"PR status",
		);
		await user.keyboard("open, merged{Enter}");
		expect(input).toHaveValue("");
		await expectSearch("pr_status:open,merged");
	});

	it("normalizes a committed diff_url filter with https://", async () => {
		const { user, input } = await openSearch(DiffURLFilterPill, "Diff URL");
		const diffURL = "github.com/coder/coder/pull/26016";
		await user.keyboard(`${diffURL} `);
		expect(input).toHaveValue("");
		await expectSearch(`diff_url:"https://${diffURL}"`);
	});

	it("commits a typed filter without a trailing space on Enter", async () => {
		const { user, input } = await openSearch(TypedFilterAutoDetection);
		await user.keyboard("has_unread:true{Enter}");
		expect(input).toHaveValue("");
		await expectSearch("has_unread:true");
	});

	it("extracts a mid-string typed filter and preserves surrounding search text", async () => {
		const { user, input } = await openSearch(TypedFilterAutoDetection);
		await user.keyboard("fix has_unread:true auth");
		expect(input).toHaveValue("fix auth");
		await expectSearch('has_unread:true search:"fix auth"');
	});

	it("does not commit an unbalanced quoted filter until the closing quote", async () => {
		const { user, input } = await openSearch(TypedFilterAutoDetection);
		await user.keyboard('pr_status:"open ');
		expect(input).toHaveValue('pr_status:"open ');
		await user.keyboard('merged" ');
		expect(input).toHaveValue("");
		await expectSearch("pr_status:open,merged");
	});

	it.each(["Fix", "???"])(
		"combines a selected filter pill with free-text search %j",
		async (text) => {
			const { user } = await openSearch(CombinedFilterAndText, "Unread");
			await user.keyboard(text);
			await expectSearch(`has_unread:true search:"${text}"`);
		},
	);
});
