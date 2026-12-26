import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import {
	MockTemplateDraftAcceptedFiles,
	MockTemplateDraftFiles,
	MockTemplateDraftProposal,
} from "#/testHelpers/chatEntities";
import { render } from "#/testHelpers/renderHelpers";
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
		actionError: undefined,
		onSend: vi.fn(),
		onAccept: vi.fn(),
		onReject: vi.fn(),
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
});
