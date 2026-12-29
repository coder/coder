import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { renderComponent } from "#/testHelpers/renderHelpers";
import {
	Combobox,
	ComboboxButton,
	ComboboxContent,
	ComboboxInput,
	ComboboxItem,
	ComboboxList,
	type ComboboxOption,
	ComboboxTrigger,
} from "./Combobox";

afterEach(() => {
	vi.restoreAllMocks();
});

const statusOptions: ComboboxOption[] = [
	{ label: "Active", value: "active" },
	{ label: "Dormant", value: "dormant" },
];

type RenderComboboxOptions = {
	options?: ComboboxOption[];
	selectedOption?: ComboboxOption;
	onValueChange?: (value: string | undefined) => void;
	search?: React.ReactNode;
	searchLabel?: string;
};

const renderCombobox = ({
	options = statusOptions,
	selectedOption,
	onValueChange = vi.fn(),
	search,
	searchLabel,
}: RenderComboboxOptions = {}) =>
	renderComponent(
		<Combobox value={selectedOption?.value} onValueChange={onValueChange}>
			<ComboboxTrigger asChild>
				<ComboboxButton
					selectedOption={selectedOption}
					placeholder="All statuses"
					aria-label="Status"
				/>
			</ComboboxTrigger>
			<ComboboxContent label={searchLabel} shouldFilter={false}>
				{search}
				<ComboboxList>
					{options.map((option) => (
						<ComboboxItem key={option.value} value={option.value}>
							{option.label}
						</ComboboxItem>
					))}
				</ComboboxList>
			</ComboboxContent>
		</Combobox>,
	);

it("selects an option with the keyboard alone", async () => {
	const user = userEvent.setup();
	const onValueChange = vi.fn();
	renderCombobox({ onValueChange });

	await user.tab();
	await user.keyboard("{Enter}");
	await screen.findByRole("option", { name: "Active" });
	await user.keyboard("{ArrowDown}{Enter}");
	expect(onValueChange).toHaveBeenCalledWith("dormant");
});

it("marks the chosen option as selected", async () => {
	const user = userEvent.setup();
	renderCombobox({ selectedOption: statusOptions[1] });

	await user.click(screen.getByRole("button", { name: "Status" }));
	await screen.findByRole("option", { name: "Active" });
	expect(screen.getByRole("option", { selected: true })).toHaveAccessibleName(
		"Dormant",
	);
});

it.each([
	["without a search input", undefined],
	["with a search input", <ComboboxInput key="search" />],
])(
	"starts keyboard navigation from the chosen option %s",
	async (_, search) => {
		const user = userEvent.setup();
		const onValueChange = vi.fn();
		renderCombobox({
			options: [...statusOptions, { label: "Suspended", value: "suspended" }],
			selectedOption: statusOptions[1],
			onValueChange,
			search,
		});

		await user.tab();
		await user.keyboard("{Enter}");
		await screen.findByRole("option", { name: "Dormant" });
		await user.keyboard("{ArrowDown}{Enter}");
		expect(onValueChange).toHaveBeenCalledExactlyOnceWith("suspended");
	},
);

it("keeps a chosen value that is not listed when Enter is pressed on open", async () => {
	const user = userEvent.setup();
	const onValueChange = vi.fn();
	renderCombobox({
		selectedOption: { label: "Archived", value: "archived" },
		onValueChange,
	});

	await user.tab();
	await user.keyboard("{Enter}");
	await screen.findByRole("option", { name: "Active" });
	await user.keyboard("{Enter}");
	expect(onValueChange).not.toHaveBeenCalled();
	await user.keyboard("{ArrowDown}{Enter}");
	expect(onValueChange).toHaveBeenCalledExactlyOnceWith("active");
});

it("scrolls to the first match when a search removes the chosen option", async () => {
	const user = userEvent.setup();
	const FilteredCombobox = () => {
		const [search, setSearch] = useState("");
		return (
			<Combobox value="dormant" onValueChange={vi.fn()}>
				<ComboboxTrigger>Status</ComboboxTrigger>
				<ComboboxContent>
					<ComboboxInput value={search} onValueChange={setSearch} />
					<ComboboxList>
						{statusOptions
							.filter((option) => option.value.includes(search))
							.map((option) => (
								<ComboboxItem key={option.value} value={option.value}>
									{option.label}
								</ComboboxItem>
							))}
					</ComboboxList>
				</ComboboxContent>
			</Combobox>
		);
	};
	renderComponent(<FilteredCombobox />);

	await user.click(screen.getByRole("button", { name: "Status" }));
	const firstMatch = await screen.findByRole("option", { name: "Active" });
	// jsdom has no layout, so place the first match above the scrolled list.
	vi.spyOn(firstMatch, "getBoundingClientRect").mockReturnValue(
		new DOMRect(0, -100, 0, 20),
	);
	await user.keyboard("ive");

	expect(
		vi.mocked(HTMLElement.prototype.scrollIntoView).mock.contexts,
	).toContain(firstMatch);
});

it("focuses the labelled search input when opened", async () => {
	const user = userEvent.setup();
	const onSearchChange = vi.fn();
	renderCombobox({
		searchLabel: "Search status",
		search: (
			<ComboboxInput
				placeholder="Search status..."
				onValueChange={onSearchChange}
			/>
		),
	});

	await user.click(screen.getByRole("button", { name: "Status" }));
	expect(
		await screen.findByRole("combobox", { name: "Search status" }),
	).toHaveFocus();
	await user.keyboard("a");
	expect(onSearchChange).toHaveBeenCalledWith("a");
});

it("names the dropdown dialog after its trigger", async () => {
	const user = userEvent.setup();
	renderCombobox();

	await user.click(screen.getByRole("button", { name: "Status" }));
	expect(await screen.findByRole("dialog")).toHaveAccessibleName("Status");
});

it("names the dropdown dialog after a trigger that brings its own id", async () => {
	const user = userEvent.setup();
	renderComponent(
		<>
			<label htmlFor="account-status">Account status</label>
			<Combobox>
				<ComboboxTrigger asChild>
					<ComboboxButton id="account-status" placeholder="All statuses" />
				</ComboboxTrigger>
				<ComboboxContent>
					<ComboboxList />
				</ComboboxContent>
			</Combobox>
		</>,
	);

	await user.click(screen.getByRole("button", { name: "Account status" }));
	expect(await screen.findByRole("dialog")).toHaveAccessibleName(
		"Account status",
	);
});

const longOption = { label: "Meridian Systems Engineering", value: "meridian" };

const renderLongLabelCombobox = (scrollWidth: number) => {
	vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(
		scrollWidth,
	);
	vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(100);
	renderCombobox({ options: [longOption], selectedOption: longOption });
	return screen.getByRole("button", { name: "Status" });
};

it("describes the focused trigger with its full label when truncated", async () => {
	const user = userEvent.setup();
	const trigger = renderLongLabelCombobox(200);

	await user.tab();
	await screen.findByRole("tooltip");
	expect(trigger).toHaveAccessibleDescription(longOption.label);
});

it("adds no description to the focused trigger when the label fits", async () => {
	const user = userEvent.setup();
	const trigger = renderLongLabelCombobox(100);

	await user.tab();
	expect(trigger).toHaveAccessibleDescription("");
});
