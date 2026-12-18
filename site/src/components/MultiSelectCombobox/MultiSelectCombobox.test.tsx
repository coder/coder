import { composeStories } from "@storybook/react-vite";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { MockOrganization, MockOrganization2 } from "#/testHelpers/entities";
import * as stories from "./MultiSelectCombobox.stories";

const { OpenCombobox } = composeStories(stories);

it("selects by organization label and restores other choices after clearing the search", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	const first = { label: MockOrganization.display_name, value: "1" };
	const second = { label: MockOrganization2.display_name, value: "2" };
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
