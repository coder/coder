import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	renderWithAuth,
	waitForLoaderToBeRemoved,
} from "#/testHelpers/renderHelpers";
import * as CreateDayString from "#/utils/createDayString";
import * as templateVersionUtils from "#/utils/templateVersion";
import TemplateVersionPage from "./TemplateVersionPage";

// jsdom's stylesheet parser throws on the highlighter's shadow-DOM styles, and
// the highlighting itself is not under test here.
vi.mock("#/components/SyntaxHighlighter/SyntaxHighlighter", () => ({
	SyntaxHighlighter: () => <div data-testid="syntax-highlighter" />,
}));

const TEMPLATE_NAME = "coder-ts";
const VERSION_NAME = "12345";
const TERRAFORM_FILENAME = "main.tf";
const README_FILENAME = "readme.md";
const TEMPLATE_VERSION_FILES = {
	[TERRAFORM_FILENAME]: "{}",
	"build/Dockerfile": "FROM scratch",
	[README_FILENAME]: "Readme",
};

const setup = async () => {
	vi.spyOn(templateVersionUtils, "getTemplateVersionFiles").mockResolvedValue(
		TEMPLATE_VERSION_FILES,
	);

	vi.spyOn(CreateDayString, "createDayString").mockImplementation(
		() => "a minute ago",
	);

	renderWithAuth(<TemplateVersionPage />, {
		route: `/templates/${TEMPLATE_NAME}/versions/${VERSION_NAME}`,
		path: "/templates/:template/versions/:version",
	});
	await waitForLoaderToBeRemoved();
};

describe("TemplateVersionPage", () => {
	beforeEach(setup);

	it("keeps the selected file in the URL when collapsing its folder", async () => {
		const user = userEvent.setup();
		const originalURL = window.location.href;
		try {
			await user.click(screen.getByRole("link", { name: "Dockerfile" }));
			await waitFor(() =>
				expect(window.location.hash).toBe("#build/Dockerfile"),
			);
			await user.click(screen.getByRole("button", { name: "build" }));
			expect(window.location.hash).toBe("#build/Dockerfile");
		} finally {
			window.history.replaceState(window.history.state, "", originalURL);
		}
	});

	it("shows files", () => {
		const files = screen.getByTestId("template-files-content");
		expect(within(files).getByText(TERRAFORM_FILENAME)).toBeInTheDocument();
		expect(within(files).getByText(README_FILENAME)).toBeInTheDocument();
	});
});
