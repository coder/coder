import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createRef, useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { Autocomplete } from "./Autocomplete";

const options = [
	{ id: "apple", name: "Apple" },
	{ id: "mango", name: "Mango" },
];

describe("Autocomplete", () => {
	it("clears the selection from the keyboard and refocuses the trigger", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const triggerRef = createRef<HTMLButtonElement>();
		render(
			<Autocomplete
				value={options[1]}
				onChange={onChange}
				options={options}
				getOptionValue={(option) => option.id}
				getOptionLabel={(option) => option.name}
				triggerRef={triggerRef}
			/>,
		);

		const trigger = screen.getByRole("button", { name: "Mango" });
		expect(triggerRef.current).toBe(trigger);
		await user.tab();
		expect(trigger).toHaveFocus();
		await user.tab();
		expect(
			screen.getByRole("button", { name: "Clear selection" }),
		).toHaveFocus();
		await user.keyboard("{Enter}");

		expect(onChange).toHaveBeenCalledWith(null);
		expect(trigger).toHaveFocus();
	});

	it("names the search input with the placeholder", async () => {
		const user = userEvent.setup();
		const onInputChange = vi.fn();
		render(
			<Autocomplete
				value={null}
				onChange={vi.fn()}
				options={["Mango"]}
				getOptionValue={(option) => option}
				getOptionLabel={(option) => option}
				placeholder="Select a fruit"
				onInputChange={onInputChange}
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Select a fruit" }));
		await user.type(
			await screen.findByRole("combobox", { name: "Select a fruit" }),
			"m",
		);
		expect(onInputChange).toHaveBeenCalledWith("m");
	});

	it("names the popup the trigger opens and announces its type", async () => {
		const user = userEvent.setup();
		render(
			<Autocomplete
				value={null}
				onChange={vi.fn()}
				options={["Mango"]}
				getOptionValue={(option) => option}
				getOptionLabel={(option) => option}
				placeholder="Select a fruit"
			/>,
		);

		const trigger = screen.getByRole("button", { name: "Select a fruit" });
		await user.click(trigger);
		const popup = await screen.findByRole("dialog", { name: "Select a fruit" });

		expect(trigger).toHaveAttribute(
			"aria-haspopup",
			popup.getAttribute("role"),
		);
	});

	it("announces while options are loading", async () => {
		const user = userEvent.setup();
		render(
			<Autocomplete
				value={null}
				onChange={vi.fn()}
				options={[]}
				getOptionValue={(option: string) => option}
				getOptionLabel={(option: string) => option}
				placeholder="Search for user or group"
				loading
			/>,
		);

		const status = screen.getByRole("status");
		expect(status).toBeEmptyDOMElement();
		await user.click(
			screen.getByRole("button", { name: /^Search for user or group/ }),
		);
		expect(status).toHaveTextContent("Loading");
	});

	it("selects a different option and closes the popup", async () => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		render(
			<Autocomplete
				value={options[0]}
				onChange={onChange}
				options={options}
				getOptionValue={(option) => option.id}
				getOptionLabel={(option) => option.name}
				placeholder="Select a fruit"
			/>,
		);

		const trigger = screen.getByRole("button", { name: "Apple" });
		await user.click(trigger);
		await user.click(await screen.findByRole("option", { name: "Mango" }));

		expect(onChange).toHaveBeenCalledWith(options[1]);
		expect(trigger).toHaveAttribute("aria-expanded", "false");
	});

	it("filters options when typing in the popup search input", async () => {
		const user = userEvent.setup();
		const fruits = [
			{ id: "1", name: "Mango" },
			{ id: "2", name: "Banana" },
			{ id: "3", name: "Pineapple" },
		];
		render(
			<Autocomplete
				value={null}
				onChange={vi.fn()}
				options={fruits}
				getOptionValue={(option) => option.id}
				getOptionLabel={(option) => option.name}
				placeholder="Select a fruit"
			/>,
		);

		await user.click(screen.getByRole("button", { name: "Select a fruit" }));
		const searchInput = await screen.findByRole("combobox", {
			name: "Select a fruit",
		});
		await user.type(searchInput, "an");

		const matching = screen
			.getAllByRole("option")
			.map((option) => option.textContent);
		expect(matching.toSorted()).toEqual(["Banana", "Mango"]);
		expect(screen.queryByRole("option", { name: "Pineapple" })).toBeNull();
	});

	it("closes the inline search popup on Escape and fires onEnterEmpty when no options match", async () => {
		const user = userEvent.setup();
		const onEnterEmpty = vi.fn();
		const fruits = [
			{ id: "1", name: "Mango" },
			{ id: "2", name: "Banana" },
		];
		const InlineAutocomplete = () => {
			const [inputValue, setInputValue] = useState("");
			const [open, setOpen] = useState(false);
			const filtered = fruits.filter((fruit) =>
				fruit.name.toLowerCase().includes(inputValue.toLowerCase()),
			);
			return (
				<Autocomplete
					value={null}
					onChange={vi.fn()}
					options={filtered}
					getOptionValue={(option) => option.id}
					getOptionLabel={(option) => option.name}
					placeholder="Search fruits"
					open={open}
					onOpenChange={setOpen}
					inputValue={inputValue}
					onInputChange={setInputValue}
					onEnterEmpty={onEnterEmpty}
					inlineSearch
					clearable={false}
				/>
			);
		};
		render(<InlineAutocomplete />);

		const input = screen.getByRole("combobox");
		await user.click(input);
		expect(input).toHaveFocus();
		expect(input).toHaveAttribute("aria-expanded", "true");
		await screen.findByRole("option", { name: "Mango" });

		await user.keyboard("{Escape}");
		expect(input).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByRole("listbox")).toBeNull();

		await user.click(input);
		await user.type(input, "dragonfruit");
		expect(input).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByRole("listbox")).toBeNull();

		await user.keyboard("{Enter}");
		expect(onEnterEmpty).toHaveBeenCalledTimes(1);
	});
});

