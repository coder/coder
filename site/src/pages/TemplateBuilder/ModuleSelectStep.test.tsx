import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { API } from "#/api/api";
import type { TemplateBuilderModule } from "#/api/typesGenerated";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ModuleSelectStep.stories";

const { FilterCountsUpdateOnSearch } = composeStories(stories);

function makeModule(
	overrides: Partial<TemplateBuilderModule> &
		Pick<TemplateBuilderModule, "id" | "display_name" | "category">,
): TemplateBuilderModule {
	return {
		description: "",
		icon: "",
		version: "1.0.0",
		compatible_os: ["linux"],
		conflicts_with: [],
		variables: [],
		...overrides,
	};
}

const modules: TemplateBuilderModule[] = [
	{
		id: "code-server",
		display_name: "code-server",
		description: "Run VS Code in the browser.",
		category: "IDE",
		icon: "/icon/code.svg",
	},
	{
		id: "jetbrains-gateway",
		display_name: "JetBrains Gateway",
		description: "Connect JetBrains IDEs to your workspace.",
		category: "IDE",
	},
	{
		id: "git-clone",
		display_name: "Git Clone",
		description: "Clone a git repository on workspace start.",
		category: "Source Control",
	},
	{
		id: "claude-code",
		display_name: "Claude Code",
		description: "Run Claude Code in your workspace.",
		category: "AI",
	},
	{
		id: "jfrog-artifactory",
		display_name: "JFrog Artifactory",
		description: "Configure JFrog Artifactory access.",
		category: "Security",
	},
].map(makeModule);

describe("ModuleSelectStep", () => {
	it("updates category counts and filters module cards when searching", async () => {
		const user = userEvent.setup();
		vi.spyOn(API, "getTemplateBuilderModules").mockResolvedValue({ modules });

		render(<FilterCountsUpdateOnSearch />);

		const allRadio = await screen.findByRole("radio", {
			name: /All \(5\s*modules\)/,
		});
		expect(allRadio).toBeChecked();
		expect(screen.getAllByRole("checkbox")).toHaveLength(5);
		expect(
			screen.getByRole("radio", { name: /IDE \(2\s*modules\)/ }),
		).not.toBeChecked();
		expect(
			screen.getByRole("radio", { name: /AI \(1\s*module\)/ }),
		).not.toBeChecked();

		await user.type(screen.getByPlaceholderText("Search modules..."), "code");

		expect(
			screen.getByRole("radio", { name: /All \(2\s*modules\)/ }),
		).toBeChecked();
		expect(
			screen.getByRole("radio", { name: /IDE \(1\s*module\)/ }),
		).not.toBeChecked();
		expect(
			screen.getByRole("radio", { name: /AI \(1\s*module\)/ }),
		).not.toBeChecked();
		expect(
			screen.getByRole("radio", { name: /Source Control \(0\s*modules\)/ }),
		).not.toBeChecked();
		expect(
			screen.getByRole("radio", { name: /Security \(0\s*modules\)/ }),
		).not.toBeChecked();

		expect(screen.getAllByRole("checkbox")).toHaveLength(2);
		expect(
			screen.getByRole("checkbox", { name: /code-server/ }),
		).not.toBeChecked();
		expect(
			screen.getByRole("checkbox", { name: /Claude Code/ }),
		).not.toBeChecked();
		expect(screen.queryByRole("checkbox", { name: /Git Clone/ })).toBeNull();
	});
});
