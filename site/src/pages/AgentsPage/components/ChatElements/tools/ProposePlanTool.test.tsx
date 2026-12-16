import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ProposePlanTool.stories";

const { Completed } = composeStories(stories);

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

		render(<Completed onImplementPlan={onImplementPlan} />);

		await screen.findByText("Implementation Plan");
		expect(getChatFileText).toHaveBeenCalledWith("test-file-id-completed");

		const implementButton = screen.getByRole("button", {
			name: "Implement plan",
		});
		expect(implementButton).toHaveTextContent("Implement");

		await user.click(implementButton);
		expect(onImplementPlan).toHaveBeenCalledTimes(1);
	});
});
