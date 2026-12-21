import { composeStories } from "@storybook/react-vite";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { DateTimeRangePicker } from "./DateTimeRangePicker";
import * as stories from "./DateTimeRangePicker.stories";

const {
	OpenShowsOnlyQuickPicks,
	CustomRangeExpanded,
	ClosedWithCustomRange,
	EndBeforeStartShowsError,
} = composeStories(stories);

it("does not apply a custom range longer than maxDays", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	const now = new Date(2026, 3, 16, 10, 30);
	render(
		<DateTimeRangePicker
			now={now}
			maxDays={7}
			value={{
				start: new Date(2026, 3, 15, 10, 30),
				end: now,
				preset: "last_24h",
			}}
			onChange={onChange}
		/>,
	);

	await user.click(screen.getByRole("combobox", { name: "Time range" }));
	await user.click(await screen.findByRole("radio", { name: "Custom range" }));
	await user.click(screen.getByRole("button", { name: /April 1st, 2026/ }));
	await user.click(screen.getByRole("button", { name: /April 9th, 2026/ }));
	await user.click(screen.getByRole("button", { name: "Apply" }));

	expect(onChange).not.toHaveBeenCalled();
});

it("applies a start on the minDate day only once it is past the cutoff", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	const now = new Date(2026, 3, 16, 10, 30);
	render(
		<DateTimeRangePicker
			now={now}
			minDate={new Date(2026, 3, 10, 9, 0)}
			value={{
				start: new Date(2026, 3, 15, 10, 30),
				end: now,
				preset: "last_24h",
			}}
			onChange={onChange}
		/>,
	);

	await user.click(screen.getByRole("combobox", { name: "Time range" }));
	await user.click(await screen.findByRole("radio", { name: "Custom range" }));
	await user.click(screen.getByRole("button", { name: /April 10th, 2026/ }));
	await user.click(screen.getByRole("button", { name: "Apply" }));
	expect(onChange).not.toHaveBeenCalled();

	const from = screen.getByLabelText("From");
	await user.clear(from);
	await user.type(from, "09:00:00");
	await user.click(screen.getByRole("button", { name: "Apply" }));
	expect(onChange).toHaveBeenCalledWith({
		start: new Date(2026, 3, 10, 9, 0),
		end: new Date(2026, 3, 10, 23, 59, 59),
	});
});

it("picks a quick range with the keyboard alone", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	const now = new Date(2026, 3, 16, 10, 30);
	render(
		<DateTimeRangePicker
			now={now}
			value={{
				start: new Date(2026, 3, 15, 10, 30),
				end: now,
				preset: "last_24h",
			}}
			onChange={onChange}
		/>,
	);

	await user.tab();
	const trigger = screen.getByRole("combobox", { name: "Time range" });
	await user.keyboard("{ArrowDown}");
	expect(
		await screen.findByRole("radio", { name: "Last 24 hours" }),
	).toHaveFocus();
	expect(screen.getByRole("dialog", { name: "Time range" })).toHaveAttribute(
		"id",
		trigger.getAttribute("aria-controls"),
	);
	await user.keyboard("{ArrowDown}{Enter}");
	expect(onChange).toHaveBeenCalledWith(
		expect.objectContaining({ preset: "today" }),
	);
});

it("opens with ArrowUp", async () => {
	const user = userEvent.setup();
	const now = new Date(2026, 3, 16, 10, 30);
	render(
		<DateTimeRangePicker
			now={now}
			value={{
				start: new Date(2026, 3, 15, 10, 30),
				end: now,
				preset: "last_24h",
			}}
			onChange={vi.fn()}
		/>,
	);

	await user.tab();
	await user.keyboard("{ArrowUp}");
	expect(
		await screen.findByRole("radio", { name: "Last 24 hours" }),
	).toHaveFocus();
});

const lastSeenNow = new Date(2026, 3, 16, 10, 30);
const lastSeenPresets = [
	{
		id: "all_time",
		label: "All time",
		placeholder: "All time",
		range: () => ({ start: new Date(0), end: lastSeenNow }),
	},
	{
		id: "last_7d",
		label: "Last 7 days",
		range: () => ({ start: new Date(2026, 3, 9, 10, 30), end: lastSeenNow }),
	},
];

const renderLastSeenPicker = (preset: string) =>
	render(
		<DateTimeRangePicker
			now={lastSeenNow}
			presets={lastSeenPresets}
			label="Last seen"
			showLabel
			value={{ ...lastSeenPresets[0].range(), preset }}
			onChange={vi.fn()}
		/>,
	);

it("names the labelled trigger with its placeholder value", () => {
	renderLastSeenPicker("all_time");
	expect(screen.getByRole("combobox")).toHaveAccessibleName(
		"Last seen: All time",
	);
});

it("names the labelled trigger with its picked value", () => {
	renderLastSeenPicker("last_7d");
	expect(screen.getByRole("combobox")).toHaveAccessibleName(
		"Last seen: Last 7 days",
	);
});

