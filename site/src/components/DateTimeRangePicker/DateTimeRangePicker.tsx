/**
 * A date-and-time range picker with quick picks. The calendar and time fields stay
 * hidden until "Custom range" is chosen.
 */

import { cn } from "cn";
import dayjs from "dayjs";
import { CalendarIcon, CheckIcon } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import type { DateRange as DayPickerDateRange } from "react-day-picker";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Button, type ButtonProps } from "#/components/Button/Button";
import { Calendar } from "#/components/Calendar/Calendar";
import { Input } from "#/components/Input/Input";
import { Label } from "#/components/Label/Label";
import {
	Popover,
	PopoverContent,
	PopoverTrigger,
} from "#/components/Popover/Popover";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import {
	combineDateTime,
	type DateTimeRangeValue,
	DEFAULT_QUICK_PRESETS,
	formatCustomLabel,
	type Meridiem,
	parseClockTime,
	type QuickPreset,
	toClockFields,
} from "./dateTimeRange";

type DateTimeRangePickerProps = {
	value: DateTimeRangeValue;
	onChange: (value: DateTimeRangeValue) => void;
	now?: Date;
	presets?: QuickPreset[];
	size?: ButtonProps["size"];
	/** Accessible name of the picker. Defaults to "Time range". */
	label?: string;
	/**
	 * Shows `label` in the trigger: just the label while a placeholder preset is
	 * active, `label: value` otherwise. The accessible name always has the value.
	 */
	showLabel?: boolean;
	/** Which trigger edge the menu lines up with. Defaults to `end`. */
	align?: "start" | "end";
	/**
	 * Earliest allowed start. Earlier days cannot be picked, an earlier start
	 * time cannot be applied, and presets that would start before it are
	 * hidden.
	 */
	minDate?: Date;
	/**
	 * Longest range that can be applied, in days. Presets that would exceed
	 * it are hidden.
	 */
	maxDays?: number;
};

const INVALID_TIME_MESSAGE = "Enter a valid time, e.g. 09:30:00";
const RANGE_ORDER_MESSAGE = "End must be after start";
const rangeLengthMessage = (maxDays: number) =>
	`Range must not exceed ${maxDays} days`;
const rangeStartMessage = (minDate: Date) =>
	`Start must be on or after ${dayjs(minDate).format("MMM D, YYYY h:mm A")}`;

// maxDays bounds the exact duration, since that is what APIs enforce, rather
// than a count of calendar days.
const exceedsMaxDays = (start: Date, end: Date, maxDays: number): boolean =>
	dayjs(end).diff(start, "hour", true) > maxDays * 24;

const validateRange = (
	start: Date | null,
	end: Date | null,
	minDate: Date | undefined,
	maxDays: number | undefined,
): string | null => {
	if (!start || !end) {
		return null;
	}
	if (end.getTime() <= start.getTime()) {
		return RANGE_ORDER_MESSAGE;
	}
	if (minDate !== undefined && start < minDate) {
		return rangeStartMessage(minDate);
	}
	if (maxDays !== undefined && exceedsMaxDays(start, end, maxDays)) {
		return rangeLengthMessage(maxDays);
	}
	return null;
};
// How long the floating error stays visible before fading, mirroring
// toast behavior. The invalid field styling and disabled Apply remain
// until the input is corrected.
const ERROR_DISMISS_TIMEOUT_MS = 5_000;

type TimeFieldsState = {
	from: string;
	fromMeridiem: Meridiem;
	fromTouched: boolean;
	to: string;
	toMeridiem: Meridiem;
	toTouched: boolean;
};

// From defaults to the start of the day and To to the end, so any
// day-only selection spans the full final day.
const defaultTimeFields = (): TimeFieldsState => ({
	from: "12:00:00",
	fromMeridiem: "AM",
	fromTouched: false,
	to: "11:59:59",
	toMeridiem: "PM",
	toTouched: false,
});

