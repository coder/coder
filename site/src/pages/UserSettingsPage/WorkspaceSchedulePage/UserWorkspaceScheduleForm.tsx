import { cn } from "cn";
import { useId, useState } from "react";
import type {
	UpdateUserDefaultWorkspaceScheduleRequest,
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { Label } from "#/components/Label/Label";
import { useDebouncedFunction } from "#/hooks/debounce";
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

const SAVE_DELAY_MS = 1000;

type FormValues = WorkspaceScheduleFormValues & {
	applyToExistingWorkspaces: boolean;
	excludedWorkspaceIds: string[];
};

type UserWorkspaceScheduleFormProps = {
	initialSchedule: UserDefaultWorkspaceSchedule;
	/** The user's workspaces, or undefined until they load. */
	workspaces: readonly Workspace[] | undefined;
	/** The time whose UTC offset the timezone field shows. */
	now: Date;
	saveError: unknown;
	onSave: (request: UpdateUserDefaultWorkspaceScheduleRequest) => void;
};

const isMissingAutostartDays = (values: WorkspaceScheduleFormValues) =>
	values.autostartEnabled && !DAYS.some((day) => values[day]);

export const UserWorkspaceScheduleForm: React.FC<
	UserWorkspaceScheduleFormProps
> = ({ initialSchedule, workspaces, now, saveError, onSave }) => {
	const applyId = useId();
	const allExcluded = (values: FormValues) =>
		values.applyToExistingWorkspaces &&
		Boolean(workspaces?.length) &&
		workspaces?.every(({ id }) => values.excludedWorkspaceIds.includes(id));
	// Seeded once, so the refetch after a save keeps edits made since.
	const [values, setValues] = useState<FormValues>(() => ({
		...scheduleToFormValues(initialSchedule),
		applyToExistingWorkspaces:
			initialSchedule.apply_to_existing_workspaces ?? false,
		excludedWorkspaceIds: [...(initialSchedule.excluded_workspace_ids ?? [])],
	}));
	const { debounced: saveLater } = useDebouncedFunction((next: FormValues) => {
		if (isMissingAutostartDays(next) || allExcluded(next)) {
			return;
		}
		onSave({
			autostart_schedule: formValuesToAutostartRequest(next).schedule ?? "",
			ttl_ms: formValuesToTTLRequest(next).ttl_ms ?? undefined,
			...(next.applyToExistingWorkspaces && {
				apply_to_existing_workspaces: true,
			}),
			...(next.excludedWorkspaceIds.length > 0 && {
				excluded_workspace_ids: next.excludedWorkspaceIds,
			}),
		});
	}, SAVE_DELAY_MS);

	const edit = (patch: Partial<FormValues>) => {
		const next = { ...values, ...patch };
		setValues(next);
		saveLater(next);
	};
	// A switched-off section stays editable, and editing it turns it on.
	const editAutostart = (patch: Partial<WorkspaceScheduleFormValues>) =>
		edit({ ...patch, autostartEnabled: true });

	return (
		<div className="flex flex-col gap-4 pt-3">
			{Boolean(saveError) && <ErrorAlert error={saveError} />}

			<ScheduleSection
				title="Auto-start"
				description="Select the days and time on which your workspaces start automatically."
			>
				<ScheduleSwitch
					label="Auto-start"
					description="Start your workspace before you begin your work."
					checked={values.autostartEnabled}
					onCheckedChange={(autostartEnabled) => edit({ autostartEnabled })}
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
						/>
						<TimezoneSelect
							value={values.timezone}
							onValueChange={(timezone) => editAutostart({ timezone })}
							now={now}
						/>
					</div>
					<DaysOfWeekToggle
						value={values}
						onToggle={(day, pressed) => editAutostart({ [day]: pressed })}
						error={
							isMissingAutostartDays(values)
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
					onCheckedChange={(autostopEnabled) => edit({ autostopEnabled })}
				/>
				<div className={cn(!values.autostopEnabled && "opacity-50")}>
					<StopAfterSelect
						value={values.ttl}
						onValueChange={(ttl) => edit({ ttl, autostopEnabled: true })}
					/>
				</div>
			</ScheduleSection>

			{/* A saved scope option stays visible even if the list fails, so it can
			    be turned off and on again. */}
			{(initialSchedule.apply_to_existing_workspaces ||
				Boolean(workspaces?.length)) && (
				<ScheduleSection title="Scope">
					<div className="flex items-start gap-2">
						<Checkbox
							id={applyId}
							aria-describedby={`${applyId}-help`}
							checked={values.applyToExistingWorkspaces}
							onCheckedChange={(checked) =>
								edit({ applyToExistingWorkspaces: checked === true })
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
					{/* Shown before the option is on, so exclusions can be picked before
					    the first save copies the default onto every workspace. */}
					{workspaces && (
						<ExcludeWorkspacesField
							workspaces={workspaces}
							excludedWorkspaceIds={values.excludedWorkspaceIds}
							error={
								allExcluded(values)
									? "All workspaces are excluded. Remove at least one, or uncheck the option above."
									: undefined
							}
							onChange={(excludedWorkspaceIds) =>
								edit({ excludedWorkspaceIds })
							}
						/>
					)}
				</ScheduleSection>
			)}
		</div>
	);
};
