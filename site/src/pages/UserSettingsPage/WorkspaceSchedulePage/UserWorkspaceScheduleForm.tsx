import { cn } from "cn";
import { useFormik } from "formik";
import { useId } from "react";
import type {
	UpdateUserDefaultWorkspaceScheduleRequest,
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { Label } from "#/components/Label/Label";
import { Spinner } from "#/components/Spinner/Spinner";
import {
	AutostopHoursSelect,
	DaysOfWeekToggle,
	ScheduleCard,
	ScheduleSwitch,
	StartTimeSelect,
	TimezoneSelect,
} from "#/modules/workspaces/WorkspaceSchedule/WorkspaceScheduleFields";
import { DAYS } from "#/modules/workspaces/WorkspaceSchedule/workspaceSchedule";
import {
	formValuesToAutostartRequest,
	formValuesToTTLRequest,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/formToRequest";
import {
	validationSchema,
	type WorkspaceScheduleFormValues,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/WorkspaceScheduleForm";
import {
	ExcludedWorkspacesTable,
	ExcludeWorkspacesField,
} from "./ExcludeWorkspacesField";
import { scheduleToFormValues } from "./userWorkspaceSchedule";

type FormValues = WorkspaceScheduleFormValues & {
	applyToExisting: boolean;
	excludedIds: string[];
};

type UserWorkspaceScheduleFormProps = {
	schedule: UserDefaultWorkspaceSchedule;
	workspaces: readonly Workspace[];
	isSubmitting: boolean;
	submitError: unknown;
	onSubmit: (
		request: UpdateUserDefaultWorkspaceScheduleRequest,
		options: { onSuccess: () => void },
	) => void;
};

export const UserWorkspaceScheduleForm: React.FC<
	UserWorkspaceScheduleFormProps
> = ({ schedule, workspaces, isSubmitting, submitError, onSubmit }) => {
	const applyId = useId();
	const form = useFormik<FormValues>({
		initialValues: {
			...scheduleToFormValues(schedule),
			applyToExisting: false,
			excludedIds: [],
		},
		validationSchema,
		enableReinitialize: true,
		onSubmit: (values, { resetForm }) => {
			const request: UpdateUserDefaultWorkspaceScheduleRequest = {
				autostart_schedule: formValuesToAutostartRequest(values).schedule ?? "",
				ttl_ms: formValuesToTTLRequest(values).ttl_ms ?? undefined,
				...(values.applyToExisting && {
					apply_to_existing_workspaces: true,
					excluded_workspace_ids: values.excludedIds,
				}),
			};
			// Applying to existing workspaces happens once per save.
			onSubmit(request, {
				onSuccess: () =>
					resetForm({
						values: { ...values, applyToExisting: false, excludedIds: [] },
					}),
			});
		},
	});
	// A switched-off section stays editable, and editing it turns it on.
	const editAutostart = (patch: Partial<WorkspaceScheduleFormValues>) =>
		void form.setValues({ ...form.values, ...patch, autostartEnabled: true });
	const editAutostop = (ttl: number) =>
		void form.setValues({ ...form.values, ttl, autostopEnabled: true });
	const exclusions = {
		workspaces,
		excludedIds: form.values.excludedIds,
		disabled: isSubmitting,
		onChange: (ids: string[]) => void form.setFieldValue("excludedIds", ids),
	};

	return (
		<form onSubmit={form.handleSubmit} className="flex flex-col gap-4">
			{Boolean(submitError) && <ErrorAlert error={submitError} />}

			<ScheduleCard
				title="Autostart"
				description="Select the days and time on which your workspaces start automatically."
			>
				<ScheduleSwitch
					label="Enable autostart"
					disabled={isSubmitting}
					checked={form.values.autostartEnabled}
					onCheckedChange={(autostartEnabled) =>
						void form.setFieldValue("autostartEnabled", autostartEnabled)
					}
				/>
				<div
					className={cn(
						"flex flex-col gap-6",
						!form.values.autostartEnabled && "opacity-80",
					)}
				>
					<div className="flex flex-wrap items-start gap-2">
						<StartTimeSelect
							value={form.values.startTime}
							onValueChange={(startTime) => editAutostart({ startTime })}
							disabled={isSubmitting}
						/>
						<TimezoneSelect
							value={form.values.timezone}
							onValueChange={(timezone) => editAutostart({ timezone })}
							disabled={isSubmitting}
						/>
					</div>
					<DaysOfWeekToggle
						value={form.values}
						onToggle={(day, pressed) => editAutostart({ [day]: pressed })}
						disabled={isSubmitting}
						allowedDays={DAYS.map(([day]) => day)}
						error={form.errors.monday}
					/>
				</div>
			</ScheduleCard>

			<ScheduleCard
				title="Autostop"
				description="Stop workspaces a set number of hours after they start. They stay on while you're connected."
			>
				<ScheduleSwitch
					label="Enable autostop"
					disabled={isSubmitting}
					checked={form.values.autostopEnabled}
					onCheckedChange={(autostopEnabled) =>
						void form.setFieldValue("autostopEnabled", autostopEnabled)
					}
				/>
				<div className={cn(!form.values.autostopEnabled && "opacity-80")}>
					<AutostopHoursSelect
						value={form.values.ttl}
						onValueChange={editAutostop}
						disabled={isSubmitting}
					/>
				</div>
			</ScheduleCard>

			<ScheduleCard title="Scope">
				<div className="flex items-start gap-3">
					<Checkbox
						id={applyId}
						aria-describedby={`${applyId}-help`}
						className="m-0"
						disabled={isSubmitting}
						checked={form.values.applyToExisting}
						onCheckedChange={(checked) =>
							void form.setFieldValue("applyToExisting", checked === true)
						}
					/>
					<div className="flex flex-col gap-1.5">
						<Label htmlFor={applyId}>
							Apply this schedule to my existing workspaces when restarting
						</Label>
						<p
							id={`${applyId}-help`}
							className="m-0 text-sm text-content-secondary"
						>
							Leave unchecked to keep their current schedules.
						</p>
					</div>
				</div>
			</ScheduleCard>

			{form.values.applyToExisting && (
				<ScheduleCard
					title="Excluded workspaces"
					description="These workspaces always keep their current schedule."
				>
					<ExcludeWorkspacesField {...exclusions} />
					<ExcludedWorkspacesTable {...exclusions} />
				</ScheduleCard>
			)}

			<footer className="flex items-center gap-2 pt-2">
				<Button
					variant="outline"
					disabled={isSubmitting || !form.dirty}
					onClick={() => form.resetForm()}
				>
					Cancel
				</Button>
				<Button type="submit" disabled={isSubmitting || !form.dirty}>
					<Spinner loading={isSubmitting} />
					Save
				</Button>
			</footer>
		</form>
	);
};
