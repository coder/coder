import { composeStories } from "@storybook/react-vite";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { formatContextLimit, ModelSelector } from "./ModelSelector";
import * as stories from "./ModelSelector.stories";
import { MockModelSelectorOption } from "./modelSelectorFixtures";

const { WithSelectedValue, MultipleProviders } = composeStories(stories);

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

	it("selects a searched model from a labeled trigger and clears search on reopen", async () => {
		const user = userEvent.setup();
		const onValueChange = vi.fn();
		renderComponent(
			<WithSelectedValue
				triggerAriaLabel="Agent model behavior"
				onValueChange={onValueChange}
				onReasoningEffortChange={vi.fn()}
			/>,
		);

		const trigger = screen.getByRole("combobox", {
			name: "Agent model behavior, GPT-4o",
		});
		await user.click(trigger);
		await user.type(
			screen.getByRole("combobox", { name: "Search models" }),
			"o3",
		);
		await user.keyboard("{Escape}");
		await user.click(trigger);
		await user.type(
			screen.getByRole("combobox", { name: "Search models" }),
			"mini",
		);
		await user.click(screen.getByRole("option", { name: /GPT-4o Mini/ }));

		expect(onValueChange).toHaveBeenCalledWith("openai/gpt-4o-mini");
		expect(trigger).toHaveAttribute("aria-expanded", "false");

		await user.click(trigger);
		expect(screen.getByRole("combobox", { name: "Search models" })).toHaveValue(
			"",
		);
	});

	it.each([
		{ query: "anthropic", expected: "anthropic/claude-sonnet-4" },
		{
			query: "claude-3-5-haiku-20241022",
			expected: "anthropic/claude-haiku-3.5",
		},
		{ query: "1M", expected: "anthropic/claude-haiku-3.5" },
	])(
		"selects the first matching model by keyboard after searching for $query",
		async ({ query, expected }) => {
			const user = userEvent.setup();
			const onValueChange = vi.fn();
			renderComponent(
				<MultipleProviders
					value="openai/gpt-4o"
					onValueChange={onValueChange}
				/>,
			);

			await user.click(screen.getByRole("combobox", { name: "GPT-4o" }));
			await user.type(
				screen.getByRole("combobox", { name: "Search models" }),
				query,
			);
			await user.keyboard("{Home}{Enter}");
			expect(onValueChange).toHaveBeenCalledWith(expected);
		},
	);
});
