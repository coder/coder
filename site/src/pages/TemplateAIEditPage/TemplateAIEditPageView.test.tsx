import {
	act,
	cleanup,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import {
	MockTemplateDraft,
	MockTemplateDraftAcceptedFiles,
	MockTemplateDraftFiles,
	MockTemplateDraftProposal,
} from "#/testHelpers/chatEntities";
import { mockApiError } from "#/testHelpers/entities";
import { render } from "#/testHelpers/renderHelpers";
import { MockResizeObserver } from "#/testHelpers/resizeObserver";
import { TemplateAIEditPageView } from "./TemplateAIEditPageView";
import { NO_CHECK_PROGRESS } from "./templateSession";

// The diff viewer needs browser APIs that jsdom lacks. The stand-in says
// which file it shows and whether it shows it as a diff.
vi.mock("#/components/SyntaxHighlighter/SyntaxHighlighter", () => ({
	SyntaxHighlighter: (props: { filename: string; compareWith?: string }) => (
		<div data-testid="code">
			{props.filename}
			{props.compareWith === undefined ? "" : " (diff)"}
		</div>
	),
}));

type Props = React.ComponentProps<typeof TemplateAIEditPageView>;

const renderView = (overrides: Partial<Props> = {}) => {
	const props: Props = {
		templateName: "docker",
		templateLink: "/templates/docker",
		isLoading: false,
		loadError: undefined,
		isUnavailable: false,
		notReady: undefined,
		accessLost: false,
		baseChanged: false,
		isWritingTurnedOff: false,
		draft: undefined,
		transcript: [],
		hasOlderMessages: false,
		isBusy: false,
		checkProgress: NO_CHECK_PROGRESS,
		chatError: undefined,
		files: MockTemplateDraftAcceptedFiles,
		proposal: [],
		proposalCheck: undefined,
		isSending: false,
		isResolving: false,
		isStartingCheck: false,
		isPublishing: false,
		sendError: undefined,
		actionError: undefined,
		publishError: undefined,
		onSend: vi.fn(),
		onAccept: vi.fn(),
		onReject: vi.fn(),
		onCheck: vi.fn(),
		onOpenPublish: vi.fn(),
		onPublish: vi.fn(),
		...overrides,
	};
	render(<TemplateAIEditPageView {...props} />);
	return props;
};

const waitingProposal: Partial<Props> = {
	files: MockTemplateDraftFiles,
	proposal: MockTemplateDraftProposal,
	proposalCheck: { id: "check-1", status: "passed" },
};

describe("TemplateAIEditPageView", () => {
	it("sends the trimmed prompt", async () => {
		const props = renderView();
		const user = userEvent.setup();

		await user.type(
			screen.getByRole("textbox", { name: "Describe the change" }),
			"  add a disk size parameter  ",
		);
		await user.click(screen.getByRole("button", { name: "Send" }));

		expect(props.onSend).toHaveBeenCalledExactlyOnceWith(
			"add a disk size parameter",
			expect.any(Function),
		);
	});

	it("keeps the prompt until the send succeeds", async () => {
		let sent = () => {};
		renderView({
			onSend: (_, done) => {
				sent = done;
			},
		});
		const user = userEvent.setup();
		const input = screen.getByRole("textbox", { name: "Describe the change" });

		await user.type(input, "add a disk size parameter");
		await user.click(screen.getByRole("button", { name: "Send" }));
		expect(input).toHaveValue("add a disk size parameter");

		act(() => sent());
		expect(input).toHaveValue("");
	});

	it("does not send while the model is working", async () => {
		const props = renderView({ isBusy: true });
		const user = userEvent.setup();

		await user.type(
			screen.getByRole("textbox", { name: "Describe the change" }),
			"another change{Enter}",
		);
		await user.click(screen.getByRole("button", { name: "Send" }));

		expect(props.onSend).not.toHaveBeenCalled();
	});

	it("accepts and rejects the proposal", async () => {
		const props = renderView(waitingProposal);
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Accept change" }));
		await user.click(screen.getByRole("button", { name: "Reject" }));

		expect(props.onAccept).toHaveBeenCalledOnce();
		expect(props.onReject).toHaveBeenCalledOnce();
	});

	it("does not accept while the model is still changing the proposal", async () => {
		const props = renderView({ ...waitingProposal, isBusy: true });
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Accept change" }));

		expect(props.onAccept).not.toHaveBeenCalled();
	});

	it("does not offer to accept a proposal whose check failed", async () => {
		const props = renderView({
			...waitingProposal,
			proposalCheck: {
				id: "check-1",
				status: "failed",
				error: "terraform plan: exit status 1",
				error_logs: ['An argument named "colour" is not expected here.'],
			},
		});
		const user = userEvent.setup();

		expect(
			screen.getByRole("button", { name: "Accept change" }),
		).toBeDisabled();
		// What Terraform said is wrong is on the page, not only that it failed.
		expect(screen.getByRole("region", { name: "Output" })).toHaveTextContent(
			'An argument named "colour" is not expected here.',
		);

		await user.click(screen.getByRole("button", { name: "Reject" }));
		expect(props.onReject).toHaveBeenCalledOnce();
	});

	it("opens the first changed file as a diff and other files as they are", async () => {
		renderView(waitingProposal);
		const user = userEvent.setup();

		// README.md sorts first among the files the proposal changes.
		expect(screen.getByTestId("code")).toHaveTextContent("README.md (diff)");

		await user.click(screen.getByRole("button", { name: /variables\.tf/ }));
		expect(screen.getByTestId("code")).toHaveTextContent(/^variables\.tf$/);
	});

	it("shows the files with no decision to make when no proposal waits", () => {
		renderView();

		expect(screen.getByTestId("code")).toHaveTextContent(/^main\.tf$/);
		expect(
			screen.queryByRole("button", { name: "Accept change" }),
		).not.toBeInTheDocument();
		expect(screen.getByRole("region", { name: "Output" })).toHaveTextContent(
			"No import check has run on these files.",
		);
	});

	it("does not publish files that have not passed a check", async () => {
		const props = renderView({ draft: MockTemplateDraft });
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Publish" }));
		await user.click(screen.getByRole("button", { name: "Check files" }));

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(props.onCheck).toHaveBeenCalledOnce();
	});

	it("does not publish while a proposal waits for a decision", async () => {
		renderView({
			draft: { ...MockTemplateDraft, files_checked: true, has_proposal: true },
			proposal: MockTemplateDraftProposal,
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Publish" }));

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("publishes with the suggested message and without making the version active", async () => {
		const props = renderView({
			draft: {
				...MockTemplateDraft,
				files_checked: true,
				suggested_version_message: "Add a disk size parameter",
			},
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Publish" }));

		await waitFor(() =>
			expect(props.onPublish).toHaveBeenCalledExactlyOnceWith(
				{
					name: "",
					message: "Add a disk size parameter",
					make_active: false,
					accept_template_change: false,
				},
				expect.any(Function),
			),
		);
	});

	it("sends the version name, message and active choice the user entered", async () => {
		const props = renderView({
			draft: { ...MockTemplateDraft, files_checked: true },
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		await user.type(
			within(dialog).getByRole("textbox", { name: "Version name" }),
			"bigger-disk",
		);
		await user.type(
			within(dialog).getByRole("textbox", { name: "Message" }),
			"Raise the disk size",
		);
		await user.click(
			within(dialog).getByRole("checkbox", {
				name: "Make this the active version",
			}),
		);
		await user.click(within(dialog).getByRole("button", { name: "Publish" }));

		await waitFor(() =>
			expect(props.onPublish).toHaveBeenCalledExactlyOnceWith(
				{
					name: "bigger-disk",
					message: "Raise the disk size",
					make_active: true,
					accept_template_change: false,
				},
				expect.any(Function),
			),
		);
	});

	it("keeps the publish dialog open until the publish succeeds", async () => {
		const onPublish = vi.fn<Props["onPublish"]>();
		renderView({
			draft: { ...MockTemplateDraft, files_checked: true },
			onPublish,
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Publish" }));
		await waitFor(() => expect(onPublish).toHaveBeenCalledOnce());
		expect(screen.getByRole("dialog")).toBeInTheDocument();

		const published = onPublish.mock.calls[0][1];
		act(() => published());
		await waitFor(() =>
			expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
		);
	});

	it("returns focus to the publish button when the dialog is cancelled", async () => {
		const props = renderView({
			draft: { ...MockTemplateDraft, files_checked: true },
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

		await waitFor(() =>
			expect(screen.getByRole("button", { name: "Publish" })).toHaveFocus(),
		);
		expect(props.onOpenPublish).toHaveBeenCalledOnce();
		expect(props.onPublish).not.toHaveBeenCalled();
	});

	it("does not close the publish dialog while the publish runs", async () => {
		renderView({
			draft: { ...MockTemplateDraft, files_checked: true },
			isPublishing: false,
		});
		const user = userEvent.setup();
		await user.click(screen.getByRole("button", { name: "Publish" }));
		await screen.findByRole("dialog");
		cleanup();

		renderView({
			draft: { ...MockTemplateDraft, files_checked: true },
			isPublishing: true,
		});
		await user.click(screen.getByRole("button", { name: "Publish" }));
		await screen.findByRole("dialog");
		await user.keyboard("{Escape}");

		expect(screen.getByRole("dialog")).toBeInTheDocument();
	});

	it("still lets the user decide on a proposal after the model stopped with an error", async () => {
		const props = renderView({
			draft: { ...MockTemplateDraft, has_proposal: true },
			proposal: MockTemplateDraftProposal,
			chatError: { message: "The model provider is not responding." },
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Accept change" }));

		expect(props.onAccept).toHaveBeenCalledOnce();
	});

	it("names the lost access, not the model, when the turn stopped for it", () => {
		renderView({
			chatError: {
				message: "You can no longer edit this template.",
				kind: "template_access_lost",
			},
		});

		expect(
			screen.getByText("The last request was stopped"),
		).toBeInTheDocument();
		expect(
			screen.queryByText("The model stopped before it finished"),
		).not.toBeInTheDocument();
	});

	it("shows no error box for a refused action once access is lost", () => {
		renderView({
			accessLost: true,
			actionError: mockApiError({
				message: "You can no longer edit this template.",
			}),
		});

		expect(
			screen.getByText("You can no longer edit this template"),
		).toBeInTheDocument();
		expect(
			screen.queryByText("You can no longer edit this template."),
		).not.toBeInTheDocument();
	});

	it("warns on the page that the template changed, before the publish dialog opens", () => {
		renderView({
			draft: { ...MockTemplateDraft, files_checked: true },
			baseChanged: true,
		});

		expect(
			screen.getByText("The template changed since this draft started"),
		).toBeInTheDocument();
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("publishes a draft whose base changed only through the publish anyway button", async () => {
		const props = renderView({
			draft: { ...MockTemplateDraft, files_checked: true },
			baseChanged: true,
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Publish" }));
		const dialog = await screen.findByRole("dialog");
		expect(
			within(dialog).queryByRole("button", { name: "Publish" }),
		).not.toBeInTheDocument();
		expect(props.onPublish).not.toHaveBeenCalled();
		await user.click(
			within(dialog).getByRole("button", { name: "Publish anyway" }),
		);

		await waitFor(() => expect(props.onPublish).toHaveBeenCalledOnce());
		expect(props.onPublish).toHaveBeenCalledWith(
			expect.objectContaining({ accept_template_change: true }),
			expect.any(Function),
		);
	});

	it("takes no prompt while template writing is turned off", async () => {
		const props = renderView({
			draft: MockTemplateDraft,
			isWritingTurnedOff: true,
		});
		const user = userEvent.setup();

		await user.type(
			screen.getByRole("textbox", { name: "Describe the change" }),
			"another change",
		);
		await user.click(screen.getByRole("button", { name: "Send" }));

		expect(props.onSend).not.toHaveBeenCalled();
	});

	describe("conversation scrolling", () => {
		const messagesHeight = vi.fn<() => number>();

		beforeEach(() => {
			messagesHeight.mockReturnValue(900);
			MockResizeObserver.reset();
			vi.stubGlobal("ResizeObserver", MockResizeObserver);
			vi.spyOn(Element.prototype, "scrollHeight", "get").mockImplementation(
				messagesHeight,
			);
			vi.spyOn(Element.prototype, "clientHeight", "get").mockReturnValue(300);
		});

		afterEach(() => {
			vi.unstubAllGlobals();
			vi.restoreAllMocks();
		});

		const scrollMessagesTo = (top: number) => {
			const messages = screen.getByRole("region", { name: "Messages" });
			messages.scrollTop = top;
			fireEvent.scroll(messages);
			return messages;
		};

		const messagesGrowTo = (height: number) => {
			messagesHeight.mockReturnValue(height);
			act(() => MockResizeObserver.getLast().simulateResize(0, height));
		};

		it("shows the newest message when the user sends a prompt from further up", async () => {
			renderView();
			const user = userEvent.setup();
			const messages = scrollMessagesTo(0);

			await user.type(
				screen.getByRole("textbox", { name: "Describe the change" }),
				"add a disk size parameter",
			);
			await user.click(screen.getByRole("button", { name: "Send" }));
			expect(messages.scrollTop).toBe(900);

			messagesGrowTo(1200);
			expect(messages.scrollTop).toBe(1200);
		});

		it("stays where the user scrolled to while the turn goes on", () => {
			renderView({ isBusy: true });
			const messages = scrollMessagesTo(100);

			messagesGrowTo(1200);

			expect(messages.scrollTop).toBe(100);
		});
	});
});