it("wraps arrow-key focus even after the quick picks shrink", async () => {
	const user = userEvent.setup();
	const { rerender } = render(<OpenShowsOnlyQuickPicks />);

	await user.click(screen.getByRole("combobox", { name: "Time range" }));
	const quickPicks = within(await screen.findByRole("radiogroup"));

	const firstOption = quickPicks.getByRole("radio", { name: "Last 15 min" });
	expect(firstOption).toBeChecked();
	expect(firstOption).toHaveFocus();
	await user.keyboard("{ArrowDown}");
	expect(quickPicks.getByRole("radio", { name: "Last hour" })).toHaveFocus();
	await user.keyboard("{ArrowUp}{ArrowUp}");
	const customRange = quickPicks.getByRole("radio", { name: "Custom range" });
	expect(customRange).toHaveFocus();

	await user.keyboard("{ArrowDown}");
	rerender(<OpenShowsOnlyQuickPicks maxDays={1} />);
	expect(firstOption).toHaveFocus();
	await user.keyboard("{ArrowUp}");
	expect(customRange).toHaveFocus();
	await user.keyboard("{ArrowUp}");
	expect(quickPicks.getByRole("radio", { name: "Today" })).toHaveFocus();
});

it("applies a multi-day custom range with a changed meridiem", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(<CustomRangeExpanded onChange={onChange} />);

	await user.click(screen.getByRole("combobox", { name: "Time range" }));
	await user.click(await screen.findByRole("radio", { name: "Custom range" }));
	await user.click(
		await screen.findByRole("button", { name: /April 10th, 2026/ }),
	);
	await user.click(screen.getByRole("button", { name: /April 16th, 2026/ }));

	await user.click(screen.getByRole("combobox", { name: "To AM or PM" }));
	await user.click(await screen.findByRole("option", { name: "AM" }));

	const applyButton = screen.getByRole("button", { name: "Apply" });
	expect(applyButton).toBeEnabled();
	await user.click(applyButton);
	expect(onChange).toHaveBeenCalledWith({
		start: new Date(2026, 3, 10, 0, 0, 0),
		end: new Date(2026, 3, 16, 11, 59, 59),
	});
	expect(screen.getByRole("combobox", { name: "Time range" })).toHaveAttribute(
		"aria-expanded",
		"false",
	);
});

it("applies a single day using the default full-day time span", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(<CustomRangeExpanded onChange={onChange} />);

	await user.click(screen.getByRole("combobox", { name: "Time range" }));
	await user.click(await screen.findByRole("radio", { name: "Custom range" }));
	const applyButton = screen.getByRole("button", { name: "Apply" });
	expect(applyButton).toBeDisabled();

	await user.click(screen.getByRole("button", { name: /next month/i }));
	await user.click(screen.getByRole("button", { name: /April 17th, 2026/ }));
	await user.click(applyButton);
	expect(onChange).not.toHaveBeenCalled();

	await user.click(screen.getByRole("button", { name: /April 10th, 2026/ }));
	await user.click(applyButton);

	expect(onChange).toHaveBeenCalledExactlyOnceWith({
		start: new Date(2026, 3, 10, 0, 0, 0),
		end: new Date(2026, 3, 10, 23, 59, 59),
	});
	expect(screen.getByRole("combobox", { name: "Time range" })).toHaveAttribute(
		"aria-expanded",
		"false",
	);
});

it("blocks Apply on invalid time, auto-dismisses the blur alert, and re-enables once fixed", async () => {
	vi.useFakeTimers({ shouldAdvanceTime: true });
	const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
	const onChange = vi.fn();
	render(<ClosedWithCustomRange onChange={onChange} />);

	await user.click(screen.getByRole("combobox", { name: "Time range" }));
	const fromInput = await screen.findByLabelText("From");
	await user.clear(fromInput);
	await user.type(fromInput, "99:99");

	expect(fromInput).toBeValid();
	const applyButton = screen.getByRole("button", { name: "Apply" });
	expect(applyButton).toBeDisabled();

	await user.tab();
	expect(fromInput).toHaveAccessibleDescription(
		"Enter a valid time, e.g. 09:30:00",
	);

	await act(async () => {
		vi.advanceTimersByTime(5_000);
	});
	expect(fromInput).not.toHaveAccessibleDescription();
	expect(fromInput).toBeInvalid();
	expect(applyButton).toBeDisabled();

	await user.clear(fromInput);
	await user.type(fromInput, "09:15:00");
	await user.click(applyButton);
	expect(onChange).toHaveBeenCalledWith({
		start: new Date(2026, 3, 10, 9, 15),
		end: new Date(2026, 3, 16),
	});
});

it("blocks Apply when the start time is after the end time", async () => {
	const user = userEvent.setup();
	const onChange = vi.fn();
	render(<EndBeforeStartShowsError onChange={onChange} />);

	await user.click(screen.getByRole("combobox", { name: "Time range" }));
	const fromInput = await screen.findByLabelText("From");
	await user.clear(fromInput);
	await user.type(fromInput, "11:00:00");

	const applyButton = screen.getByRole("button", { name: "Apply" });
	expect(applyButton).toBeDisabled();
	await user.click(applyButton);
	expect(onChange).not.toHaveBeenCalled();

	await user.clear(fromInput);
	await user.type(fromInput, "08:00:00");
	await user.click(applyButton);
	expect(onChange).toHaveBeenCalledWith({
		start: new Date(2026, 3, 10, 8),
		end: new Date(2026, 3, 10, 10),
	});
});

afterEach(() => {
	vi.useRealTimers();
});
