import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { expect, screen, userEvent, waitFor, within } from "storybook/test";
import {
	Combobox,
	ComboboxButton,
	ComboboxContent,
	ComboboxEmpty,
	ComboboxInput,
	ComboboxItem,
	ComboboxList,
	type ComboboxOption,
	ComboboxTrigger,
} from "./Combobox";

const options: ComboboxOption[] = [
	{ value: "go", label: "Go" },
	{ value: "gleam", label: "Gleam" },
	{ value: "kotlin", label: "Kotlin" },
	{ value: "rust", label: "Rust" },
];

const advancedOptions: ComboboxOption[] = [
	{ value: "go", label: "Go", startIcon: "/icon/go.svg" },
	{ value: "gleam", label: "Gleam", startIcon: "/icon/gleam.svg" },
	{
		value: "kotlin",
		label: "Kotlin",
		startIcon: "/icon/kotlin.svg",
	},
	{ value: "rust", label: "Rust", startIcon: "/icon/rust.svg" },
];

const longOptions: ComboboxOption[] = Array.from(
	{ length: 60 },
	(_, index) => ({
		value: `option-${index}`,
		label: `Option ${index}`,
	}),
);

const ComboboxWithHooks = ({
	optionsList = options,
	initialValue,
}: {
	optionsList?: ComboboxOption[];
	initialValue?: string;
}) => {
	const [value, setValue] = useState(initialValue);
	const [inputValue, setInputValue] = useState("");
	const selectedOption = optionsList.find((opt) => opt.value === value);

	return (
		<Combobox value={value} onValueChange={setValue}>
			<ComboboxTrigger asChild>
				<ComboboxButton
					selectedOption={selectedOption}
					placeholder="Select option"
				/>
			</ComboboxTrigger>
			<ComboboxContent className="w-60">
				<ComboboxInput
					placeholder="Search..."
					value={inputValue}
					onValueChange={setInputValue}
				/>
				<ComboboxList>
					{optionsList.map((option) => (
						<ComboboxItem key={option.value} value={option.value}>
							{option.label}
						</ComboboxItem>
					))}
				</ComboboxList>
				<ComboboxEmpty>No results found</ComboboxEmpty>
			</ComboboxContent>
		</Combobox>
	);
};

const ComboboxWithCustomValue = ({
	optionsList = options,
}: {
	optionsList?: ComboboxOption[];
}) => {
	const [value, setValue] = useState<string | undefined>(undefined);
	const [inputValue, setInputValue] = useState("");
	const [open, setOpen] = useState(false);

	const selectedOption = optionsList.find((opt) => opt.value === value);
	const displayLabel = selectedOption?.label ?? value;

	const handleKeyDown = (e: React.KeyboardEvent) => {
		if (
			e.key === "Enter" &&
			inputValue &&
			!optionsList.some((o) => o.value === inputValue)
		) {
			setValue(inputValue);
			setInputValue("");
			setOpen(false);
		}
	};

	return (
		<Combobox
			value={value}
			onValueChange={setValue}
			open={open}
			onOpenChange={setOpen}
		>
			<ComboboxTrigger asChild>
				<ComboboxButton
					selectedOption={
						displayLabel
							? { label: displayLabel, value: value ?? "" }
							: undefined
					}
					placeholder="Select option"
				/>
			</ComboboxTrigger>
			<ComboboxContent className="w-60">
				<ComboboxInput
					placeholder="Search or enter custom..."
					value={inputValue}
					onValueChange={setInputValue}
					onKeyDown={handleKeyDown}
				/>
				<ComboboxList>
					{optionsList.map((option) => (
						<ComboboxItem key={option.value} value={option.value}>
							{option.label}
						</ComboboxItem>
					))}
				</ComboboxList>
				<ComboboxEmpty>
					<span>No results found</span>
					{inputValue && (
						<span className="block text-content-secondary text-xs mt-1">
							Press Enter to use "{inputValue}"
						</span>
					)}
				</ComboboxEmpty>
			</ComboboxContent>
		</Combobox>
	);
};

const meta: Meta<typeof Combobox> = {
	title: "components/Combobox",
	component: Combobox,
};

export default meta;
type Story = StoryObj<typeof Combobox>;

export const Default: Story = {
	render: () => <ComboboxWithHooks />,
};

export const WithAdvancedOptions: Story = {
	render: () => <ComboboxWithHooks optionsList={advancedOptions} />,
};

export const OpenCombobox: Story = {
	render: () => <ComboboxWithHooks />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button"));

		await screen.findByRole("dialog");
	},
};

export const SelectOption: Story = {
	render: () => <ComboboxWithHooks />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button"));
		await userEvent.click(screen.getByText("Go"));

		await waitFor(() =>
			expect(canvas.getByRole("button")).toHaveTextContent("Go"),
		);
	},
};

export const SearchAndFilter: Story = {
	render: () => <ComboboxWithHooks />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button"));
		await userEvent.type(await screen.findByRole("combobox"), "r");
		await screen.findByRole("option", { name: "Rust" });
	},
};

export const WithCustomValue: Story = {
	render: () => <ComboboxWithCustomValue />,
};

export const EnterCustomValue: Story = {
	render: () => <ComboboxWithCustomValue />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button"));
		await userEvent.type(screen.getByRole("combobox"), "Custom Value{enter}");

		await waitFor(() =>
			expect(canvas.getByRole("button")).toHaveTextContent("Custom Value"),
		);
	},
};

export const NoResults: Story = {
	render: () => <ComboboxWithCustomValue />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);
		await userEvent.click(canvas.getByRole("button"));
		await userEvent.type(screen.getByRole("combobox"), "xyz");
	},
};

export const ClearSelectedOption: Story = {
	render: () => <ComboboxWithHooks />,
	play: async ({ canvasElement }) => {
		const canvas = within(canvasElement);

		// First select an option
		await userEvent.click(canvas.getByRole("button"));
		await userEvent.click(screen.getByRole("option", { name: /Go/ }));

		await waitFor(() =>
			expect(canvas.getByRole("button")).toHaveTextContent("Go"),
		);

		// Then clear it by selecting it again (toggle behavior)
		await userEvent.click(canvas.getByRole("button"));
		await userEvent.click(screen.getByRole("option", { name: /Go/ }));

		await waitFor(() =>
			expect(canvas.getByRole("button")).toHaveTextContent("Select option"),
		);
	},
};

const longOption: ComboboxOption = {
	label: "Meridian Systems Engineering",
	value: "meridian",
};

export const TruncatedTriggerFocused: Story = {
	render: () => (
		<div className="flex w-40">
			<Combobox value={longOption.value}>
				<ComboboxTrigger asChild>
					<ComboboxButton
						selectedOption={longOption}
						placeholder="Select option"
						width={150}
					/>
				</ComboboxTrigger>
			</Combobox>
		</div>
	),
	play: async () => {
		await userEvent.tab();
		await expect(await screen.findByRole("tooltip")).toHaveTextContent(
			longOption.label,
		);
	},
};

export const OpensOnChosenOption: Story = {
	render: () => (
		<ComboboxWithHooks optionsList={longOptions} initialValue="option-40" />
	),
	play: async ({ canvas }) => {
		await userEvent.click(canvas.getByRole("button", { name: "Option 40" }));
		await screen.findByRole("combobox");
	},
};

export const SearchFromChosenOption: Story = {
	...OpensOnChosenOption,
	play: async (context) => {
		await OpensOnChosenOption.play?.(context);
		await userEvent.keyboard("option-5");
	},
};
