import { cn } from "cn";
import { ClockIcon, GlobeIcon, type LucideIcon } from "lucide-react";
import { useId } from "react";
import { Button } from "#/components/Button/Button";
import { Label } from "#/components/Label/Label";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import { Switch } from "#/components/Switch/Switch";
import { timeZones } from "#/utils/timeZones";
import {
	DAYS,
	type Day,
	formatDay,
	formatHours,
	formatStartTime,
	formatTimezone,
	startTimeOptions,
	stopAfterOptions,
} from "./workspaceSchedule";

type ScheduleSectionProps = {
	title: string;
	description?: string;
	children: React.ReactNode;
};

/**
 * Titled settings section, separated from the next one by a rule.
 * @public
 */
export const ScheduleSection: React.FC<ScheduleSectionProps> = ({
	title,
	description,
	children,
}) => (
	<section className="flex flex-col gap-6 border-b p-6">
		<div className="flex flex-col gap-1">
			<h2 className="m-0 text-xl font-semibold text-content-primary">
				{title}
			</h2>
			{description && (
				<p className="m-0 text-xs font-medium text-content-secondary">
					{description}
				</p>
			)}
		</div>
		{children}
	</section>
);

type ScheduleSwitchProps = {
	label: string;
	description: string;
	checked: boolean;
	disabled?: boolean;
	onCheckedChange: (checked: boolean) => void;
};

/**
 * Switch that turns a schedule setting on or off, with a one-line hint.
 * @public
 */
export const ScheduleSwitch: React.FC<ScheduleSwitchProps> = ({
	label,
	description,
	...switchProps
}) => {
	const id = useId();
	return (
		<div className="flex flex-wrap items-center gap-2">
			<Switch id={id} aria-describedby={`${id}-description`} {...switchProps} />
			<Label htmlFor={id}>{label}</Label>
			<span id={`${id}-description`} className="text-sm text-content-secondary">
				{description}
			</span>
		</div>
	);
};

type FieldProps<T> = {
	value: T;
	onValueChange: (value: T) => void;
	disabled?: boolean;
};

type ScheduleSelectProps = FieldProps<string> & {
	label: string;
	options: readonly string[];
	formatOption?: (option: string) => string;
	formatValue?: (value: string) => string;
	icon?: LucideIcon;
	className: string;
};

const ScheduleSelect: React.FC<ScheduleSelectProps> = ({
	label,
	options,
	formatOption = (option) => option,
	formatValue = formatOption,
	icon: Icon,
	className,
	...selectProps
}) => {
	const id = useId();
	return (
		<div className="flex max-w-full flex-col gap-1">
			<Label htmlFor={id} className="leading-6">
				{label}
			</Label>
			<Select {...selectProps}>
				<SelectTrigger id={id} className={cn("justify-start gap-2", className)}>
					{Icon && <Icon className="size-4 shrink-0" />}
					{/* SelectValue drops className, so a wrapper stretches the value
					    and pushes the chevron to the trigger's right edge. */}
					<span className="min-w-0 flex-1 truncate text-left">
						<SelectValue>
							{selectProps.value && formatValue(selectProps.value)}
						</SelectValue>
					</span>
				</SelectTrigger>
				<SelectContent>
					{options.map((option) => (
						<SelectItem key={option} value={option}>
							{formatOption(option)}
						</SelectItem>
					))}
				</SelectContent>
			</Select>
		</div>
	);
};

/**
 * Start time in 30-minute steps. Values use the "HH:mm" format.
 * @public
 */
export const StartTimeSelect: React.FC<FieldProps<string>> = (props) => (
	<ScheduleSelect
		{...props}
		label="Start time"
		options={startTimeOptions(props.value)}
		formatOption={formatStartTime}
		icon={ClockIcon}
		className="w-[165px]"
	/>
);

type TimezoneSelectProps = FieldProps<string> & {
	/** The time whose UTC offset the trigger shows. */
	now: Date;
};

/**
 * Timezone select whose trigger adds the zone's UTC offset.
 * @public
 */
export const TimezoneSelect: React.FC<TimezoneSelectProps> = ({
	now,
	...props
}) => (
	<ScheduleSelect
		{...props}
		label="Timezone"
		options={timeZones}
		formatValue={(zone) => formatTimezone(zone, now)}
		icon={GlobeIcon}
		className="w-75 max-w-full"
	/>
);

/**
 * Hours after a workspace starts until it stops. Callers keep a positive
 * value even while auto-stop is off, so the trigger always shows one.
 * @public
 */
export const StopAfterSelect: React.FC<FieldProps<number>> = ({
	value,
	onValueChange,
	...props
}) => (
	<ScheduleSelect
		{...props}
		label="Stop after"
		value={String(value)}
		onValueChange={(hours) => onValueChange(Number(hours))}
		options={stopAfterOptions(value).map(String)}
		formatOption={(hours) => formatHours(Number(hours))}
		className="w-[165px]"
	/>
);

type DaysOfWeekToggleProps = {
	value: Readonly<Record<Day, boolean>>;
	onToggle: (day: Day, pressed: boolean) => void;
	disabled?: boolean;
	error?: React.ReactNode;
};

/** One toggle button per day, Monday first. */
export const DaysOfWeekToggle: React.FC<DaysOfWeekToggleProps> = ({
	value,
	onToggle,
	disabled,
	error,
}) => {
	const errorId = useId();
	return (
		<fieldset
			className="flex flex-col gap-1"
			aria-describedby={error ? errorId : undefined}
		>
			<legend className="mb-1 text-sm font-medium leading-6">
				Days of week
			</legend>
			<div className="flex flex-wrap items-center gap-1.5">
				{DAYS.map((day) => (
					<Button
						key={day}
						type="button"
						size="sm"
						variant={value[day] ? "default" : "outline"}
						aria-pressed={value[day]}
						aria-label={formatDay(day, "long")}
						disabled={disabled}
						className="w-12 min-w-12 text-sm"
						onClick={() => onToggle(day, !value[day])}
					>
						{formatDay(day, "short")}
					</Button>
				))}
			</div>
			{error && (
				<span
					id={errorId}
					role="alert"
					className="text-xs text-content-destructive"
				>
					{error}
				</span>
			)}
		</fieldset>
	);
};
