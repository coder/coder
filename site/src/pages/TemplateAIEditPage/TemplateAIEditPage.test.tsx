import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { ChatMessage, TemplateDraft } from "#/api/typesGenerated";
import {
	MockChat,
	MockChatMessage,
	MockTemplateDraftFiles,
	MockTemplateDraftProposal,
} from "#/testHelpers/chatEntities";
import {
	MockTemplate,
	MockTemplateVersion,
	mockApiError,
} from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import type * as TemplateVersionUtils from "#/utils/templateVersion";
import TemplateAIEditPage from "./TemplateAIEditPage";

// The diff viewer needs browser APIs that jsdom lacks.
vi.mock("#/components/SyntaxHighlighter/SyntaxHighlighter", () => ({
	SyntaxHighlighter: () => null,
}));

// A new session shows the files of the active version, which the page reads
// from the version's archive.
vi.mock("#/utils/templateVersion", async (importOriginal) => ({
	...(await importOriginal<typeof TemplateVersionUtils>()),
	getTemplateVersionFiles: async () => ({ "main.tf": "terraform {}\n" }),
}));

const mockDraft: TemplateDraft = {
	chat_id: MockChat.id,
	template_id: MockTemplate.id,
	base_version_id: MockTemplate.active_version_id,
	has_proposal: false,
	created_at: MockChat.created_at,
	updated_at: MockChat.updated_at,
};

const renderPage = (search = "") =>
	renderWithAuth(<TemplateAIEditPage />, {
		path: "/templates/:organization/:template/ai-edit",
		route: `/templates/${MockTemplate.organization_name}/${MockTemplate.name}/ai-edit${search}`,
	});

const failedCheck = (id: number, failedChecks: number): ChatMessage => ({
	...MockChatMessage,
	id,
	role: "tool",
	content: [
		{
			type: "tool-result",
			tool_name: "check_template",
			result: {
				status: "failed",
				error: "missing brace",
				failed_checks: failedChecks,
				stopped: false,
			},
		},
	],
});

describe("TemplateAIEditPage", () => {
	beforeEach(() => {
		vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
		vi.spyOn(API, "getTemplateVersion").mockResolvedValue(MockTemplateVersion);
		vi.spyOn(API, "getFile").mockResolvedValue(new ArrayBuffer(0));
		vi.spyOn(API.experimental, "getChatTemplateDraftFiles").mockResolvedValue({
			files: MockTemplateDraftFiles,
		});
	});

	it("creates the chat for the template on the first prompt", async () => {
		const createChat = vi
			.spyOn(API.experimental, "createChat")
			.mockResolvedValue({ ...MockChat, id: "new-chat" });
		vi.spyOn(API.experimental, "getChat").mockResolvedValue(MockChat);
		vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
			messages: [],
			queued_messages: [],
			has_more: false,
		});
		vi.spyOn(API.experimental, "getChatTemplateDraft").mockRejectedValue(
			new Error("not needed"),
		);
		const { router } = renderPage();
		const user = userEvent.setup();

		await user.type(
			await screen.findByRole("textbox", { name: "Describe the change" }),
			"add a disk size parameter",
		);
		await user.click(screen.getByRole("button", { name: "Send" }));

		await waitFor(() =>
			expect(router.state.location.search).toBe("?chat=new-chat"),
		);
		expect(createChat).toHaveBeenCalledExactlyOnceWith({
			organization_id: MockTemplate.organization_id,
			template_id: MockTemplate.id,
			content: [{ type: "text", text: "add a disk size parameter" }],
		});
	});

	it("reads check progress from messages the server returns newest first", async () => {
		vi.spyOn(API.experimental, "getChat").mockResolvedValue({
			...MockChat,
			status: "running",
		});
		vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
			messages: [
				failedCheck(4, 2),
				failedCheck(3, 1),
				{ ...MockChatMessage, id: 2 },
				failedCheck(1, 1),
			],
			queued_messages: [],
			has_more: false,
		});
		vi.spyOn(API.experimental, "getChatTemplateDraft").mockResolvedValue(
			mockDraft,
		);
		renderPage(`?chat=${MockChat.id}`);

		const banner = await screen.findByRole("alert");

		expect(banner).toHaveTextContent("Check failed, trying again (2 of 3)");
	});

	it("shows the files of the active version before the first prompt", async () => {
		renderPage();

		expect(
			await screen.findByRole("button", { name: /main\.tf/ }),
		).toBeInTheDocument();
	});

	it("shows no error about the proposal that was just accepted", async () => {
		// Accepting refreshes every query of the session. The proposal is
		// asked for once more before the page learns that none waits, and
		// the server answers that with an error.
		let accepted = false;
		vi.spyOn(API.experimental, "getChat").mockResolvedValue(MockChat);
		vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
			messages: [],
			queued_messages: [],
			has_more: false,
		});
		vi.spyOn(API.experimental, "getChatTemplateDraft").mockImplementation(
			async () => ({ ...mockDraft, has_proposal: !accepted }),
		);
		vi.spyOn(
			API.experimental,
			"getChatTemplateDraftProposal",
		).mockImplementation(async () => {
			if (accepted) {
				throw mockApiError({
					message: "No proposal is waiting on this draft.",
				});
			}
			return { files: MockTemplateDraftProposal };
		});
		vi.spyOn(
			API.experimental,
			"acceptChatTemplateDraftProposal",
		).mockImplementation(async () => {
			accepted = true;
			return mockDraft;
		});
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.click(
			await screen.findByRole("button", { name: "Accept change" }),
		);

		await waitFor(() =>
			expect(
				screen.queryByRole("button", { name: "Accept change" }),
			).not.toBeInTheDocument(),
		);
		expect(
			screen.queryByText("No proposal is waiting on this draft."),
		).not.toBeInTheDocument();
	});
});
