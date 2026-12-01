import { cn } from "cn";
import { ClockIcon, GlobeIcon } from "lucide-react";
import { useId, useState } from "react";
import type { Workspace } from "#/api/typesGenerated";
import type { UpdateUserWorkspaceScheduleRequest } from "#/api/userWorkspaceSchedule";
import { Alert } from "#/components/Alert/Alert";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import { Checkbox } from "#/components/Checkbox/Checkbox";
import { Label } from "#/components/Label/Label";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
import { Spinner } from "#/components/Spinner/Spinner";
import { Switch } from "#/components/Switch/Switch";
import {
	formValuesToAutostartRequest,
	formValuesToTTLRequest,
} from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/formToRequest";
import type { WorkspaceScheduleFormValues } from "#/pages/WorkspaceSettingsPage/WorkspaceSchedulePage/WorkspaceScheduleForm";
import { timeZones } from "#/utils/timeZones";
import { ExcludeWorkspacesField } from "./ExcludeWorkspacesField";
import {
	DAYS,
	formatStartTime,
	scheduleSummary,
	startTimeOptions,
	TTL_HOURS,
} from "./workspaceSchedule";

type UserWorkspaceScheduleFormProps = {
	initialValues: WorkspaceScheduleFormValues;
	workspaces: readonly Workspace[];
	isSubmitting: boolean;
	submitError: unknown;
	onSubmit: (request: UpdateUserWorkspaceScheduleRequest) => void;
};

const cardClassName = "flex flex-col gap-6 rounded-lg border border-solid p-6";

const timezoneAbbreviation = (timezone: string): string => {
	try {
		const parts = new Intl.DateTimeFormat("en-US", {
			timeZone: timezone,
			timeZoneName: "short",
		}).formatToParts(new Date());
		return parts.find((part) => part.type === "timeZoneName")?.value ?? "";
	} catch {
		return "";
	}
};

const CardHeading: React.FC<{
	id: string;
	title: string;
	description?: string;
}> = ({ id, title, description }) => (
	<div>
		<h2 id={id} className="m-0 mb-2 text-xl font-semibold">
			{title}
		</h2>
		{description && (
			<p className="m-0 text-sm leading-relaxed text-content-secondary">
				{description}
			</p>
		)}
	</div>
);

export const UserWorkspaceScheduleForm: React.FC<
	UserWorkspaceScheduleFormProps
