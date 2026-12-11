import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { MockOrganization, MockOrganization2 } from "#/testHelpers/entities";
import { MultiSelectCombobox } from "./MultiSelectCombobox";

const options = [MockOrganization, MockOrganization2].map((org) => ({
	label: org.display_name,
	value: org.id,
}));

describe("MultiSelectCombobox", () => {
	it("filters options by label rather than value and restores them when cleared", async () => {
		const user = userEvent.setup();
		render(
			<MultiSelectCombobox
				placeholder="Select organization"
				options={options}
			/>,
		);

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
