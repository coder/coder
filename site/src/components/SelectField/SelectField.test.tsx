import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import * as stories from "./SelectField.stories";

const { Default } = composeStories(stories);

it("clears the select trigger's validation state when the error is removed", () => {
	const error = "Please choose a region.";
	const { rerender } = render(<Default error={error} />);
	const trigger = screen.getByRole("combobox", { name: "Deployment region" });
	expect(trigger).toBeInvalid();
	expect(trigger).toHaveAccessibleDescription(error);

	rerender(<Default />);

	expect(trigger).toBeValid();
	expect(trigger).not.toHaveAccessibleDescription();
});
