import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { focusManager } from "react-query";
import { API } from "#/api/api";
import type { ChatMessage, TemplateDraft } from "#/api/typesGenerated";
import {
	MockChat,
	MockChatMessage,
	MockTemplateDraft,
	MockTemplateDraftFiles,
	MockTemplateDraftProposal,
} from "#/testHelpers/chatEntities";
import {
	MockTemplate,
	MockTemplateVersion,
	mockApiError,
	mockAxiosError,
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
	...MockTemplateDraft,
	template_id: MockTemplate.id,
};

const mockChangedDraft: TemplateDraft = {
	...MockTemplateDraft,
	files_checked: true,
	template_changed: true,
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
	afterEach(() => {
		focusManager.setFocused(undefined);
	});

	beforeEach(() => {
		vi.spyOn(API, "getExperiments").mockResolvedValue(["ai-template-writing"]);
		vi.spyOn(API, "getTemplateByName").mockResolvedValue(MockTemplate);
		vi.spyOn(API.experimental, "getTemplateWritingReadiness").mockResolvedValue(
			{ ready: true, can_fix: false },
		);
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

	it("asks whether a session can start on this template and offers no prompt when it cannot", async () => {
		const readiness = vi
			.spyOn(API.experimental, "getTemplateWritingReadiness")
			.mockResolvedValue({ ready: false, reason: "no_model", can_fix: false });
		const createChat = vi.spyOn(API.experimental, "createChat");
		renderPage();

		await screen.findByText("No model is available");

		expect(readiness).toHaveBeenCalledWith(MockTemplate.id, expect.anything());
		expect(
			screen.queryByRole("textbox", { name: "Describe the change" }),
		).not.toBeInTheDocument();
		expect(createChat).not.toHaveBeenCalled();
	});

	it.each([
		["a new session", ""],
		["an old session", `?chat=${MockChat.id}`],
	])(
		"starts no session for %s when the feature is not enabled",
		async (_, search) => {
			vi.spyOn(API, "getExperiments").mockResolvedValue([]);
			const readiness = vi.spyOn(
				API.experimental,
				"getTemplateWritingReadiness",
			);
			const getChat = vi.spyOn(API.experimental, "getChat");
			const getDraft = vi.spyOn(API.experimental, "getChatTemplateDraft");
			renderPage(search);

			await screen.findByText("Template writing is not enabled");

			expect(readiness).not.toHaveBeenCalled();
			expect(getChat).not.toHaveBeenCalled();
			expect(getDraft).not.toHaveBeenCalled();
		},
	);

	const mockIdleSession = (draft: TemplateDraft) => {
		vi.spyOn(API.experimental, "getChat").mockResolvedValue(MockChat);
		vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
			messages: [],
			queued_messages: [],
			has_more: false,
		});
		return vi
			.spyOn(API.experimental, "getChatTemplateDraft")
			.mockResolvedValue(draft);
	};

	it("starts a check on the draft and reads the draft again", async () => {
		const getDraft = mockIdleSession(MockTemplateDraft);
		const startCheck = vi
			.spyOn(API.experimental, "startChatTemplateDraftCheck")
			.mockResolvedValue({ id: "check-1", status: "running" });
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.click(
			await screen.findByRole("button", { name: "Check files" }),
		);

		await waitFor(() =>
			expect(startCheck).toHaveBeenCalledExactlyOnceWith(MockChat.id),
		);
		await waitFor(() => expect(getDraft).toHaveBeenCalledTimes(2));
	});

	it("publishes the checked draft of the chat", async () => {
		mockIdleSession({ ...MockTemplateDraft, files_checked: true });
		const publish = vi
			.spyOn(API.experimental, "publishChatTemplateDraft")
			.mockResolvedValue(MockTemplateVersion);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.click(await screen.findByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Publish" }));

		await waitFor(() =>
			expect(publish).toHaveBeenCalledExactlyOnceWith(MockChat.id, {
				name: "",
				message: "",
				make_active: false,
				accept_template_change: false,
			}),
		);
		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);
	});

	it("keeps reading the draft while a check the user started runs", async () => {
		const getDraft = mockIdleSession({
			...MockTemplateDraft,
			last_check: { id: "check-1", status: "running" },
		});
		renderPage(`?chat=${MockChat.id}`);

		await waitFor(() => expect(getDraft.mock.calls.length).toBeGreaterThan(1), {
			timeout: 5000,
		});
	});

	it("keeps the publish dialog open with the error when the publish is refused", async () => {
		mockIdleSession({ ...MockTemplateDraft, files_checked: true });
		const publish = vi
			.spyOn(API.experimental, "publishChatTemplateDraft")
			.mockRejectedValue(
				mockApiError({ message: "The template already has this version." }),
			);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.click(await screen.findByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Publish" }));

		await within(dialog).findByText("The template already has this version.");
		expect(publish).toHaveBeenCalledOnce();
	});

	it("opens the publish dialog again without the error of the last attempt", async () => {
		mockIdleSession({ ...MockTemplateDraft, files_checked: true });
		vi.spyOn(API.experimental, "publishChatTemplateDraft").mockRejectedValue(
			mockApiError({ message: "The template already has this version." }),
		);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.click(await screen.findByRole("button", { name: "Publish" }));
		let dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Publish" }));
		await within(dialog).findByText("The template already has this version.");
		await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
		await user.click(await screen.findByRole("button", { name: "Publish" }));
		dialog = await screen.findByRole("dialog");

		expect(
			within(dialog).queryByText("The template already has this version."),
		).not.toBeInTheDocument();
	});

	it("stops reading the draft once the server says the template can no longer be edited", async () => {
		vi.spyOn(API.experimental, "getChat").mockResolvedValue(MockChat);
		vi.spyOn(API.experimental, "getChatMessages").mockResolvedValue({
			messages: [],
			queued_messages: [],
			has_more: false,
		});
		const getDraft = vi
			.spyOn(API.experimental, "getChatTemplateDraft")
			.mockRejectedValue(
				mockAxiosError({
					status: 403,
					message: "You can no longer edit this template.",
				}),
			);
		const getProposal = vi.spyOn(
			API.experimental,
			"getChatTemplateDraftProposal",
		);
		renderPage(`?chat=${MockChat.id}`);

		await screen.findByText("You can no longer edit this template");

		expect(getDraft).toHaveBeenCalledOnce();
		expect(getProposal).not.toHaveBeenCalled();
	});

	it("reads the draft again after a refused action, so lost access closes the session", async () => {
		const getDraft = mockIdleSession({
			...MockTemplateDraft,
			files_checked: false,
		});
		const refused = mockAxiosError({
			status: 403,
			message: "You can no longer edit this template.",
		});
		vi.spyOn(API.experimental, "startChatTemplateDraftCheck").mockRejectedValue(
			refused,
		);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		const check = await screen.findByRole("button", { name: "Check files" });
		getDraft.mockRejectedValue(refused);
		await user.click(check);

		await waitFor(() => expect(getDraft).toHaveBeenCalledTimes(2));
	});

	it("reads the draft again after a refused prompt, so lost access closes the session", async () => {
		const getDraft = mockIdleSession(MockTemplateDraft);
		const refused = mockAxiosError({
			status: 403,
			message: "You can no longer edit this template.",
		});
		vi.spyOn(API.experimental, "createChatMessage").mockRejectedValue(refused);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.type(
			await screen.findByRole("textbox", { name: "Describe the change" }),
			"add a disk size parameter",
		);
		getDraft.mockRejectedValue(refused);
		await user.click(screen.getByRole("button", { name: "Send" }));

		await waitFor(() => expect(getDraft).toHaveBeenCalledTimes(2));
	});

	it("does not accept a template change that a background read found while the dialog was open", async () => {
		const getDraft = mockIdleSession({
			...MockTemplateDraft,
			files_checked: true,
		});
		const publish = vi
			.spyOn(API.experimental, "publishChatTemplateDraft")
			.mockResolvedValue(MockTemplateVersion);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.click(await screen.findByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		getDraft.mockResolvedValue(mockChangedDraft);
		const reads = getDraft.mock.calls.length;
		// The tab gets focus again, which reads the draft in the background.
		act(() => {
			focusManager.setFocused(false);
			focusManager.setFocused(true);
		});
		await waitFor(() =>
			expect(getDraft.mock.calls.length).toBeGreaterThan(reads),
		);
		// The page behind the dialog warns once the read has arrived.
		await screen.findByText("The template changed since this draft started");
		await user.click(within(dialog).getByRole("button", { name: /^Publish/ }));

		await waitFor(() =>
			expect(publish).toHaveBeenCalledExactlyOnceWith(
				MockChat.id,
				expect.objectContaining({ accept_template_change: false }),
			),
		);
	});

	it("publishes over a template that changed after the dialog opened only once the server refused and the user chose publish anyway", async () => {
		const getDraft = mockIdleSession({
			...MockTemplateDraft,
			files_checked: true,
		});
		const publish = vi
			.spyOn(API.experimental, "publishChatTemplateDraft")
			.mockRejectedValueOnce(
				mockAxiosError({
					status: 409,
					message: "The template changed since this draft started.",
				}),
			)
			.mockResolvedValue(MockTemplateVersion);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		await user.click(await screen.findByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		// Another user makes a different version active while the dialog is open.
		getDraft.mockResolvedValue(mockChangedDraft);
		await user.click(within(dialog).getByRole("button", { name: "Publish" }));
		await user.click(
			await within(dialog).findByRole("button", { name: "Publish anyway" }),
		);

		await waitFor(() => expect(publish).toHaveBeenCalledTimes(2));
		expect(publish).toHaveBeenNthCalledWith(
			1,
			MockChat.id,
			expect.objectContaining({ accept_template_change: false }),
		);
		expect(publish).toHaveBeenNthCalledWith(
			2,
			MockChat.id,
			expect.objectContaining({ accept_template_change: true }),
		);
	});

	it("takes no prompt in an old session while template writing is turned off, and still checks the draft", async () => {
		vi.spyOn(API.experimental, "getTemplateWritingReadiness").mockResolvedValue(
			{ ready: false, reason: "disabled", can_fix: false },
		);
		mockIdleSession(MockTemplateDraft);
		const startCheck = vi
			.spyOn(API.experimental, "startChatTemplateDraftCheck")
			.mockResolvedValue({ id: "check-1", status: "running" });
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();

		const input = await screen.findByRole("textbox", {
			name: "Describe the change",
		});
		await waitFor(() => expect(input).toBeDisabled());
		await user.click(screen.getByRole("button", { name: "Check files" }));

		await waitFor(() =>
			expect(startCheck).toHaveBeenCalledExactlyOnceWith(MockChat.id),
		);
	});

	it("keeps the text of a refused prompt, asks again whether the feature is on, and sends nothing more once it is off", async () => {
		mockIdleSession(MockTemplateDraft);
		// The feature is turned off after the page has loaded.
		const readiness = vi
			.spyOn(API.experimental, "getTemplateWritingReadiness")
			.mockResolvedValueOnce({ ready: true, can_fix: false })
			.mockResolvedValue({ ready: false, reason: "disabled", can_fix: false });
		const send = vi
			.spyOn(API.experimental, "createChatMessage")
			.mockRejectedValue(
				mockApiError({
					message: "AI template writing is turned off on this deployment.",
				}),
			);
		renderPage(`?chat=${MockChat.id}`);
		const user = userEvent.setup();
		const input = await screen.findByRole("textbox", {
			name: "Describe the change",
		});

		await user.type(input, "add a disk size parameter");
		await user.click(screen.getByRole("button", { name: "Send" }));

		await waitFor(() => expect(readiness).toHaveBeenCalledTimes(2));
		expect(input).toHaveValue("add a disk size parameter");
		await waitFor(() => expect(input).toBeDisabled());
		await user.click(screen.getByRole("button", { name: "Send" }));
		expect(send).toHaveBeenCalledOnce();
	});
});
