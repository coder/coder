import dayjs, { type Dayjs } from "dayjs";
import timezone from "dayjs/plugin/timezone";
import utc from "dayjs/plugin/utc";
import {
	CalendarClockIcon,
	CircleCheckIcon,
	CircleMinusIcon,
	CircleXIcon,
	ZapIcon,
} from "lucide-react";
import type { ChatAutomation, Organization } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { TableCell, TableRow } from "#/components/Table/Table";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { autostartDisplay } from "#/utils/schedule";
import { LinkWithSearch } from "../components/LinkWithSearch";
import { onRemovalWhileFocused } from "../utils/focus";
import { buildAgentAutomationEditPath } from "../utils/navigation";

dayjs.extend(utc);
dayjs.extend(timezone);

const ownerInitials = (name: string) =>
	name
		.trim()
		.split(/\s+/, 2)
		.map((word) => Array.from(word)[0])
		.join("");

const automationTimeZone = (automation: ChatAutomation) =>
	automation.kind === "mcp_event"
		? dayjs.tz.guess()
		: automation.schedule_time_zone || "UTC";

const scheduleLabel = (automation: ChatAutomation) => {
	if (automation.kind === "mcp_event") {
		return "MCP event";
	}
	if (!automation.schedule_cron) {
		return "Schedule unavailable";
	}

	const schedule = autostartDisplay(automation.schedule_cron).trim();
	return `${schedule} ${automationTimeZone(automation)}`;
};

const runOutcomes = {
	accepted: {
		icon: <CircleCheckIcon className="size-3.5 text-content-success" />,
		label: "Accepted",
	},
	refused: {
		icon: <CircleXIcon className="size-3.5 text-content-destructive" />,
		label: "Failed",
	},
	skipped: {
		icon: <CircleMinusIcon className="size-3.5 text-content-warning" />,
		label: "Skipped",
	},
};

type AutomationItemProps = {
	automation: ChatAutomation;
	organization: Organization | undefined;
	now: number;
	isMobile: boolean;
	showOrganization: boolean;
	actions: React.ReactNode;
	onFocusLost: () => void;
};

/** Shares the schedule, prompt preview, and run details across both list layouts. */
export const AutomationItem: React.FC<AutomationItemProps> = ({
	automation,
	organization,
	now,
	isMobile,
	showOrganization,
	actions,
	onFocusLost,
}) => {
	const ownerName =
		automation.owner.name || automation.owner.username || "Unknown";
	const organizationName =
		organization?.display_name || organization?.name || "Unknown";
	const lastRun = automation.last_run;
	const timeProps = { timeZone: automationTimeZone(automation), now };
	const schedule = scheduleLabel(automation);
	const detail = <ScheduleDetail automation={automation} {...timeProps} />;
	const runTime = (
		<AutomationTime
			{...timeProps}
			at={lastRun?.at ?? automation.created_at}
			kind={lastRun ? "last" : "created"}
		/>
	);
	const avatar = (
		<Avatar
			size={isMobile ? "sm" : "md"}
			className="max-sm:size-5"
			src={automation.owner.avatar_url}
			fallback={ownerInitials(ownerName)}
			aria-hidden
		/>
	);
	const prompt = (
		<Tooltip interactive>
			<TooltipTrigger className="block w-full cursor-help truncate text-left max-sm:line-clamp-2 max-sm:whitespace-normal max-sm:wrap-anywhere">
				{automation.prompt}
			</TooltipTrigger>
			<TooltipContent className="w-sm whitespace-pre-wrap wrap-anywhere text-sm font-normal">
				{automation.prompt}
			</TooltipContent>
		</Tooltip>
	);
	const ref = onRemovalWhileFocused(onFocusLost);
	if (isMobile) {
		const Icon = automation.kind === "schedule" ? CalendarClockIcon : ZapIcon;
		return (
			<li
				ref={ref}
				className="flex min-w-0 flex-col gap-3 rounded-lg border border-border p-4 text-xs text-content-secondary"
			>
				<div className="flex items-center justify-between gap-2">
					<span className="flex size-8 items-center justify-center rounded-md border bg-surface-secondary">
						<Icon aria-hidden className="size-4" />
					</span>
					{actions}
				</div>
				<div className="flex flex-col gap-1 wrap-anywhere text-sm leading-5">
					<h3 className="m-0 text-sm font-semibold leading-5">
						<LinkWithSearch
							className="text-content-primary no-underline hover:underline"
							pathname={buildAgentAutomationEditPath(automation)}
						>
							{automation.name}
						</LinkWithSearch>
					</h3>
					{prompt}
				</div>
				<div className="wrap-anywhere text-balance">
					<span className="inline-block font-medium text-content-primary">
						{schedule}
					</span>
					<span aria-hidden> · </span>
					{detail}
				</div>
				<div className="flex flex-wrap items-center justify-between gap-2">
					<div className="flex flex-wrap items-center gap-1.5">
						<RunOutcome lastRun={lastRun} />
						{runTime}
					</div>
					<div className="ml-auto flex min-w-0 items-center gap-1.5">
						{avatar}
						<span className="wrap-anywhere">
							{ownerName}
							{showOrganization && (
								<span className="block">{organizationName}</span>
							)}
						</span>
					</div>
				</div>
			</li>
		);
	}
	return (
		<TableRow ref={ref}>
			<TableCell className="w-full min-w-48 max-w-0">
				<div className="wrap-anywhere text-sm font-semibold text-content-primary">
					{automation.name}
				</div>
				{prompt}
			</TableCell>
			<TableCell className="w-44 min-w-44 max-w-44 wrap-anywhere">
				<AvatarData
					avatar={avatar}
					title={<span className="font-medium">{ownerName}</span>}
					subtitle={organizationName}
				/>
			</TableCell>
			<TableCell className="min-w-48 max-w-56 wrap-anywhere">
				<div className="text-sm leading-tight text-content-primary">
					{schedule}
				</div>
				{detail}
			</TableCell>
			<TableCell className="min-w-32 whitespace-nowrap">
				<div className="text-sm">
					<RunOutcome lastRun={lastRun} />
				</div>
				{runTime}
			</TableCell>
			{actions}
		</TableRow>
	);
};

