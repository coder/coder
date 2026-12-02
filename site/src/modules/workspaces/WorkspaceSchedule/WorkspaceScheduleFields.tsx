import { cn } from "cn";
import {
	ClockIcon,
	GlobeIcon,
	InfoIcon,
	LockIcon,
	type LucideIcon,
} from "lucide-react";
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
	allowedDaysPhrase,
	autostopHoursOptions,
	DAYS,
	type Day,
	formatStartTime,
	startTimeOptions,
	timezoneAbbreviation,
} from "./workspaceSchedule";

type ScheduleCardProps = {
	title: string;
	description?: string;
	/** Keeps the card's fields mounted while it is not shown. */
	hidden?: boolean;
	children: React.ReactNode;
};

/** Bordered section with a heading, used for each schedule setting. */
export const ScheduleCard: React.FC<ScheduleCardProps> = ({
	title,
	description,
	hidden,
	children,
}) => {
	const id = useId();
	return (
		<section
			hidden={hidden}
			aria-labelledby={id}
			className="flex flex-col gap-6 rounded-lg border border-solid border-border p-6"
		>
			<div className="flex flex-col gap-2">
				<h2 id={id} className="m-0 text-xl font-semibold text-content-primary">
					{title}
				</h2>
				{description && (
					<p className="m-0 text-sm text-content-secondary">{description}</p>
				)}
			</div>
			{children}
		</section>
	);
};

type ScheduleSwitchProps = {
	label: string;
	checked: boolean;
	disabled: boolean;
	onCheckedChange: (checked: boolean) => void;
};

/** Switch that turns a schedule setting on or off, with its visible label. */
export const ScheduleSwitch: React.FC<ScheduleSwitchProps> = ({
	label,
	...switchProps
}) => {
	const id = useId();
	return (
		<div className="flex items-center gap-3">
			<Switch id={id} {...switchProps} />
			<Label htmlFor={id}>{label}</Label>
		</div>
	);
};

type FieldProps<T> = {
	value: T;
	onValueChange: (value: T) => void;
	disabled: boolean;
	error?: React.ReactNode;
};

type ScheduleSelectProps = FieldProps<string> & {
	label: string;
	options: readonly string[];
	formatOption?: (option: string) => string;
	formatValue?: (value: string) => string;
	icon?: LucideIcon;
	className: string;
	suffix?: React.ReactNode;
};

const ScheduleSelect: React.FC<ScheduleSelectProps> = ({
	label,
	options,
	formatOption = (option) => option,
	formatValue = formatOption,
	icon: Icon,
	className,
	suffix,
	error,
	...selectProps
}) => {
	const id = useId();
	const errorId = `${id}-error`;
	return (
		<div className="flex max-w-full flex-col gap-2">
			<Label htmlFor={id}>{label}</Label>
			<div className="flex items-center gap-2">
				<Select {...selectProps}>
					<SelectTrigger
						id={id}
						className={cn("justify-start gap-2", className)}
						aria-invalid={Boolean(error)}
						aria-describedby={error ? errorId : undefined}
					>
						{Icon && (
							<Icon className="size-4 shrink-0 text-content-secondary" />
						)}
						<span className="flex-1 text-left">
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
				{suffix}
			</div>
			{error && (
				<span id={errorId} className="text-xs text-content-destructive">
					{error}
				</span>
			)}
		</div>
	);
};

/** Start time in 30-minute steps. Values use the "HH:mm" format. */
export const StartTimeSelect: React.FC<FieldProps<string>> = (props) => (
	<ScheduleSelect
		{...props}
		label="Start time"
		options={startTimeOptions(props.value)}
		formatOption={formatStartTime}
		icon={ClockIcon}
		className="w-42"
	/>
);

const formatTimezone = (zone: string) => {
	const abbreviation = timezoneAbbreviation(zone);
	return abbreviation ? `${zone} (${abbreviation})` : zone;
};

