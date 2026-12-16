import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import * as stories from "./MultiSelectCombobox.stories";

const { OpenCombobox } = composeStories(stories);

describe("MultiSelectCombobox", () => {
	it("filters options by label rather than value and restores them when cleared", async () => {
		const user = userEvent.setup();
		render(<OpenCombobox />);

		const input = screen.getByPlaceholderText("Select organization");
		await user.click(input);
		expect(
			screen.getAllByRole("option").map((option) => option.textContent),
		).toEqual(["My Organization", "My Organization 2"]);

		await user.type(input, "My Organization 2");
		expect(
			screen.getAllByRole("option").map((option) => option.textContent),
		).toEqual(["My Organization 2"]);

		await user.clear(input);
		expect(
			screen.getAllByRole("option").map((option) => option.textContent),
		).toEqual(["My Organization", "My Organization 2"]);
	});
});