export const DateTimeRangePicker: React.FC<DateTimeRangePickerProps> = ({
	value,
	onChange,
	now,
	presets,
	size = "sm",
	label = "Time range",
	showLabel = false,
	align = "end",
	minDate,
	maxDays,
}) => {
	const currentTime = now ?? new Date();
	const quickPresets = (presets ?? DEFAULT_QUICK_PRESETS).filter((preset) => {
		const { start, end } = preset.range(currentTime);
		return (
			(minDate === undefined || start >= minDate) &&
			(maxDays === undefined || !exceedsMaxDays(start, end, maxDays))
		);
	});
	// The cutoff's own day stays selectable so times after the cutoff can be
	// picked; validateRange rejects a start before the cutoff itself.
	const firstSelectableDay =
		minDate === undefined ? undefined : dayjs(minDate).startOf("day").toDate();
	const [open, setOpen] = useState(false);
	const [customExpanded, setCustomExpanded] = useState(false);
	const [selection, setSelection] = useState<DayPickerDateRange | undefined>();
	const [timeFields, setTimeFields] =
		useState<TimeFieldsState>(defaultTimeFields);
	const quickPickRefs = useRef<(HTMLButtonElement | null)[]>([]);
	const fromTimeId = useId();
	const toTimeId = useId();
	const errorId = useId();
	const contentId = useId();

	const handleOpenChange = (next: boolean) => {
		if (next) {
			// Rebuild the draft from the committed value each time the
			// dropdown opens so a previously abandoned draft never leaks in.
			if (value.preset === undefined) {
				setCustomExpanded(true);
				setSelection({ from: value.start, to: value.end });
				const from = toClockFields(value.start);
				const to = toClockFields(value.end);
				setTimeFields({
					from: from.time,
					fromMeridiem: from.meridiem,
					fromTouched: false,
					to: to.time,
					toMeridiem: to.meridiem,
					toTouched: false,
				});
			} else {
				setCustomExpanded(false);
				setSelection(undefined);
				setTimeFields(defaultTimeFields());
			}
		}
		setOpen(next);
	};

	const handlePreset = (preset: QuickPreset) => {
		const { start, end } = preset.range(currentTime);
		onChange({ start, end, preset: preset.id });
		setOpen(false);
	};

	const handleTriggerKeyDown = (event: React.KeyboardEvent) => {
		if (!open && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
			event.preventDefault();
			handleOpenChange(true);
		}
	};

	// Roving focus for the quick-pick radiogroup.
	const handleQuickPickKeyDown = (
		event: React.KeyboardEvent<HTMLDivElement>,
	) => {
		const isNext = event.key === "ArrowDown" || event.key === "ArrowRight";
		const isPrevious = event.key === "ArrowUp" || event.key === "ArrowLeft";
		if (!isNext && !isPrevious) {
			return;
		}
		const radios = quickPickRefs.current;
		const current =
			event.target instanceof HTMLButtonElement
				? radios.indexOf(event.target)
				: -1;
		if (current === -1) {
			return;
		}
		// Removed presets leave trailing nulls in the ref array.
		const count = quickPresets.length + 1;
		const offset = isNext ? 1 : count - 1;
		radios[(current + offset) % count]?.focus();
		event.preventDefault();
	};

	const parsedFrom = parseClockTime(timeFields.from);
	const parsedTo = parseClockTime(timeFields.to);
	const fromTimeError =
		timeFields.fromTouched && parsedFrom === null ? INVALID_TIME_MESSAGE : null;
	const toTimeError =
		timeFields.toTouched && parsedTo === null ? INVALID_TIME_MESSAGE : null;

	const draftStart =
		selection?.from && parsedFrom
			? combineDateTime(selection.from, parsedFrom, timeFields.fromMeridiem)
			: null;
	const draftEnd =
		selection?.from && parsedTo
			? combineDateTime(
					selection.to ?? selection.from,
					parsedTo,
					timeFields.toMeridiem,
				)
			: null;
	const rangeError = validateRange(draftStart, draftEnd, minDate, maxDays);
	const canApply =
		draftStart !== null && draftEnd !== null && rangeError === null;

	const errorMessage = fromTimeError ?? toTimeError ?? rangeError;

	// Toast-style dismissal: each message hides after a timeout but is
	// remembered so it does not reappear until the error actually changes.
	const [dismissedMessage, setDismissedMessage] = useState<string | null>(null);
	useEffect(() => {
		if (errorMessage === null) {
			setDismissedMessage(null);
			return;
		}
		const timer = setTimeout(
			() => setDismissedMessage(errorMessage),
			ERROR_DISMISS_TIMEOUT_MS,
		);
		return () => clearTimeout(timer);
	}, [errorMessage]);
	const visibleError =
		errorMessage !== null && errorMessage !== dismissedMessage
			? errorMessage
			: null;

	const apply = () => {
		if (draftStart && draftEnd) {
			onChange({ start: draftStart, end: draftEnd });
			setOpen(false);
		}
	};

	const activePreset =
		value.preset === undefined
			? undefined
			: quickPresets.find((preset) => preset.id === value.preset);
	const isPlaceholder = activePreset?.placeholder !== undefined;
	const triggerLabel =
		activePreset?.placeholder ??
		activePreset?.label ??
		formatCustomLabel(value.start, value.end);
	const labelledValue = `${label}: ${triggerLabel}`;
	let triggerText = triggerLabel;
	if (showLabel) {
		triggerText = isPlaceholder ? label : labelledValue;
	}

	const selectedQuickPickIndex = customExpanded
		? quickPresets.length
		: Math.max(
				0,
				quickPresets.findIndex((preset) => preset.id === activePreset?.id),
			);

	return (
		<Popover open={open} onOpenChange={handleOpenChange}>
			<PopoverTrigger asChild>
				<Button
					variant="outline"
					size={size}
					className="group gap-2 pr-1.5"
					// Without showLabel, the visible text is the combobox value, not its name.
					role="combobox"
					aria-label={showLabel ? labelledValue : label}
					aria-expanded={open}
					aria-controls={open ? contentId : undefined}
					onKeyDown={handleTriggerKeyDown}
				>
					<span
						className={cn(
							"size-icon-sm shrink-0",
							isPlaceholder && "text-content-secondary",
						)}
					>
						<CalendarIcon strokeWidth={1.75} className="size-full p-0" />
					</span>
					<span className={cn(isPlaceholder && "text-content-secondary")}>
						{triggerText}
					</span>
					<ChevronDownIcon
						className={cn(
							"size-icon-sm",
							isPlaceholder && "text-content-secondary",
						)}
					/>
				</Button>
			</PopoverTrigger>
			<PopoverContent
				className="w-auto p-0 overflow-x-hidden overflow-y-auto"
				align={align}
				id={contentId}
				aria-label={label}
			>
				<div className="flex">
					{/* Quick picks. This list is the entire dropdown until the
					    user expands the custom range panel. */}
					{/* oxlint-disable-next-line jsx-a11y/interactive-supports-focus -- tabIndex must be omitted here; focus order should jump directly from the popover trigger to the role="radio" children, matching the behavior of a <select> element */}
					<div
						role="radiogroup"
						aria-label="Quick ranges"
						onKeyDown={handleQuickPickKeyDown}
						className={cn(
							"flex flex-col gap-0.5 p-2 text-sm",
							customExpanded && "border-r",
						)}
					>
						{quickPresets.map((preset, index) => (
							<QuickPickButton
								key={preset.id}
								ref={(button) => {
									quickPickRefs.current[index] = button;
								}}
								label={preset.label}
								selected={!customExpanded && preset.id === activePreset?.id}
								tabIndex={index === selectedQuickPickIndex ? 0 : -1}
								onClick={() => handlePreset(preset)}
							/>
						))}
						<QuickPickButton
							ref={(button) => {
								quickPickRefs.current[quickPresets.length] = button;
							}}
							label="Custom range"
							selected={customExpanded}
							tabIndex={selectedQuickPickIndex === quickPresets.length ? 0 : -1}
							onClick={() => setCustomExpanded(true)}
						/>
					</div>

					{customExpanded && (
						<div className="flex flex-col">
							<div className="relative">
								<Calendar
									mode="range"
									selected={selection}
									onSelect={setSelection}
									defaultMonth={
										value.preset === undefined ? value.start : currentTime
									}
									disabled={
										firstSelectableDay === undefined
											? { after: currentTime }
											: [{ before: firstSelectableDay }, { after: currentTime }]
									}
									endMonth={currentTime}
									today={currentTime}
								/>
								{visibleError !== null && (
									<div
										id={errorId}
										role="alert"
										className="pointer-events-none absolute inset-x-3 bottom-3 rounded-md border border-border-destructive bg-surface-primary px-3 py-2 text-sm text-content-destructive shadow-md"
									>
										{visibleError}
									</div>
								)}
							</div>

							{/* From/To time fields */}
							<div className="flex flex-col gap-2 border-t px-3 py-3">
								<TimeRow
									id={fromTimeId}
									label="From"
									time={timeFields.from}
									meridiem={timeFields.fromMeridiem}
									invalid={fromTimeError !== null}
									describedBy={
										fromTimeError !== null && visibleError === fromTimeError
											? errorId
											: undefined
									}
									onTimeChange={(time) =>
										setTimeFields((fields) => ({ ...fields, from: time }))
									}
									onBlur={() =>
										setTimeFields((fields) => ({
											...fields,
											fromTouched: true,
										}))
									}
									onMeridiemChange={(meridiem) =>
										setTimeFields((fields) => ({
											...fields,
											fromMeridiem: meridiem,
										}))
									}
								/>
								<TimeRow
									id={toTimeId}
									label="To"
									time={timeFields.to}
									meridiem={timeFields.toMeridiem}
									invalid={toTimeError !== null}
									describedBy={
										toTimeError !== null && visibleError === toTimeError
											? errorId
											: undefined
									}
									onTimeChange={(time) =>
										setTimeFields((fields) => ({ ...fields, to: time }))
									}
									onBlur={() =>
										setTimeFields((fields) => ({ ...fields, toTouched: true }))
									}
									onMeridiemChange={(meridiem) =>
										setTimeFields((fields) => ({
											...fields,
											toMeridiem: meridiem,
										}))
									}
								/>
							</div>

							{/* Apply footer */}
							<div className="flex items-center justify-end gap-2 border-t px-3 py-2">
								<Button
									variant="subtle"
									size="sm"
									onClick={() => setOpen(false)}
								>
									Cancel
								</Button>
								<Button size="sm" onClick={apply} disabled={!canApply}>
									Apply
								</Button>
							</div>
						</div>
					)}
				</div>
			</PopoverContent>
		</Popover>
	);
};

