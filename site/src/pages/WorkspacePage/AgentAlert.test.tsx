import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { AgentAlert } from "./AgentAlert";

describe("AgentAlert", () => {
	it("calls onRestart when Restart is clicked", async () => {
		const onRestart = vi.fn();
		const user = userEvent.setup();

		render(
			<AgentAlert
				title="Workspace agent has disconnected"
				detail="Check the log output for errors."
				severity="warning"
				prominent={false}
				troubleshootingURL="https://coder.com/docs/troubleshoot"
				onRestart={onRestart}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Restart" }));

		expect(onRestart).toHaveBeenCalledTimes(1);
	});
});
