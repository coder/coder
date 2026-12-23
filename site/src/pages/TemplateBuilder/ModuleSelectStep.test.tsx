import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "react-query";
import {
	createTestQueryClient,
	renderComponent,
} from "#/testHelpers/renderHelpers";
import * as stories from "./ModuleSelectStep.stories";

const { FilterCountsUpdateOnSearch } = composeStories(stories);

describe("ModuleSelectStep", () => {
	it("adds the search and category match without dropping a filtered-out selection", async () => {
		const user = userEvent.setup();
		const onChangeModules = vi.fn();
		const queryClient = createTestQueryClient();
		for (const { key, data } of FilterCountsUpdateOnSearch.parameters.queries ??
			[]) {
			queryClient.setQueryData(key, data);
		}
		renderComponent(
			<QueryClientProvider client={queryClient}>
				<FilterCountsUpdateOnSearch
					selectedModuleIds={["jetbrains-gateway"]}
					onChangeModules={onChangeModules}
				/>
			</QueryClientProvider>,
		);

		await user.type(screen.getByLabelText("Search modules"), "code");
		await user.click(screen.getByRole("radio", { name: /IDE \(1\s*module\)/ }));
		await user.click(screen.getByRole("checkbox"));

		expect(onChangeModules).toHaveBeenCalledExactlyOnceWith(
			[{ id: "jetbrains-gateway" }, { id: "code-server" }],
			[
				expect.objectContaining({
					id: "jetbrains-gateway",
					name: "JetBrains Gateway",
				}),
				expect.objectContaining({ id: "code-server", name: "code-server" }),
			],
		);
	});
});
