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
	DaysOfWeekToggle,
	ScheduleSection,
	ScheduleSwitch,
	StartTimeSelect,
	StopAfterSelect,
	TimezoneSelect,
} from "#/modules/workspaces/WorkspaceSchedule/WorkspaceScheduleFields";
import { DAYS } from "#/modules/workspaces/WorkspaceSchedule/workspaceSchedule";
import {
	formValuesToAutostartRequest,
	formValuesToTTLRequest,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/formToRequest";
import type { WorkspaceScheduleFormValues } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/WorkspaceScheduleForm";
import { ExcludeWorkspacesField } from "./ExcludeWorkspacesField";
import { scheduleToFormValues } from "./userWorkspaceSchedule";

type FormValues = WorkspaceScheduleFormValues & {
	// A one-time action, so neither field is seeded from the saved default.
	applyToExisting: boolean;
	excludedIds: string[];
};

type UserWorkspaceScheduleFormProps = {
	schedule: UserDefaultWorkspaceSchedule;
	workspaces: readonly Workspace[];
	/** The time whose UTC offset the timezone field shows. */
	now: Date;
	isSubmitting: boolean;
	submitError: unknown;
	onSubmit: (
		request: UpdateUserDefaultWorkspaceScheduleRequest,
		options: { onSuccess: () => void },
	) => void;
};

const hasNoDays = (values: WorkspaceScheduleFormValues) =>
	values.autostartEnabled && !DAYS.some(({ day }) => values[day]);

export const UserWorkspaceScheduleForm: React.FC<
	UserWorkspaceScheduleFormProps
> = ({ schedule, workspaces, now, isSubmitting, submitError, onSubmit }) => {
	const applyId = useId();
	const allExcluded = (values: FormValues) =>
		values.applyToExisting &&
		workspaces.length > 0 &&
		workspaces.every(({ id }) => values.excludedIds.includes(id));
	// Without enableReinitialize, a background refetch keeps the user's edits.
	const form = useFormik<FormValues>({
		initialValues: {
			...scheduleToFormValues(schedule),
			applyToExisting: false,
			excludedIds: [],
		},
		onSubmit: (values, { resetForm }) => {
			if (hasNoDays(values) || allExcluded(values)) {
				return;
			}
			onSubmit(
				{
					autostart_schedule:
						formValuesToAutostartRequest(values).schedule ?? "",
					ttl_ms: formValuesToTTLRequest(values).ttl_ms ?? undefined,
					...(values.applyToExisting && {
						apply_to_existing_workspaces: true,
						excluded_workspace_ids: values.excludedIds,
					}),
				},
				{
					onSuccess: () =>
						resetForm({
							values: { ...values, applyToExisting: false, excludedIds: [] },
						}),
				},
			);
		},
	});
	const { values } = form;

	// A switched-off section stays editable, and editing it turns it on.
	const editAutostart = (patch: Partial<WorkspaceScheduleFormValues>) =>
		void form.setValues({ ...values, ...patch, autostartEnabled: true });

	return (
		<form onSubmit={form.handleSubmit} className="flex flex-col gap-4 pt-3">
			{Boolean(submitError) && <ErrorAlert error={submitError} />}

			<ScheduleSection
				title="Auto-start"
				description="Select the days and time on which your workspaces start automatically."
			>
				<ScheduleSwitch
					label="Auto-start"
					description="Start your workspace before you begin your work."
					checked={values.autostartEnabled}
					disabled={isSubmitting}
					onCheckedChange={(checked) =>
						void form.setFieldValue("autostartEnabled", checked)
					}
				/>
				<div
					className={cn(
						"flex flex-col gap-6",
						!values.autostartEnabled && "opacity-50",
					)}
				>
					<div className="flex flex-wrap gap-6">
						<StartTimeSelect
							value={values.startTime}
							onValueChange={(startTime) => editAutostart({ startTime })}
							disabled={isSubmitting}
						/>
						<TimezoneSelect
							value={values.timezone}
							onValueChange={(timezone) => editAutostart({ timezone })}
							now={now}
							disabled={isSubmitting}
						/>
					</div>
					<DaysOfWeekToggle
						value={values}
						onToggle={(day, pressed) => editAutostart({ [day]: pressed })}
						disabled={isSubmitting}
						error={
							form.submitCount > 0 && hasNoDays(values)
								? "Select at least one day."
								: undefined
						}
					/>
				</div>
			</ScheduleSection>

			<ScheduleSection
				title="Auto-stop"
				description="Stop workspaces a set number of hours after they start. They stay on while you're connected."
			>
				<ScheduleSwitch
					label="Auto-stop"
					description="Stop your workspace when you're done to save costs."
					checked={values.autostopEnabled}
					disabled={isSubmitting}
					onCheckedChange={(checked) =>
						void form.setFieldValue("autostopEnabled", checked)
					}
				/>
				<div className={cn(!values.autostopEnabled && "opacity-50")}>
					<StopAfterSelect
						value={values.ttl}
						onValueChange={(ttl) =>
							void form.setValues({ ...values, ttl, autostopEnabled: true })
						}
						disabled={isSubmitting}
					/>
				</div>
			</ScheduleSection>

			{workspaces.length > 0 && (
				<ScheduleSection title="Scope">
					<div className="flex items-start gap-2">
						<Checkbox
							id={applyId}
							aria-describedby={`${applyId}-help`}
							disabled={isSubmitting}
							checked={values.applyToExisting}
							onCheckedChange={(checked) =>
								void form.setFieldValue("applyToExisting", checked === true)
							}
						/>
						<div className="flex flex-col">
							<Label htmlFor={applyId} className="leading-6">
								Apply to my existing workspaces
							</Label>
							<p
								id={`${applyId}-help`}
								className="m-0 text-sm text-content-secondary"
							>
								Existing workspaces switch to this schedule the next time they
								restart.
							</p>
						</div>
					</div>
					{values.applyToExisting && (
						<ExcludeWorkspacesField
							workspaces={workspaces}
							excludedIds={values.excludedIds}
							disabled={isSubmitting}
							error={
								form.submitCount > 0 && allExcluded(values)
									? "All workspaces are excluded. Remove at least one, or uncheck the option above."
									: undefined
							}
							onChange={(ids) => void form.setFieldValue("excludedIds", ids)}
						/>
					)}
				</ScheduleSection>
			)}

			<footer className="flex items-center justify-end gap-2 pt-4">
				<p role="status" className="m-0 mr-2 text-sm text-content-secondary">
					{form.dirty && !isSubmitting ? "You have unsaved changes." : ""}
				</p>
				<Button
					type="button"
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
