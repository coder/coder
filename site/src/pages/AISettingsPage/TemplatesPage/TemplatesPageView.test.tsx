import { composeStories } from "@storybook/react-vite";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { render } from "#/testHelpers/renderHelpers";
import * as stories from "./TemplatesPageView.stories";

const { LoadError } = composeStories(stories);

describe("TemplatesPageView", () => {
	it("calls onRetry when the initial template load fails", async () => {
		const user = userEvent.setup();
		const onRetry = vi.fn();

		render(<LoadError onRetry={onRetry} />);

		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect(onRetry).toHaveBeenCalledOnce();
	});
});