type RunOutcomeProps = {
	lastRun: ChatAutomation["last_run"];
};

const RunOutcome: React.FC<RunOutcomeProps> = ({ lastRun }) => {
	if (!lastRun) {
		return "No runs yet";
	}
	const { icon, label } = runOutcomes[lastRun.outcome];
	const status = (
		<span className="flex items-center gap-1.5 text-content-primary">
			{icon}
			{label}
		</span>
	);

	if (!lastRun.reason) {
		return status;
	}
	return (
		<Tooltip interactive>
			<TooltipTrigger className="cursor-help">{status}</TooltipTrigger>
			<TooltipContent>{lastRun.reason.replaceAll("_", " ")}</TooltipContent>
		</Tooltip>
	);
};

type ScheduleDetailProps = {
	automation: ChatAutomation;
	timeZone: string;
	now: number;
};

const ScheduleDetail: React.FC<ScheduleDetailProps> = ({
	automation,
	...timeProps
}) => {
	if (automation.kind === "mcp_event") {
		return automation.event?.event_name || "Event unavailable";
	}

	if (!automation.enabled) {
		return "Paused";
	}

	if (!automation.schedule_next_run_at) {
		return "No upcoming runs";
	}
	return (
		<AutomationTime
			{...timeProps}
			at={automation.schedule_next_run_at}
			kind={automation.last_run ? "next" : "first"}
		/>
	);
};

type AutomationTimeProps = {
	at: string;
	timeZone: string;
	now: number;
	kind: "created" | "last" | "next" | "first";
};

const AutomationTime: React.FC<AutomationTimeProps> = ({
	at,
	timeZone,
	now,
	kind,
}) => {
	const date = dayjs(at);
	if (!date.isValid()) {
		return "Date unavailable";
	}

	let local: Dayjs;
	let today: boolean;
	try {
		local = date.tz(timeZone);
		today = local.isSame(dayjs(now).tz(timeZone), "day");
	} catch (error) {
		if (error instanceof RangeError) {
			return "Date unavailable";
		}
		throw error;
	}

	const formats = {
		created: today ? "[Created today]" : "[Created] MMM D",
		last: today ? "[Today], HH:mm" : "MMM D, HH:mm",
		next: "[Next run] MMM D, HH:mm",
		first: "[First run] MMM D, HH:mm",
	};
	return (
		<time dateTime={at} title={at}>
			{local.format(formats[kind])}
		</time>
	);
};
