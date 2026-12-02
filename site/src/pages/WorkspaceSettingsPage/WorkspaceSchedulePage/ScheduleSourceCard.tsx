import { cn } from "cn";
import { ArrowUpRightIcon } from "lucide-react";
import { useId } from "react";
import { Link as RouterLink } from "react-router";
import type {
	UserDefaultWorkspaceSchedule,
	Workspace,
} from "#/api/typesGenerated";
import { Link } from "#/components/Link/Link";
import { RadioGroup, RadioGroupItem } from "#/components/RadioGroup/RadioGroup";
import { ScheduleCard } from "#/modules/workspaces/WorkspaceSchedule/WorkspaceScheduleFields";
import {
	daysSummary,
	formatStartTime,
	timezoneAbbreviation,
} from "#/modules/workspaces/WorkspaceSchedule/workspaceSchedule";
import { scheduleToAutostart } from "./schedule";
import { ttlMsToAutostop } from "./ttl";

export type ScheduleSource = "default" | "custom";

const accountSchedulePath = "/settings/workspace-schedule";

/** Describes a schedule, such as "Mon-Fri, 9:00 AM CST · stops after 8 h". */
const scheduleLine = (
	autostartSchedule: string | undefined,
	ttlMs: number | undefined,
	withoutTTL: string,
): string => {
	const autostart = scheduleToAutostart(autostartSchedule);
	const days = daysSummary(autostart, "short");
	const time =
		`${formatStartTime(autostart.startTime)} ${timezoneAbbreviation(autostart.timezone)}`.trim();
	const starts = autostart.autostartEnabled
		? `${days.charAt(0).toUpperCase()}${days.slice(1)}, ${time}`
		: "No autostart";
	const { autostopEnabled, ttl } = ttlMsToAutostop(ttlMs);
	return `${starts} · ${autostopEnabled ? `stops after ${ttl} h` : withoutTTL}`;
};

type SourceOptionProps = {
	value: ScheduleSource;
	title: string;
	summary: React.ReactNode;
	link?: React.ReactNode;
	selected: boolean;
	disabled?: boolean;
};

const SourceOption: React.FC<SourceOptionProps> = ({
	value,
	title,
	summary,
	link,
	selected,
	disabled,
}) => {
	const id = useId();
	return (
		<label
			htmlFor={id}
			className={cn(
				"flex items-start gap-3 rounded-lg border border-solid p-4",
				selected
					? "border-surface-invert-primary bg-surface-secondary"
					: "border-border",
				disabled ? "cursor-not-allowed" : "cursor-pointer",
			)}
		>
			<RadioGroupItem
				id={id}
				value={value}
				disabled={disabled}
				aria-labelledby={`${id}-title`}
				aria-describedby={`${id}-summary`}
				className="mt-0.5"
			/>
			<span className="flex min-w-0 grow flex-wrap items-start justify-between gap-x-3 gap-y-2">
				<span className="flex flex-col gap-1">
					<span id={`${id}-title`} className="text-sm font-medium">
						{title}
					</span>
					<span id={`${id}-summary`} className="text-sm text-content-secondary">
						{summary}
					</span>
				</span>
				{link}
			</span>
		</label>
	);
};

type ScheduleSourceCardProps = {
	value: ScheduleSource;
	onValueChange: (value: ScheduleSource) => void;
	accountDefault: UserDefaultWorkspaceSchedule;
	workspace: Workspace;
	disabled: boolean;
};

/** Chooses between the owner's account default and a custom schedule. */
export const ScheduleSourceCard: React.FC<ScheduleSourceCardProps> = ({
	value,
	onValueChange,
	accountDefault,
	workspace,
	disabled,
}) => {
	return (
		<ScheduleCard
			title="Schedule source"
			description="Use your account default, or give this workspace its own schedule."
		>
			<RadioGroup
				aria-label="Schedule source"
				value={value}
				onValueChange={(source) =>
					onValueChange(source === "default" ? "default" : "custom")
				}
				disabled={disabled}
				className="flex flex-col gap-3"
			>
				<SourceOption
					value="default"
					title="Use my account default"
					selected={value === "default"}
					disabled={!accountDefault.set}
					summary={
						accountDefault.set ? (
							scheduleLine(
								accountDefault.autostart_schedule,
								accountDefault.ttl_ms,
								"stops after the template default",
							)
						) : (
							<>
								<Link asChild>
									<RouterLink to={accountSchedulePath}>
										Save a default in your account settings
									</RouterLink>
								</Link>{" "}
								to use it here.
							</>
						)
					}
					link={
						accountDefault.set && (
							<Link asChild>
								<RouterLink to={accountSchedulePath}>
									Edit your default in account settings
									<ArrowUpRightIcon />
								</RouterLink>
							</Link>
						)
					}
				/>
				<SourceOption
					value="custom"
					title="Custom for this workspace"
					selected={value === "custom"}
					summary={
						value === "custom"
							? scheduleLine(
									workspace.autostart_schedule,
									workspace.ttl_ms,
									"no autostop",
								)
							: `Set a schedule that only applies to ${workspace.name}.`
					}
				/>
			</RadioGroup>
		</ScheduleCard>
	);
};
