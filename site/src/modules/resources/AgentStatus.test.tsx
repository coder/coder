import { screen } from "@testing-library/react";
import { MockWorkspaceAgent } from "#/testHelpers/entities";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { AgentStatus } from "./AgentStatus";

describe("AgentStatus", () => {
	it.each([
		{ lifecycle_state: "start_error" as const },
		{ lifecycle_state: "start_timeout" as const },
	])(
		"reports Ready status for connected agents with lifecycle_state $lifecycle_state",
		({ lifecycle_state }) => {
			renderComponent(
				<AgentStatus
					agent={{
						...MockWorkspaceAgent,
						status: "connected",
						lifecycle_state,
					}}
				/>,
			);

			expect(screen.getByRole("status")).toHaveAccessibleName("Ready");
			expect(screen.queryByRole("button")).toBeNull();
		},
	);
});