type QuickPickButtonProps = {
	ref: React.Ref<HTMLButtonElement>;
	label: string;
	selected: boolean;
	tabIndex: number;
	onClick: () => void;
};

const QuickPickButton: React.FC<QuickPickButtonProps> = ({
	ref,
	label,
	selected,
	tabIndex,
	onClick,
}) => (
	<button
		ref={ref}
		type="button"
		role="radio"
		aria-checked={selected}
		tabIndex={tabIndex}
		onClick={onClick}
		className={cn(
			"flex cursor-pointer items-center justify-between gap-6 rounded-md border-none outline-hidden",
			"bg-transparent px-3 py-1.5 text-left text-sm whitespace-nowrap transition-colors",
			"text-content-secondary hover:bg-surface-secondary hover:text-content-primary",
			"focus-visible:ring-2 focus-visible:ring-content-link",
			selected && "bg-surface-secondary text-content-primary",
		)}
	>
		{label}
		<CheckIcon aria-hidden className={cn("size-4", !selected && "invisible")} />
	</button>
);

type TimeRowProps = {
	id: string;
	label: string;
	time: string;
	meridiem: Meridiem;
	invalid: boolean;
	describedBy: string | undefined;
	onTimeChange: (time: string) => void;
	onBlur: () => void;
	onMeridiemChange: (meridiem: Meridiem) => void;
};

const TimeRow: React.FC<TimeRowProps> = ({
	id,
	label,
	time,
	meridiem,
	invalid,
	describedBy,
	onTimeChange,
	onBlur,
	onMeridiemChange,
}) => (
	<div className="flex items-center gap-2">
		<Label
			htmlFor={id}
			className="w-10 shrink-0 text-sm text-content-secondary"
		>
			{label}
		</Label>
		<Input
			id={id}
			value={time}
			placeholder="12:00:00"
			aria-invalid={invalid}
			aria-describedby={describedBy}
			className={cn(
				"h-8 w-28 tabular-nums",
				invalid && "border-border-destructive",
			)}
			onChange={(event) => onTimeChange(event.target.value)}
			onBlur={onBlur}
		/>
		<Select
			value={meridiem}
			onValueChange={(next) => {
				if (next === "AM" || next === "PM") {
					onMeridiemChange(next);
				}
			}}
		>
			<SelectTrigger aria-label={`${label} AM or PM`} className="h-8 w-18">
				<SelectValue />
			</SelectTrigger>
			<SelectContent>
				<SelectItem value="AM">AM</SelectItem>
				<SelectItem value="PM">PM</SelectItem>
			</SelectContent>
		</Select>
	</div>
);
