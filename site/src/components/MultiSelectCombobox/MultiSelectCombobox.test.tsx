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

it("scrolls only the whole list into view on open", async () => {
	const user = userEvent.setup();
	const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView);
	render(<OpenCombobox />);

	await user.click(screen.getByRole("combobox"));
	const list = await screen.findByRole("listbox");

	// An option's instant scroll would cancel the list's smooth scroll.
	expect(scrollIntoView.mock.contexts).toEqual([list]);
});

it("does not scroll to the first option after picking a search result", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView);
	render(<OpenCombobox onChange={onChange} />);

	await user.type(screen.getByRole("combobox"), "Organization");
	const option = await screen.findByRole("option", {
		name: MockOrganization2.display_name,
	});
	// jsdom has no layout, so place the first option above the scrolled list.
	vi.spyOn(
		screen.getByRole("option", { name: MockOrganization.display_name }),
		"getBoundingClientRect",
	).mockReturnValue(new DOMRect(0, -100, 0, 20));
	scrollIntoView.mockClear();
	await user.click(option);

	expect(onChange).toHaveBeenCalledOnce();
	expect(scrollIntoView).not.toHaveBeenCalled();
});
