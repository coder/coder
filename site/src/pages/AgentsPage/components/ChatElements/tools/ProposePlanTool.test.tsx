import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { API } from "#/api/api";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./ProposePlanTool.stories";

const { Completed } = composeStories(stories);

afterEach(() => {
	vi.restoreAllMocks();
});

describe("ProposePlanTool", () => {
	it("loads plan content by file ID and calls onImplementPlan when Implement is clicked", async () => {
		const user = userEvent.setup();
		const getChatFileText = vi
			.spyOn(API.experimental, "getChatFileText")
			.mockResolvedValue("# Implementation Plan");
		const onImplementPlan = vi.fn().mockResolvedValue(undefined);

		render(<Completed onImplementPlan={onImplementPlan} />);

		await user.click(
			await screen.findByRole("button", { name: "Implement plan" }),
		);
		expect(getChatFileText).toHaveBeenCalledExactlyOnceWith(
			"test-file-id-completed",
		);
		expect(onImplementPlan).toHaveBeenCalledTimes(1);
	});
});