/** Timezone select. The trigger adds the short zone name, such as "CST". */
export const TimezoneSelect: React.FC<FieldProps<string>> = (props) => (
	<ScheduleSelect
		{...props}
		label="Timezone"
		options={timeZones}
		formatValue={formatTimezone}
		icon={GlobeIcon}
		className="w-75 max-w-full"
	/>
);

/** Hours until autostop, followed by an "hours" unit label. */
export const AutostopHoursSelect: React.FC<FieldProps<number>> = ({
	value,
	onValueChange,
	...props
}) => (
	<ScheduleSelect
		{...props}
		label="Time until shutdown"
		value={value > 0 ? String(value) : ""}
		onValueChange={(hours) => onValueChange(Number(hours))}
		options={autostopHoursOptions(value).map(String)}
		className="w-30"
		suffix={
			<span className="text-sm text-content-secondary">
				{value === 1 ? "hour" : "hours"}
			</span>
		}
	/>
);

type DaysOfWeekToggleProps = {
	value: Readonly<Record<Day, boolean>>;
	onToggle: (day: Day, pressed: boolean) => void;
	disabled: boolean;
	/** Days that can be picked. Other days render unselected and disabled. */
	allowedDays: readonly string[];
	/** Shown below the toggles, for example an `AllowedDaysNote`. */
	note?: React.ReactNode;
	error?: React.ReactNode;
};

/** One toggle button per day, Monday first. */
export const DaysOfWeekToggle: React.FC<DaysOfWeekToggleProps> = ({
	value,
	onToggle,
	disabled,
	allowedDays,
	note,
	error,
}) => {
	const errorId = useId();
	return (
		<fieldset
			className="m-0 flex flex-col gap-2 border-0 p-0"
			aria-describedby={error ? errorId : undefined}
		>
			<legend className="mb-2 p-0 text-sm font-medium">Days of week</legend>
			<div className="flex flex-wrap items-center gap-1.5">
				{DAYS.map(([day, short, long]) => {
					const unavailable = !allowedDays.includes(day);
					const pressed = value[day] && !unavailable;
					return (
						<Button
							key={day}
							size="sm"
							variant={pressed ? "default" : "outline"}
							aria-pressed={pressed}
							aria-label={long}
							disabled={disabled || unavailable}
							className={cn(
								"w-12 min-w-12 text-sm",
								unavailable && "opacity-40",
							)}
							onClick={() => onToggle(day, !pressed)}
						>
							{short}
						</Button>
					);
				})}
			</div>
			{note}
			{error && (
				<span id={errorId} className="text-xs text-content-destructive">
					{error}
				</span>
			)}
		</fieldset>
	);
};

type AllowedDaysNoteProps = {
	templateName: string;
	allowedDays: readonly string[];
};

/** Explains which days the template allows. Renders nothing when all are. */
export const AllowedDaysNote: React.FC<AllowedDaysNoteProps> = ({
	templateName,
	allowedDays,
}) => {
	if (DAYS.every(([day]) => allowedDays.includes(day))) {
		return null;
	}
	const days = allowedDaysPhrase(allowedDays);
	return (
		<p className="m-0 flex items-center gap-1.5 text-xs text-content-secondary">
			<InfoIcon className="size-3.5 shrink-0" />
			{days
				? `The ${templateName} template only allows autostart on ${days}.`
				: `The ${templateName} template does not allow autostart on any day.`}
		</p>
	);
};

type TemplateScheduleAlertProps = {
	title: string;
	children: React.ReactNode;
};

/** Explains a schedule setting that the template controls. */
export const TemplateScheduleAlert: React.FC<TemplateScheduleAlertProps> = ({
	title,
	children,
}) => (
	<div className="flex items-start gap-3 rounded-md border border-solid border-border bg-surface-secondary p-3">
		<LockIcon className="mt-0.5 size-4 shrink-0 text-highlight-sky" />
		<div className="flex flex-col gap-1">
			<p className="m-0 text-sm font-medium">{title}</p>
			<p className="m-0 text-sm text-content-secondary">{children}</p>
		</div>
	</div>
);
