import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { toast } from "#/components/Toaster/toast";
import {
	MockGroup,
	MockOrganizationMember,
	MockOrganizationMember2,
	MockUserMember,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import { ChatShareButton } from "./ChatSharingPopover";
import * as stories from "./ChatSharingPopover.stories";

const { EmptyACL } = composeStories(stories);

const chatId = "chat-1";

describe("ChatSharingPopover", () => {
	afterEach(() => {
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
	});

	it("adds and removes a group identified by its informative avatar", async () => {
		// Radix waits for image loading, which jsdom does not implement.
		vi.stubGlobal(
			"Image",
			class extends EventTarget {
				complete = true;
				naturalWidth = 1;
				src = "";
			},
		);
		const mockGroup = {
			...MockGroup,
			display_name: "Design",
			avatar_url: "/emojis/1f34c.png",
		};
		const getACL = vi
			.spyOn(API.experimental, "getChatACL")
			.mockResolvedValue({ users: [], groups: [] });
		vi.spyOn(API, "getOrganizationPaginatedMembers").mockResolvedValue({
			members: [],
			count: 0,
		});
		vi.spyOn(API, "getGroupsByOrganization").mockResolvedValue([mockGroup]);
		const updateACL = vi
			.spyOn(API.experimental, "updateChatACL")
			.mockResolvedValue();
		const user = userEvent.setup();
		renderWithAuth(<ChatShareButton chatId={chatId} organizationId="org-1" />);

		await user.click(await screen.findByRole("button", { name: "Share" }));
		await user.click(
			await screen.findByRole("button", {
				name: "User or group Search for user or group",
			}),
		);
		await user.click(
			await screen.findByRole("option", { name: /banana emoji Design/ }),
		);
		getACL.mockResolvedValue({
			users: [],
			groups: [{ ...mockGroup, role: "read" }],
		});
		await user.click(screen.getByRole("button", { name: "Add member" }));
		await waitFor(() =>
			expect(updateACL).toHaveBeenCalledWith(chatId, {
				group_roles: { [mockGroup.id]: "read" },
			}),
		);

		const row = await screen.findByRole("row", { name: /banana emoji Design/ });
		await user.click(within(row).getByRole("button", { name: "Open menu" }));
		await user.click(await screen.findByRole("menuitem", { name: "Remove" }));
		await waitFor(() =>
			expect(updateACL).toHaveBeenLastCalledWith(chatId, {
				group_roles: { [mockGroup.id]: "" },
			}),
		);
	});

	it("copies the absolute chat link to the clipboard", async () => {
		vi.spyOn(API.experimental, "getChatACL").mockResolvedValue({
			users: [],
			groups: [],
		});
		const user = userEvent.setup();
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue();

		renderWithAuth(<ChatShareButton chatId={chatId} organizationId="org-1" />);

		await user.click(await screen.findByRole("button", { name: "Share" }));
		await user.click(await screen.findByRole("button", { name: "Copy link" }));

		expect(writeText).toHaveBeenCalledWith(
			`${window.location.origin}/agents/${chatId}`,
		);
		expect(
			screen.getAllByRole("status").map((status) => status.textContent),
		).toContain("Copied");
	});

	it("clears a user mutation error when adding a group succeeds", async () => {
		vi.spyOn(API.experimental, "getChatACL").mockResolvedValue({
			users: [],
			groups: [],
		});
		vi.spyOn(API, "getOrganizationPaginatedMembers").mockResolvedValue({
			members: [MockOrganizationMember, MockOrganizationMember2],
			count: 2,
		});
		vi.spyOn(API, "getGroupsByOrganization").mockResolvedValue([MockGroup]);
		const updateACL = vi
			.spyOn(API.experimental, "updateChatACL")
			.mockRejectedValueOnce(new Error("User add failed"))
			.mockResolvedValue(undefined);
		const successToast = vi.spyOn(toast, "success");
		const user = userEvent.setup();

		renderWithAuth(<EmptyACL />);

		await user.click(await screen.findByRole("button", { name: "Share" }));
		await user.click(
			await screen.findByRole("button", {
				name: "User or group Search for user or group",
			}),
		);
		await user.type(
			screen.getByPlaceholderText("Search for user or group"),
			MockOrganizationMember2.email,
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockOrganizationMember2.email, "i"),
			}),
		);
		await user.click(screen.getByRole("button", { name: "Add member" }));
		await screen.findByText("User add failed");

		await user.click(screen.getByRole("button", { name: "Clear selection" }));
		await user.click(
			await screen.findByRole("button", {
				name: "User or group Search for user or group",
			}),
		);
		await user.type(
			screen.getByPlaceholderText("Search for user or group"),
			MockGroup.name,
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockGroup.display_name || MockGroup.name, "i"),
			}),
		);
		await user.click(screen.getByRole("button", { name: "Add member" }));

		await waitFor(() => {
			expect(updateACL).toHaveBeenNthCalledWith(1, chatId, {
				user_roles: { [MockUserMember.id]: "read" },
			});
			expect(updateACL).toHaveBeenNthCalledWith(2, chatId, {
				group_roles: { [MockGroup.id]: "read" },
			});
		});
		await waitFor(() => {
			expect(screen.queryByText("User add failed")).toBeNull();
			expect(successToast).toHaveBeenCalledWith("Group added to chat.");
		});
	});

	it("clears a mutation error when the popover is closed and reopened", async () => {
		vi.spyOn(API.experimental, "getChatACL").mockResolvedValue({
			users: [],
			groups: [],
		});
		vi.spyOn(API, "getOrganizationPaginatedMembers").mockResolvedValue({
			members: [MockOrganizationMember, MockOrganizationMember2],
			count: 2,
		});
		vi.spyOn(API, "getGroupsByOrganization").mockResolvedValue([MockGroup]);
		vi.spyOn(API.experimental, "updateChatACL").mockRejectedValue(
			new Error("No share permission"),
		);
		const user = userEvent.setup();

		renderWithAuth(<EmptyACL />);

		const shareButton = await screen.findByRole("button", { name: "Share" });
		await user.click(shareButton);
		await user.click(
			await screen.findByRole("button", {
				name: "User or group Search for user or group",
			}),
		);
		await user.type(
			screen.getByPlaceholderText("Search for user or group"),
			MockOrganizationMember2.email,
		);
		await user.click(
			await screen.findByRole("option", {
				name: new RegExp(MockOrganizationMember2.email, "i"),
			}),
		);
		await user.click(screen.getByRole("button", { name: "Add member" }));
		await screen.findByText("No share permission");

		await user.click(shareButton);
		await waitFor(() => {
			expect(screen.queryByText("Chat sharing")).toBeNull();
		});

		await user.click(shareButton);
		await screen.findByText("Chat sharing");
		expect(screen.queryByText("No share permission")).toBeNull();
	});
});
