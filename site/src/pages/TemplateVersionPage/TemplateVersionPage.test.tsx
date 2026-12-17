import { screen, within } from "@testing-library/react";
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
	[README_FILENAME]: "Readme",
};

const setup = async () => {
	vi.spyOn(templateVersionUtils, "getTemplateVersionFiles").mockResolvedValue(
		TEMPLATE_VERSION_FILES,
	);

	vi.spyOn(CreateDayString, "createDayString").mockImplementation(
		() => "a minute ago",
	);

	const { router } = renderWithAuth(<TemplateVersionPage />, {
		route: `/templates/${TEMPLATE_NAME}/versions/${VERSION_NAME}`,
		path: "/templates/:template/versions/:version",
		extraRoutes: [
			{ path: "/templates/:template/versions/:version/edit", element: <div /> },
		],
	});
	await waitForLoaderToBeRemoved();
	return router;
};

describe("TemplateVersionPage", () => {
	it("shows files", async () => {
		await setup();
		const files = screen.getByTestId("template-files-content");
		expect(within(files).getByText(TERRAFORM_FILENAME)).toBeInTheDocument();
		expect(within(files).getByText(README_FILENAME)).toBeInTheDocument();
	});

	it("opens the edit page of a file", async () => {
		const router = await setup();
		const files = screen.getByTestId("template-files-content");
		const [, readmeEditLink] = within(files).getAllByRole("link", {
			name: "Edit",
		});
		await userEvent.click(readmeEditLink);
		expect(router.state.location).toMatchObject({
			pathname: `/templates/${TEMPLATE_NAME}/versions/${VERSION_NAME}/edit`,
			search: `?path=${README_FILENAME}`,
		});
	});
});
