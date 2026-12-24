import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { ChatMessage } from "#/api/typesGenerated";
import { MockChat, MockChatMessage } from "#/testHelpers/chatEntities";
import { MockTemplate } from "#/testHelpers/entities";
import { renderWithAuth } from "#/testHelpers/renderHelpers";
import TemplateAIEditPage from "./TemplateAIEditPage";

// The diff viewer needs browser APIs that jsdom lacks.
vi.mock("#/components/SyntaxHighlighter/SyntaxHighlighter", () => ({
	SyntaxHighlighter: () => null,
}));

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
		vi.spyOn(API.experimental, "getChatTemplateDraft").mockResolvedValue({
			chat_id: MockChat.id,
			template_id: MockTemplate.id,
			base_version_id: MockTemplate.active_version_id,
			has_proposal: false,
			created_at: MockChat.created_at,
			updated_at: MockChat.updated_at,
		});
		renderPage(`?chat=${MockChat.id}`);

		const banner = await screen.findByRole("alert");

		expect(banner).toHaveTextContent("Check failed, trying again (2 of 3)");
	});
});
