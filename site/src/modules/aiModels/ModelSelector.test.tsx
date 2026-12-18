import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { formatContextLimit, ModelSelector } from "./ModelSelector";
import { MockModelSelectorOption } from "./modelSelectorFixtures";

describe("formatContextLimit", () => {
	it.each([
		{ tokens: 800, expected: "800" },
		{ tokens: 999.6, expected: "1K" },
		{ tokens: 128_000, expected: "128K" },
		{ tokens: 999_999, expected: "1.0M" },
		{ tokens: 1_000_000, expected: "1M" },
		{ tokens: 1_500_000, expected: "1.5M" },
	])("formats $tokens tokens as $expected", ({ tokens, expected }) => {
		expect(formatContextLimit(tokens)).toBe(expected);
	});
});

describe("ModelSelector", () => {
	it("toggles the highlighted favorite without selecting it", async ({
		onTestFinished,
	}) => {
		const platform = vi
			.spyOn(navigator, "platform", "get")
			.mockReturnValue("MacIntel");
		onTestFinished(() => platform.mockRestore());
		const user = userEvent.setup();
		const onValueChange = vi.fn();
		const onToggle = vi.fn();
		renderComponent(
			<ModelSelector
				options={[MockModelSelectorOption]}
				value=""
				onValueChange={onValueChange}
				favorites={{ ids: new Set([MockModelSelectorOption.id]), onToggle }}
			/>,
		);

		await user.click(screen.getByRole("combobox"));
		const favorites = within(screen.getByRole("group", { name: "Favorites" }));
		await user.click(screen.getByRole("combobox", { name: "Search models" }));
		await user.keyboard("{ArrowDown}{ArrowUp}{Alt>}{Enter}{/Alt}");
		expect(onToggle).toHaveBeenCalledWith(MockModelSelectorOption.id);
		expect(onValueChange).not.toHaveBeenCalled();
		const option = favorites.getByRole("option");
		expect(option).toHaveAccessibleDescription(
			"Remove from favorites with Option+Enter",
		);
		await user.click(option);
		expect(onValueChange).toHaveBeenCalledWith(MockModelSelectorOption.id);
	});

	it("points the trigger at the popup it opens", async () => {
		const user = userEvent.setup();
		renderComponent(
			<ModelSelector
				options={[MockModelSelectorOption]}
				value=""
				onValueChange={vi.fn()}
				placeholder="Select model"
			/>,
		);

		const trigger = screen.getByRole("combobox", { name: "Select model" });
		await user.click(trigger);
		const popup = await screen.findByRole("dialog");

		expect(trigger).toHaveAttribute("aria-controls", popup.id);
		expect(trigger).toHaveAttribute(
			"aria-haspopup",
			popup.getAttribute("role"),
		);
	});

	it("marks only the chosen option as current", async () => {
		const user = userEvent.setup();
		const mockOtherModelOption = {
			...MockModelSelectorOption,
			id: "gpt-4o-mini",
			model: "gpt-4o-mini",
			displayName: "gpt-4o-mini",
		};
		renderComponent(
			<ModelSelector
				options={[MockModelSelectorOption, mockOtherModelOption]}
				value={mockOtherModelOption.id}
				onValueChange={vi.fn()}
				unsetLabel="Use default"
			/>,
		);

		await user.click(screen.getByRole("combobox", { name: "gpt-4o-mini" }));

		const chosen = await screen.findByRole("option", { name: "gpt-4o-mini" });
		expect(chosen).toHaveAttribute("aria-selected", "true");
		expect(chosen).toHaveAttribute("aria-current", "true");
		for (const name of ["gpt-4o", "Use default"]) {
			const option = screen.getByRole("option", { name });
			expect(option).toHaveAttribute("aria-selected", "false");
			expect(option).toHaveAttribute("aria-current", "false");
		}
	});

	it("marks the unset option as current when no model is chosen", async () => {
		const user = userEvent.setup();
		renderComponent(
			<ModelSelector
				options={[MockModelSelectorOption]}
				value=""
				onValueChange={vi.fn()}
				placeholder="Select model"
				unsetLabel="Use default"
			/>,
		);

		await user.click(screen.getByRole("combobox", { name: "Select model" }));

		expect(
			await screen.findByRole("option", { name: "Use default" }),
		).toHaveAttribute("aria-current", "true");
		expect(screen.getByRole("option", { name: "gpt-4o" })).toHaveAttribute(
			"aria-current",
			"false",
		);
	});
});
