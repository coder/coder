import { composeStories } from "@storybook/react-vite";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import { formatContextLimit, ModelSelector } from "./ModelSelector";
import * as stories from "./ModelSelector.stories";
import { MockModelSelectorOption } from "./modelSelectorFixtures";

const { Default, WithSelectedValue, MultipleProviders } =
	composeStories(stories);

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

	it("prefixes the trigger accessible name with triggerAriaLabel", () => {
		renderComponent(
			<WithSelectedValue triggerAriaLabel="Agent model behavior" />,
		);

		const trigger = screen.getByRole("combobox", {
			name: "Agent model behavior, GPT-4o",
		});
		expect(trigger).toHaveAttribute(
			"aria-label",
			"Agent model behavior, GPT-4o",
		);
	});

	it("selects a searched model, closes the popover, and clears search on reopen", async () => {
		const user = userEvent.setup();
		const onValueChange = vi.fn();
		renderComponent(
			<Default
				onValueChange={onValueChange}
				onReasoningEffortChange={vi.fn()}
			/>,
		);

		const trigger = screen.getByRole("combobox");
		await user.click(trigger);

		const listbox = await screen.findByRole("listbox");
		await user.type(screen.getByPlaceholderText("Search..."), "mini");
		await user.click(
			within(listbox).getByRole("option", { name: /GPT-4o Mini/ }),
		);

		expect(onValueChange).toHaveBeenCalledWith("openai/gpt-4o-mini");
		await waitFor(() => {
			expect(trigger).toHaveAttribute("aria-expanded", "false");
			expect(screen.queryByRole("listbox")).toBeNull();
		});

		await user.click(trigger);
		expect(await screen.findByPlaceholderText("Search...")).toHaveValue("");
	});

	it("filters models by provider, model ID, and context limit and resets on close", async () => {
		const user = userEvent.setup();
		const onValueChange = vi.fn();
		renderComponent(
			<MultipleProviders value="openai/gpt-4o" onValueChange={onValueChange} />,
		);

		const trigger = screen.getByRole("combobox", { name: "GPT-4o" });
		await user.click(trigger);
		let listbox = await screen.findByRole("listbox");

		const searchFor = async (query: string, expected: RegExp) => {
			const input = screen.getByPlaceholderText("Search...");
			await user.clear(input);
			await user.type(input, query);
			await waitFor(() => {
				expect(
					within(listbox).queryByRole("option", { name: /GPT-4o Mini/ }),
				).toBeNull();
			});
			within(listbox).getByRole("option", { name: expected });
		};

		await searchFor("anthropic", /Claude Sonnet 4/);
		within(listbox).getByRole("option", { name: /Claude 3.5 Haiku/ });

		await searchFor("claude-3-5-haiku-20241022", /Claude 3.5 Haiku/);
		await searchFor("1M", /Claude 3.5 Haiku/);

		await user.click(trigger);
		await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());

		await user.click(trigger);
		listbox = await screen.findByRole("listbox");
		within(listbox).getByRole("option", { name: /GPT-4o Mini/ });

		await user.click(
			within(listbox).getByRole("option", { name: /Claude 3.5 Haiku/ }),
		);
		expect(onValueChange).toHaveBeenCalledWith("anthropic/claude-haiku-3.5");
	});
});
