import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { MockTemplateDraftProposal } from "#/testHelpers/chatEntities";
import { render } from "#/testHelpers/renderHelpers";
import { TemplateAIEditPageView } from "./TemplateAIEditPageView";

// The diff viewer needs browser APIs that jsdom lacks.
vi.mock("#/components/SyntaxHighlighter/SyntaxHighlighter", () => ({
	SyntaxHighlighter: () => null,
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
		checkProgress: { failedChecks: 0, stopped: false, lastError: "" },
		chatError: undefined,
		proposal: [],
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
		const props = renderView({ proposal: MockTemplateDraftProposal });
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Accept" }));
		await user.click(screen.getByRole("button", { name: "Reject" }));

		expect(props.onAccept).toHaveBeenCalledOnce();
		expect(props.onReject).toHaveBeenCalledOnce();
	});

	it("does not accept while the model is still changing the proposal", async () => {
		const props = renderView({
			proposal: MockTemplateDraftProposal,
			isBusy: true,
		});
		const user = userEvent.setup();

		await user.click(screen.getByRole("button", { name: "Accept" }));

		expect(props.onAccept).not.toHaveBeenCalled();
	});
});
