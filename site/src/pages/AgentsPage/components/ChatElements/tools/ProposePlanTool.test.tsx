import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { render } from "#/testHelpers/renderHelpers";
import { ProposePlanTool } from "./ProposePlanTool";

// jsdom's stylesheet parser throws on the real FileViewer's shadow-DOM styles.
vi.mock("@pierre/diffs/react", () => ({
	File: ({ file }: { file: { contents: string } }) => (
		<pre>{file.contents}</pre>
	),
}));

afterEach(() => {
	vi.restoreAllMocks();
});

const samplePlan = [
	"# Implementation Plan",
	"",
	"## Goal",
	"Refactor the authentication module to support OAuth2 providers.",
].join("\n");

describe("ProposePlanTool", () => {
	it("loads plan content by file ID and calls onImplementPlan when Implement is clicked", async () => {
		const user = userEvent.setup();
		const getChatFileText = vi
			.spyOn(API.experimental, "getChatFileText")
			.mockResolvedValue(samplePlan);
		const onImplementPlan = vi.fn().mockResolvedValue(undefined);

		render(
			<ProposePlanTool
				fileID="plan-file-id"
				path="/home/coder/.coder/plans/PLAN.md"
				status="completed"
				isError={false}
				onImplementPlan={onImplementPlan}
			/>,
		);

		await screen.findByText("Implementation Plan");
		expect(getChatFileText).toHaveBeenCalledWith("plan-file-id");

		const implementButton = screen.getByRole("button", {
			name: "Implement plan",
		});
		expect(implementButton).toHaveTextContent("Implement");

		await user.click(implementButton);
		expect(onImplementPlan).toHaveBeenCalledTimes(1);
	});
});
