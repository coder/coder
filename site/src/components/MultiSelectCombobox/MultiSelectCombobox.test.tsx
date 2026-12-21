import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { MockOrganization, MockOrganization2 } from "#/testHelpers/entities";
import * as stories from "./MultiSelectCombobox.stories";

const { Default, OpenCombobox } = composeStories(stories);

const first = { label: MockOrganization.display_name, value: "1" };
const second = { label: MockOrganization2.display_name, value: "2" };

it("selects by organization label and restores other choices after clearing the search", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(<OpenCombobox options={[first, second]} onChange={onChange} />);

	const input = screen.getByRole("combobox");
	await user.type(input, MockOrganization2.display_name);
	await user.keyboard("{Enter}");
	expect(onChange).toHaveBeenCalledWith([second]);

	await user.type(input, "missing");
	await user.clear(input);
	await user.click(
		await screen.findByRole("option", { name: MockOrganization.display_name }),
	);
	expect(onChange).toHaveBeenLastCalledWith([second, first]);
});

it.each(["{Backspace}", "{Delete}"])(
	"keeps every chip when %s is pressed on a focused remove button",
	async (key) => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(
			<Default
				options={[first, second]}
				defaultOptions={[first, second]}
				onChange={onChange}
			/>,
		);

		screen.getByRole("button", { name: `Remove ${first.label}` }).focus();
		await user.keyboard(key);

		expect(onChange).not.toHaveBeenCalled();
	},
);

it.each([
	[`Remove ${first.label}`, [second]],
	["Clear all", []],
])("moves focus to the input after Enter on %s", async (name, expected) => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(
		<Default
			options={[first, second]}
			defaultOptions={[first, second]}
			onChange={onChange}
		/>,
	);

	screen.getByRole("button", { name }).focus();
	await user.keyboard("{Enter}");

	expect(onChange).toHaveBeenLastCalledWith(expected);
	expect(screen.getByRole("combobox")).toHaveFocus();
});
