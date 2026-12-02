import dayjs from "dayjs";
import timezone from "dayjs/plugin/timezone";
import { type FormikTouched, useFormik } from "formik";
import { RotateCcwIcon } from "lucide-react";
import * as Yup from "yup";
import type {
	Template,
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	AllowedDaysNote,
	AutostopHoursSelect,
	DaysOfWeekToggle,
	ScheduleCard,
	ScheduleSwitch,
	StartTimeSelect,
	TemplateScheduleAlert,
	TimezoneSelect,
} from "#/modules/workspaces/WorkspaceSchedule/WorkspaceScheduleFields";
import {
	defaultSchedule,
	emptySchedule,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/schedule";
import { getFormHelpers } from "#/utils/formUtils";
import { humanDuration } from "#/utils/time";
import { type ScheduleSource, ScheduleSourceCard } from "./ScheduleSourceCard";

// Need dayjs.tz functions for timezone validation
dayjs.extend(timezone);

export type WorkspaceScheduleFormProps = {
	template: Template;
	error?: unknown;
	initialValues: WorkspaceScheduleFormValues;
	isLoading: boolean;
	onCancel: () => void;
	onSubmit: (
		values: WorkspaceScheduleFormValues,
		source: ScheduleSource,
	) => void;
	// for storybook
	initialTouched?: FormikTouched<WorkspaceScheduleFormValues>;
	defaultTTL: number;
	/** Shows the schedule source choice; omit when the owner's default is unavailable. */
	scheduleSource?: {
		accountDefault: UserDefaultWorkspaceSchedule;
		workspace: Workspace;
	};
};

export type WorkspaceScheduleFormValues = {
	autostartEnabled: boolean;
	sunday: boolean;
	monday: boolean;
	tuesday: boolean;
	wednesday: boolean;
	thursday: boolean;
	friday: boolean;
	saturday: boolean;
	startTime: string;
	timezone: string;
	autostopEnabled: boolean;
	ttl: number;
};

export const validationSchema = Yup.object({
	sunday: Yup.boolean(),
	monday: Yup.boolean().test(
		"at-least-one-day",
		"Must set at least one day of week if autostart is enabled.",
		function (value) {
			const parent = this.parent as WorkspaceScheduleFormValues;

			if (!parent.autostartEnabled) {
				return true;
			}

			// Ensure at least one day is enabled
			return [
				parent.sunday,
				value,
				parent.tuesday,
				parent.wednesday,
				parent.thursday,
				parent.friday,
				parent.saturday,
			].some((day) => day);
		},
	),
	tuesday: Yup.boolean(),
	wednesday: Yup.boolean(),
	thursday: Yup.boolean(),
	friday: Yup.boolean(),
	saturday: Yup.boolean(),

	startTime: Yup.string()
		.ensure()
		.test(
			"required-if-autostart",
			"Start time is required when autostart is enabled.",
			function (value) {
				const parent = this.parent as WorkspaceScheduleFormValues;
				if (parent.autostartEnabled) {
					return value !== "";
				}
				return true;
			},
		)
		.test("is-time-string", "Time must be in HH:mm format.", (value) => {
			if (value === "") {
				return true;
			}
			if (!/^[0-9][0-9]:[0-9][0-9]$/.test(value)) {
				return false;
			}
			const parts = value.split(":");
			const HH = Number(parts[0]);
			const mm = Number(parts[1]);
			return HH >= 0 && HH <= 23 && mm >= 0 && mm <= 59;
		}),
	timezone: Yup.string()
		.ensure()
		.test("is-timezone", "Invalid timezone.", function (value) {
			const parent = this.parent as WorkspaceScheduleFormValues;

			if (!parent.startTime) {
				return true;
			}
			// Unfortunately, there's not a good API on dayjs at this time for
			// evaluating a timezone. Attempt to parse today in the supplied timezone
			// and return as valid if the function doesn't throw.
			// Need to use dayjs.tz directly here as our utility functions don't expose validation
			try {
				dayjs.tz(dayjs(), value);
				return true;
			} catch {
				return false;
			}
		}),
	ttl: Yup.number()
		.min(0)
		.max(
			24 * 30 /* 30 days */,
			"Please enter a limit that is less than or equal to 30 days (720 hours).",
		)
		.test(
			"positive-if-autostop",
			"Time until shutdown must be greater than zero when autostop is enabled.",
			function (value) {
				const parent = this.parent as WorkspaceScheduleFormValues;
				if (parent.autostopEnabled) {
					return Boolean(value);
				}
				return true;
			},
		),
});

type FormValues = WorkspaceScheduleFormValues & { source: ScheduleSource };

export const WorkspaceScheduleForm: React.FC<WorkspaceScheduleFormProps> = ({
	error,
	initialValues,
	isLoading,
	onCancel,
	onSubmit,
	initialTouched,
	defaultTTL,
	template,
	scheduleSource,
}) => {
	const followsDefault =
		scheduleSource?.accountDefault.linked_workspace_ids.includes(
			scheduleSource.workspace.id,
		) ?? false;
	const form = useFormik<FormValues>({
		initialValues: {
			...initialValues,
			source: followsDefault ? "default" : "custom",
		},
		onSubmit: ({ source, ...values }) => onSubmit(values, source),
		// Hidden schedule fields are not validated while the default is selected.
		validationSchema: Yup.lazy((values: FormValues) =>
			values.source === "custom" ? validationSchema : Yup.object(),
		),
		initialTouched,
		enableReinitialize: true,
	});
	const formHelpers = getFormHelpers<FormValues>(form, error);
	const usesDefault = form.values.source === "default";

	const startTimeField = formHelpers("startTime");
	const timezoneField = formHelpers("timezone");
	const ttlField = formHelpers("ttl", { backendFieldName: "ttl_ms" });

	const templateName = template.display_name || template.name;
	const autostartDisabled =
		isLoading ||
		!template.allow_user_autostart ||
		!form.values.autostartEnabled;

	const autostopDisabled =
		isLoading || !template.allow_user_autostop || !form.values.autostopEnabled;

	return (
		<form onSubmit={form.handleSubmit} className="flex flex-col gap-4">
			{scheduleSource && (
				<ScheduleSourceCard
					{...scheduleSource}
					value={form.values.source}
					onValueChange={(source) => void form.setFieldValue("source", source)}
					disabled={isLoading}
				/>
			)}
			<ScheduleCard
				hidden={usesDefault}
				title="Autostart"
				description="Select the days and time on which this workspace starts automatically."
			>
				{!template.allow_user_autostart && (
					<TemplateScheduleAlert title="Autostart is set by the template">
						The {templateName} template does not allow changing autostart. Ask a
						template admin if you need a different schedule.
					</TemplateScheduleAlert>
				)}
				<ScheduleSwitch
					label="Enable autostart"
					disabled={!template.allow_user_autostart}
					checked={form.values.autostartEnabled}
					onCheckedChange={(checked) => {
						void form.setValues({
							...form.values,
							autostartEnabled: checked,
							...(checked ? defaultSchedule() : emptySchedule),
						});
					}}
				/>
				<div className="flex flex-wrap items-start gap-2">
					<StartTimeSelect
						value={form.values.startTime}
						onValueChange={(value) =>
							void form.setFieldValue("startTime", value)
						}
						disabled={autostartDisabled}
						error={startTimeField.error && startTimeField.helperText}
					/>
					<TimezoneSelect
						value={form.values.timezone}
						onValueChange={(value) =>
							void form.setFieldValue("timezone", value)
						}
						disabled={autostartDisabled}
						error={timezoneField.error && timezoneField.helperText}
					/>
				</div>
				<DaysOfWeekToggle
					value={form.values}
					onToggle={(day, pressed) => void form.setFieldValue(day, pressed)}
					disabled={autostartDisabled}
					allowedDays={template.autostart_requirement.days_of_week}
					note={
						<AllowedDaysNote
							templateName={templateName}
							allowedDays={template.autostart_requirement.days_of_week}
						/>
					}
					error={form.errors.monday}
				/>
			</ScheduleCard>

			<ScheduleCard
				hidden={usesDefault}
				title="Autostop"
				description="Stop this workspace a set number of hours after it starts. It stays on while you're connected."
			>
				{!template.allow_user_autostop && (
					<TemplateScheduleAlert title="Autostop is set by the template">
						{template.default_ttl_ms > 0
							? `The ${templateName} template stops workspaces ${humanDuration(template.default_ttl_ms)} after they start.`
							: `The ${templateName} template does not stop workspaces automatically.`}{" "}
						Ask a template admin if you need a different limit.
					</TemplateScheduleAlert>
				)}
				<ScheduleSwitch
					label="Enable autostop"
					disabled={!template.allow_user_autostop}
					checked={form.values.autostopEnabled}
					onCheckedChange={(checked) => {
						void form.setValues({
							...form.values,
							autostopEnabled: checked,
							ttl: checked ? defaultTTL : 0,
						});
					}}
				/>
				<AutostopHoursSelect
					value={form.values.ttl}
					onValueChange={(value) => void form.setFieldValue("ttl", value)}
					disabled={autostopDisabled}
					error={ttlField.error && ttlField.helperText}
				/>
			</ScheduleCard>

			<footer className="flex flex-wrap items-center gap-2 pt-2">
				<Button onClick={onCancel} variant="outline">
					Cancel
				</Button>

				<Button
					type="submit"
					disabled={
						isLoading ||
						(!template.allow_user_autostart && !template.allow_user_autostop)
					}
				>
					<Spinner loading={isLoading} />
					Save
				</Button>

				{scheduleSource?.accountDefault.set && !usesDefault && (
					<Button
						variant="subtle"
						className="ml-auto"
						disabled={isLoading}
						onClick={() => void form.setFieldValue("source", "default")}
					>
						<RotateCcwIcon />
						Reset to my default
					</Button>
				)}
			</footer>
		</form>
	);
};
