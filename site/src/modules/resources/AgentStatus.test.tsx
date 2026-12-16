import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import { renderComponent } from "#/testHelpers/renderHelpers";
import * as stories from "./AgentStatus.stories";

const { Ready } = composeStories(stories);

describe("AgentStatus", () => {
	it.each([
		{ lifecycle_state: "start_error" as const },
		{ lifecycle_state: "start_timeout" as const },
	])(
		"reports Ready status for connected agents with lifecycle_state $lifecycle_state",
		({ lifecycle_state }) => {
			const { agent } = Ready.args;
			if (!agent) {
				throw new Error("Expected a connected agent");
			}
			renderComponent(<Ready agent={{ ...agent, lifecycle_state }} />);

			expect(screen.getByRole("status")).toHaveAccessibleName("Ready");
			expect(screen.queryByRole("button")).toBeNull();
		},
	);
});