it.each([false, true])(
	"marks the chosen option as selected (inlineSearch: %s)",
	async (inlineSearch) => {
		const user = userEvent.setup();
		render(
			<Autocomplete
				value="Papaya"
				onChange={vi.fn()}
				options={["Mango", "Papaya"]}
				getOptionValue={(option) => option}
				getOptionLabel={(option) => option}
				placeholder="Select a fruit"
				inlineSearch={inlineSearch}
			/>,
		);

		if (inlineSearch) {
			await user.click(screen.getByRole("combobox"));
		} else {
			await user.click(screen.getByRole("button", { name: /Papaya/ }));
		}
		await screen.findByRole("option", { name: "Mango" });
		expect(screen.getByRole("option", { selected: true })).toHaveAccessibleName(
			"Papaya",
		);
	},
);

it("points the inline search input at the highlighted option", async () => {
	const user = userEvent.setup();
	render(
		<Autocomplete
			value={null}
			onChange={vi.fn()}
			options={["Mango", "Papaya"]}
			getOptionValue={(option) => option}
			getOptionLabel={(option) => option}
			placeholder="Select a fruit"
			inlineSearch
		/>,
	);

	const input = screen.getByRole("combobox");
	await user.click(input);
	await user.keyboard("{ArrowUp}");

	expect(input).toHaveAttribute(
		"aria-controls",
		screen.getByRole("listbox").id,
	);
	expect(input).toHaveAttribute(
		"aria-activedescendant",
		screen.getByRole("option", { name: "Papaya" }).id,
	);
});

it.each([
	["the highlighted option", "{ArrowUp}", "man", "Mango"],
	["options ahead of the match, shifting its position", "", "pe", "Pear"],
])(
	"keeps a match highlighted after typing filters out %s",
	async (_, keys, query, expected) => {
		const user = userEvent.setup();
		const onChange = vi.fn();
		const FilteredAutocomplete = () => {
			const [inputValue, setInputValue] = useState("");
			return (
				<Autocomplete
					value={null}
					onChange={onChange}
					options={["Mango", "Papaya", "Pear"].filter((option) =>
						option.toLowerCase().includes(inputValue.toLowerCase()),
					)}
					getOptionValue={(option) => option}
					getOptionLabel={(option) => option}
					inputValue={inputValue}
					onInputChange={setInputValue}
					placeholder="Select a fruit"
					inlineSearch
				/>
			);
		};
		render(<FilteredAutocomplete />);

		await user.click(screen.getByRole("combobox"));
		if (keys) {
			await user.keyboard(keys);
		}
		await user.type(screen.getByRole("combobox"), query);
		await user.keyboard("{Enter}");

		expect(onChange).toHaveBeenCalledWith(expected);
	},
);