> = ({ initialValues, workspaces, isSubmitting, submitError, onSubmit }) => {
	const [values, setValues] = useState(initialValues);
	const [applyToExisting, setApplyToExisting] = useState(false);
	const [excludedIds, setExcludedIds] = useState<string[]>([]);
	const [submitted, setSubmitted] = useState(false);
	const id = useId();

	// Fields of a switched-off section look disabled but stay usable: changing
	// a value turns its section back on.
	const setAutostart = (patch: Partial<WorkspaceScheduleFormValues>) => {
		setValues((v) => ({ ...v, ...patch, autostartEnabled: true }));
	};

	const daysError =
		values.autostartEnabled && !DAYS.some(([day]) => values[day])
			? "Select at least one day."
			: undefined;
	const allExcluded =
		applyToExisting &&
		workspaces.length > 0 &&
		workspaces.every((w) => excludedIds.includes(w.id));
	const excludeError = allExcluded
		? "All workspaces are excluded. Remove at least one, or uncheck the option above."
		: undefined;

	const isDirty =
		applyToExisting ||
		(Object.keys(initialValues) as (keyof WorkspaceScheduleFormValues)[]).some(
			(key) => initialValues[key] !== values[key],
		);

	const handleSubmit = (event: React.FormEvent) => {
		event.preventDefault();
		setSubmitted(true);
		if (daysError || excludeError) {
			return;
		}
		onSubmit({
			autostart_schedule: formValuesToAutostartRequest(values).schedule ?? "",
			ttl_ms: formValuesToTTLRequest(values).ttl_ms ?? null,
			apply_to_existing_workspaces: applyToExisting,
			excluded_workspace_ids: applyToExisting ? excludedIds : [],
		});
	};

	const handleCancel = () => {
		setValues(initialValues);
		setApplyToExisting(false);
		setExcludedIds([]);
		setSubmitted(false);
	};

	const ttlOptions = TTL_HOURS.includes(values.ttl)
		? TTL_HOURS
		: [...TTL_HOURS, values.ttl].sort((a, b) => a - b);
	const tzAbbreviation = timezoneAbbreviation(values.timezone);

	return (
		<div className="flex flex-col gap-6">
			<Alert severity="info">{scheduleSummary(initialValues)}</Alert>

			<form
				onSubmit={handleSubmit}
				noValidate
				className="flex flex-col gap-4"
				aria-label="Workspace schedule"
			>
				{Boolean(submitError) && <ErrorAlert error={submitError} />}

				<section aria-labelledby={`${id}-autostart`} className={cardClassName}>
					<CardHeading
						id={`${id}-autostart`}
						title="Autostart"
						description="Select the days and time on which your workspaces start automatically."
					/>
					<div className="flex items-center gap-3">
						<Switch
							id={`${id}-autostart-enabled`}
							checked={values.autostartEnabled}
							disabled={isSubmitting}
							onCheckedChange={(autostartEnabled) =>
								setValues((v) => ({ ...v, autostartEnabled }))
							}
						/>
						<Label htmlFor={`${id}-autostart-enabled`}>Enable autostart</Label>
					</div>
					<div
						className={cn(
							"flex flex-wrap items-start gap-x-12 gap-y-6",
							!values.autostartEnabled && "opacity-50",
						)}
					>
						<div className="flex flex-wrap items-start gap-2">
							<div className="flex w-[168px] flex-col gap-2">
								<Label htmlFor={`${id}-start-time`}>Start time</Label>
								<Select
									value={values.startTime}
									disabled={isSubmitting}
									onValueChange={(startTime) => setAutostart({ startTime })}
								>
									<SelectTrigger id={`${id}-start-time`}>
										<span className="flex items-center gap-2">
											<ClockIcon className="size-4 shrink-0" />
											<SelectValue />
										</span>
									</SelectTrigger>
									<SelectContent>
										{startTimeOptions(values.startTime).map((time) => (
											<SelectItem key={time} value={time}>
												{formatStartTime(time)}
											</SelectItem>
										))}
									</SelectContent>
								</Select>
							</div>
							<div className="flex w-[300px] flex-col gap-2">
								<Label htmlFor={`${id}-timezone`}>Timezone</Label>
								<Select
									value={values.timezone}
									disabled={isSubmitting}
									onValueChange={(timezone) => setAutostart({ timezone })}
								>
									<SelectTrigger id={`${id}-timezone`}>
										<span className="flex min-w-0 items-center gap-2">
											<GlobeIcon className="size-4 shrink-0" />
											<span className="truncate">
												{values.timezone}
												{tzAbbreviation && ` (${tzAbbreviation})`}
											</span>
										</span>
									</SelectTrigger>
									<SelectContent>
										{timeZones.map((zone) => (
											<SelectItem key={zone} value={zone}>
												{zone}
											</SelectItem>
										))}
									</SelectContent>
								</Select>
							</div>
						</div>
						<fieldset
							className="m-0 border-0 p-0"
							aria-describedby={`${id}-days-error`}
						>
							<legend className="mb-2 p-0 text-sm font-medium">
								Days of week
							</legend>
							<div className="flex min-h-10 flex-wrap items-center gap-1.5">
								{DAYS.map(([day, short, long]) => (
									<Button
										key={day}
										type="button"
										size="sm"
										variant={values[day] ? "default" : "outline"}
										aria-pressed={values[day]}
										aria-label={long}
										disabled={isSubmitting}
										className="min-w-12"
										onClick={() =>
											setValues((v) => ({
												...v,
												[day]: !v[day],
												autostartEnabled: true,
											}))
										}
									>
										{short}
									</Button>
								))}
							</div>
							{submitted && daysError && (
								<span
									role="alert"
									id={`${id}-days-error`}
									className="mt-1 block text-xs text-content-destructive"
								>
									{daysError}
								</span>
							)}
						</fieldset>
					</div>
				</section>

				<section aria-labelledby={`${id}-autostop`} className={cardClassName}>
					<CardHeading
						id={`${id}-autostop`}
						title="Autostop"
						description="Stop workspaces a set number of hours after they start. They stay on while you're connected."
					/>
					<div className="flex items-center gap-3">
						<Switch
							id={`${id}-autostop-enabled`}
							checked={values.autostopEnabled}
							disabled={isSubmitting}
							onCheckedChange={(autostopEnabled) =>
								setValues((v) => ({ ...v, autostopEnabled }))
							}
						/>
						<Label htmlFor={`${id}-autostop-enabled`}>Enable autostop</Label>
					</div>
					<div
						className={cn(
							"flex flex-col gap-2",
							!values.autostopEnabled && "opacity-50",
						)}
					>
						<Label htmlFor={`${id}-ttl`}>Time until shutdown</Label>
						<div className="flex items-center gap-2">
							<Select
								value={String(values.ttl)}
								disabled={isSubmitting}
								onValueChange={(ttl) =>
									setValues((v) => ({
										...v,
										ttl: Number(ttl),
										autostopEnabled: true,
									}))
								}
							>
								<SelectTrigger id={`${id}-ttl`} className="w-[120px]">
									<SelectValue />
								</SelectTrigger>
								<SelectContent>
									{ttlOptions.map((hours) => (
										<SelectItem key={hours} value={String(hours)}>
											{hours}
										</SelectItem>
									))}
								</SelectContent>
							</Select>
							<span className="text-sm text-content-secondary">
								{values.ttl === 1 ? "hour" : "hours"}
							</span>
						</div>
					</div>
				</section>

				<section aria-labelledby={`${id}-scope`} className={cardClassName}>
					<CardHeading id={`${id}-scope`} title="Scope" />
					<div className="flex flex-col gap-8">
						<div className="flex items-start gap-3">
							<Checkbox
								id={`${id}-apply`}
								checked={applyToExisting}
								disabled={isSubmitting}
								aria-describedby={`${id}-apply-description`}
								onCheckedChange={(checked) =>
									setApplyToExisting(checked === true)
								}
								className="m-0 mt-px"
							/>
							<div className="flex flex-col gap-1">
								<Label htmlFor={`${id}-apply`} className="leading-5">
									Also apply to my existing workspaces
								</Label>
								<span
									id={`${id}-apply-description`}
									className="text-sm text-content-secondary"
								>
									They switch to this schedule the next time they restart.
								</span>
							</div>
						</div>
						{applyToExisting && (
							<div className="flex flex-col gap-2">
								<ExcludeWorkspacesField
									workspaces={workspaces}
									excludedIds={excludedIds}
									disabled={isSubmitting}
									onChange={setExcludedIds}
								/>
								{submitted && excludeError && (
									<span
										role="alert"
										className="text-xs text-content-destructive"
									>
										{excludeError}
									</span>
								)}
							</div>
						)}
					</div>
				</section>

				<footer className="flex items-center justify-end gap-2 pt-4">
					<p role="status" className="m-0 mr-2 text-sm text-content-secondary">
						{isDirty && !isSubmitting ? "You have unsaved changes." : ""}
					</p>
					<Button
						type="button"
						variant="outline"
						disabled={isSubmitting || !isDirty}
						onClick={handleCancel}
					>
						Cancel
					</Button>
					<Button type="submit" disabled={isSubmitting || !isDirty}>
						<Spinner loading={isSubmitting} />
						Save
					</Button>
				</footer>
			</form>
		</div>
	);
};
