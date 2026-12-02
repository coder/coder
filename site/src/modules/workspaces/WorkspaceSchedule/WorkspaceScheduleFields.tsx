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
import { timeZones } from "#/utils/timeZones";
import {
	DAYS,
	type Day,
	formatStartTime,
	startTimeOptions,
	timezoneAbbreviation,
} from "./workspaceSchedule";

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
	icon: LucideIcon;
	className: string;
};

const ScheduleSelect: React.FC<ScheduleSelectProps> = ({
	label,
	options,
	formatOption = (option) => option,
	formatValue = formatOption,
	icon: Icon,
	className,
	error,
	...selectProps
}) => {
	const id = useId();
	const errorId = `${id}-error`;
	return (
		<div className="flex flex-col gap-2">
			<Label htmlFor={id}>{label}</Label>
			<Select {...selectProps}>
				<SelectTrigger
					id={id}
					className={cn("justify-start gap-2", className)}
					aria-invalid={Boolean(error)}
					aria-describedby={error ? errorId : undefined}
				>
					<Icon className="size-4 shrink-0 text-content-secondary" />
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
		className="w-75"
	/>
);

type DaysOfWeekToggleProps = {
	value: Readonly<Record<Day, boolean>>;
	onToggle: (day: Day, pressed: boolean) => void;
	disabled: boolean;
	/** Days that can be picked. Other days render unselected and disabled. */
	allowedDays: readonly string[];
	error?: React.ReactNode;
};

/** One toggle button per day, Monday first. */
export const DaysOfWeekToggle: React.FC<DaysOfWeekToggleProps> = ({
	value,
	onToggle,
	disabled,
	allowedDays,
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
			{error && (
				<span id={errorId} className="text-xs text-content-destructive">
					{error}
				</span>
			)}
		</fieldset>
	);
};
