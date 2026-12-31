import dayjs, { type Dayjs } from "dayjs";
import timezone from "dayjs/plugin/timezone";
import utc from "dayjs/plugin/utc";
import {
	Building2Icon,
	CircleCheckIcon,
	CircleDotIcon,
	CircleMinusIcon,
	CircleXIcon,
	PlusIcon,
	UserIcon,
} from "lucide-react";
import { useQueryClient } from "react-query";
import type {
	AuthorizationResponse,
	ChatAutomation,
	Organization,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Avatar } from "#/components/Avatar/Avatar";
import { AvatarData } from "#/components/Avatar/AvatarData";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import { filterOptionsByText } from "#/components/Filter/FilterCombobox/filterQuery";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import { toOrganizationFilterOptions } from "#/components/Filter/organizationOptions";
import {
	getMeUserFilterOptions,
	getUserFilterOptions,
} from "#/components/Filter/userOptions";
import { RetryButton } from "#/components/RetryButton/RetryButton";
import { StatusIndicatorDot } from "#/components/StatusIndicator/StatusIndicator";
import {
	Table,
	TableBody,
	TableCell,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { autostartDisplay } from "#/utils/schedule";
import { LinkWithSearch } from "../components/LinkWithSearch";
import { SectionHeader } from "../components/SectionHeader";
import { onRemovalWhileFocused } from "../utils/focus";
import { AutomationActions } from "./AutomationActions";
import { AutomationRunReason } from "./AutomationRunReason";

dayjs.extend(utc);
dayjs.extend(timezone);

const automationOwnerName = (owner: ChatAutomation["owner"]) =>
	owner.name || owner.username || "Unknown";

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

const statusOptions: readonly FilterOption[] = [
	{
		label: "Enabled",
		value: "enabled",
		startIcon: <StatusIndicatorDot variant="success" />,
	},
	{
		label: "Disabled",
		value: "disabled",
		startIcon: <StatusIndicatorDot variant="inactive" />,
	},
];

type AgentAutomationsPageViewProps = {
	filter: Pick<UseFilterResult, "query" | "update">;
	now: number;
	automations: readonly ChatAutomation[];
	organizations: readonly Organization[];
	permissions: AuthorizationResponse | undefined;
	isCheckingPermissions: boolean;
	permissionsError: unknown;
	onRetryPermissions: () => void;
	onFocusLost: () => void;
	isLoading: boolean;
	loadErrors: readonly {
		organization: Organization;
		error: unknown;
		isRetrying: boolean;
	}[];
	onRetry: (organizationId: string) => void;
	onMenuTrigger: React.ReactEventHandler<HTMLButtonElement>;
	onDeleteAutomation: (automation: ChatAutomation) => void;
};

type AutomationsFilterProps = Pick<
	AgentAutomationsPageViewProps,
	"filter" | "organizations"
>;

const AutomationsFilter: React.FC<AutomationsFilterProps> = ({
	filter,
	organizations,
}) => {
	const { user: me, permissions } = useAuthenticated();
	const queryClient = useQueryClient();
	const organizationOptions = toOrganizationFilterOptions(organizations);
	const filterCategories: readonly FilterCategory[] = [
		{
			key: "owner",
			optionsKey: `automations.owner.${me.id}.${permissions.viewAllUsers}`,
			label: "Owner",
			singleSelect: true,
			icon: <UserIcon />,
			getOptions: permissions.viewAllUsers
				? (query) => getUserFilterOptions(query, me, queryClient)
				: (query) => getMeUserFilterOptions(query, me),
		},
		{
			key: "organization",
			optionsKey: `automations.organization.${organizationOptions.map(({ value }) => value).join(",")}`,
			label: "Organization",
			icon: <Building2Icon />,
			multiSelect: true,
			hideWhenSingleOption: true,
			getOptions: async (query) =>
				filterOptionsByText(organizationOptions, query),
		},
		{
			key: "status",
			optionsKey: "automations.status",
			label: "Status",
			singleSelect: true,
			icon: <CircleDotIcon />,
			inlineOptions: true,
			inlineOptionsIcons: true,
			getOptions: async (query) => filterOptionsByText(statusOptions, query),
		},
	];
	return (
		<FilterCombobox
			value={filter.query}
			onChange={filter.update}
			categories={filterCategories}
			placeholder="Search and filter automations…"
			className="w-full min-w-0 self-start sm:w-auto sm:min-w-lg sm:max-w-full"
		/>
	);
};

/** Renders a filterable automation list alongside per-organization load errors. */
export const AgentAutomationsPageView: React.FC<
	AgentAutomationsPageViewProps
> = ({
	filter,
	now,
	automations,
	organizations,
	permissions,
	isCheckingPermissions,
	permissionsError,
	onRetryPermissions,
	onFocusLost,
	isLoading,
	loadErrors,
	onRetry,
	onMenuTrigger,
	onDeleteAutomation,
}) => {
	const organizationsById = new Map(organizations.map((org) => [org.id, org]));
	return (
		<div className="flex flex-col gap-8">
			<SectionHeader
				label={
					<span className="block text-2xl font-semibold">Automations</span>
				}
				description="Manage automations for your agents."
				badge={<Badge variant="purple">Experimental</Badge>}
				action={
					<Button variant="outline" asChild>
						<LinkWithSearch pathname="/agents/automations/new">
							<PlusIcon />
							Create automation
						</LinkWithSearch>
					</Button>
				}
			/>
			<div className="flex flex-col gap-4">
				<AutomationErrors
					loadErrors={loadErrors}
					onRetry={onRetry}
					permissionsError={permissionsError}
					isCheckingPermissions={isCheckingPermissions}
					onRetryPermissions={onRetryPermissions}
				/>
				<AutomationsFilter filter={filter} organizations={organizations} />
				{(automations.length > 0 || isLoading || loadErrors.length === 0) && (
					<Table
						aria-label="Automations"
						wrapperProps={{
							tabIndex: 0,
							role: "region",
							"aria-label": "Automations table",
						}}
					>
						<TableHeader>
							<TableRow>
								<TableHead>Name</TableHead>
								<TableHead>Owner</TableHead>
								<TableHead>Schedule</TableHead>
								<TableHead>Last run</TableHead>
								<TableHead>Enabled</TableHead>
								<TableHead>
									<span className="sr-only">Actions</span>
								</TableHead>
							</TableRow>
						</TableHeader>
						<TableBody size="lg">
							{automations.length === 0 && !isLoading && (
								<TableEmpty
									{...(filter.query.trim() !== ""
										? {
												message: "No matching automations",
												description: "Try adjusting your search or filters.",
											}
										: {
												message: "No automations yet",
												description: "Your automations will appear here.",
											})}
								/>
							)}
							{automations.map((automation) => (
								<AutomationRow
									key={automation.id}
									automation={automation}
									schedule={scheduleLabel(automation)}
									organization={organizationsById.get(
										automation.organization_id,
									)}
									now={now}
									permissions={permissions}
									isCheckingPermissions={isCheckingPermissions}
									onMenuTrigger={onMenuTrigger}
									onDeleteAutomation={onDeleteAutomation}
									onFocusLost={onFocusLost}
								/>
							))}
							{isLoading && <TableLoader />}
						</TableBody>
					</Table>
				)}
			</div>
		</div>
	);
};

type AutomationErrorsProps = Pick<
	AgentAutomationsPageViewProps,
	| "loadErrors"
	| "onRetry"
	| "permissionsError"
	| "isCheckingPermissions"
	| "onRetryPermissions"
>;

const AutomationErrors: React.FC<AutomationErrorsProps> = ({
	loadErrors,
	onRetry,
	permissionsError,
	isCheckingPermissions,
	onRetryPermissions,
}) => (
	<>
		{Boolean(permissionsError) && (
			<div role="alert" className="flex flex-col gap-2">
				<p className="m-0 text-sm text-content-secondary">
					Could not load automation permissions.
				</p>
				<ErrorAlert
					role="none"
					error={permissionsError}
					showDebugDetail={false}
					actions={
						<RetryButton
							size="sm"
							variant="outline"
							aria-label="Retry loading automation permissions"
							isRetrying={isCheckingPermissions}
							onRetry={onRetryPermissions}
						/>
					}
				/>
			</div>
		)}
		{loadErrors.map(({ organization, error, isRetrying }) => (
			<div key={organization.id} role="alert" className="flex flex-col gap-2">
				<p className="m-0 text-sm text-content-secondary">
					Could not load automations for{" "}
					{organization.display_name || organization.name}.
				</p>
				<ErrorAlert
					role="none"
					error={error}
					showDebugDetail={false}
					actions={
						<RetryButton
							size="sm"
							variant="outline"
							aria-label={`Retry loading automations for ${organization.display_name || organization.name}`}
							isRetrying={isRetrying}
							onRetry={() => onRetry(organization.id)}
						/>
					}
				/>
			</div>
		))}
	</>
);

type AutomationRowProps = Pick<
	AgentAutomationsPageViewProps,
	| "now"
	| "permissions"
	| "isCheckingPermissions"
	| "onMenuTrigger"
	| "onDeleteAutomation"
	| "onFocusLost"
> & {
	automation: ChatAutomation;
	schedule: string;
	organization: Organization | undefined;
};

const AutomationRow: React.FC<AutomationRowProps> = ({
	automation,
	schedule,
	organization,
	now,
	permissions,
	isCheckingPermissions,
	onMenuTrigger,
	onDeleteAutomation,
	onFocusLost,
}) => {
	const ownerName = automationOwnerName(automation.owner);
	const organizationName =
		organization?.display_name || organization?.name || "Unknown";
	const lastRun = automation.last_run;
	const timeProps = { timeZone: automationTimeZone(automation), now };

	return (
		<TableRow ref={onRemovalWhileFocused(onFocusLost)}>
			<TableCell className="w-full min-w-48 max-w-0">
				<div
					title={automation.name}
					className="truncate text-sm font-semibold text-content-primary"
				>
					{automation.name}
				</div>
				<Tooltip interactive>
					<TooltipTrigger className="block w-full cursor-help truncate text-left">
						{automation.prompt}
					</TooltipTrigger>
					<TooltipContent className="w-sm whitespace-pre-wrap wrap-anywhere text-sm font-normal">
						{automation.prompt}
					</TooltipContent>
				</Tooltip>
			</TableCell>
			<TableCell className="w-44 min-w-44 max-w-44 wrap-anywhere">
				<AvatarData
					avatar={
						<Avatar
							src={automation.owner.avatar_url}
							fallback={ownerInitials(ownerName)}
						/>
					}
					title={<span className="font-medium">{ownerName}</span>}
					subtitle={organizationName}
				/>
			</TableCell>
			<TableCell className="min-w-48 max-w-56 wrap-anywhere">
				<div className="text-sm leading-tight text-content-primary">
					{schedule}
				</div>
				<ScheduleDetail automation={automation} {...timeProps} />
			</TableCell>
			<TableCell className="min-w-32 whitespace-nowrap">
				<div className="text-sm">
					<RunOutcome
						automation={automation}
						ownerName={ownerName}
						organization={organization}
					/>
				</div>
				<AutomationTime
					{...timeProps}
					at={lastRun?.at ?? automation.created_at}
					kind={lastRun ? "last" : "created"}
				/>
			</TableCell>
			<AutomationActions
				variant="list"
				automation={automation}
				permissions={permissions}
				isCheckingPermissions={isCheckingPermissions}
				onMenuTrigger={onMenuTrigger}
				onDeleteAutomation={onDeleteAutomation}
				onFocusLost={onFocusLost}
			/>
		</TableRow>
	);
};

type RunOutcomeProps = {
	automation: ChatAutomation;
	ownerName: string;
	organization: Organization | undefined;
};

const RunOutcome: React.FC<RunOutcomeProps> = ({
	automation,
	ownerName,
	organization,
}) => {
	const lastRun = automation.last_run;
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
			<TooltipContent className="max-w-[min(24rem,var(--radix-popper-available-width))]">
				<AutomationRunReason
					reason={lastRun.reason}
					automation={automation}
					ownerName={ownerName}
					organization={organization}
				/>
			</TooltipContent>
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
		// Only an enablement change updates updated_at. Runs leave it untouched.
		return (
			<AutomationTime {...timeProps} at={automation.updated_at} kind="paused" />
		);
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
	kind: "created" | "paused" | "last" | "next" | "first";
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
		paused: "[Paused since] MMM D",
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
