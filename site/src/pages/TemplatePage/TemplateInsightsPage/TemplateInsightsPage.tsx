import { cn } from "cn";
import {
	BlocksIcon,
	CircleCheckIcon,
	CircleXIcon,
	SquareArrowOutUpRightIcon,
} from "lucide-react";
import { Fragment, useId } from "react";
import { useQuery } from "react-query";
import { type SetURLSearchParams, useSearchParams } from "react-router";
import { getErrorDetail, getErrorMessage } from "#/api/errors";
import {
	insightsTemplate,
	insightsUserActivity,
	insightsUserLatency,
} from "#/api/queries/insights";
import type {
	Template,
	TemplateAppUsage,
	TemplateInsightsResponse,
	TemplateParameterUsage,
	TemplateParameterValue,
	UserActivityInsightsResponse,
	UserLatencyInsightsResponse,
} from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import {
	DateRangePicker as DailyPicker,
	type DateRangeValue,
} from "#/components/DateRangePicker/DateRangePicker";
import { ExternalImage } from "#/components/ExternalImage/ExternalImage";
import { InfoTooltip } from "#/components/InfoTooltip/InfoTooltip";
import { Link } from "#/components/Link/Link";
import { Loader } from "#/components/Loader/Loader";
import {
	Tooltip,
	TooltipArrow,
	TooltipContent,
	TooltipMessage,
	TooltipTitle,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { RequirePermission } from "#/modules/permissions/RequirePermission";
import { useTemplateLayoutContext } from "#/pages/TemplatePage/TemplateLayout";
import { getLatencyColor } from "#/utils/latency";
import {
	addTime,
	formatDateTime,
	startOfDay,
	startOfHour,
	subtractTime,
} from "#/utils/time";
import { getTemplatePageTitle } from "../utils";
import { ActiveUserChart } from "./ActiveUserChart";
import { type InsightsInterval, IntervalMenu } from "./IntervalMenu";
import { WorkspaceStartupTimePanel } from "./StartupTime/WorkspaceStartupTimePanel";
import {
	accountingRowDescription,
	activeTimePercentage,
	appUsageKey,
	lastWeeks,
	upperBoundLabel,
} from "./utils";
import { numberOfWeeksOptions, WeekPicker } from "./WeekPicker";

const DEFAULT_NUMBER_OF_WEEKS = numberOfWeeksOptions[0];

export default function TemplateInsightsPage() {
	const { template, permissions } = useTemplateLayoutContext();
	const [searchParams, setSearchParams] = useSearchParams();

	const defaultInterval = getDefaultInterval(template);
	const interval =
		(searchParams.get("interval") as InsightsInterval) || defaultInterval;

	const dateRange = getDateRange(searchParams, interval);
	const setDateRange = (newDateRange: DateRangeValue) => {
		searchParams.set("startDate", newDateRange.startDate.toISOString());
		searchParams.set("endDate", newDateRange.endDate.toISOString());
		setSearchParams(searchParams);
	};

	// date ranges can have different offsets because of daylight savings so to
	// avoid that we are going to use a common offset
	const baseOffset = dateRange.endDate.getTimezoneOffset();
	const commonFilters = {
		template_ids: template.id,
		start_time: toISOLocal(dateRange.startDate, baseOffset),
		end_time: toISOLocal(dateRange.endDate, baseOffset),
	};

	const canViewInsights =
		permissions.canUpdateTemplate || permissions.canReadInsights;

	const insightsFilter = { ...commonFilters, interval };
	const templateInsights = useQuery({
		...insightsTemplate(insightsFilter),
		enabled: canViewInsights,
	});
	const userLatency = useQuery({
		...insightsUserLatency(commonFilters),
		enabled: canViewInsights,
	});
	const userActivity = useQuery({
		...insightsUserActivity(commonFilters),
		enabled: canViewInsights,
	});

	return (
		<RequirePermission isFeatureVisible={canViewInsights}>
			<title>{getTemplatePageTitle("Insights", template)}</title>

			<WorkspaceStartupTimePanel template={template} />

			<TemplateInsightsPageView
				controls={
					<TemplateInsightsControls
						interval={interval}
						dateRange={dateRange}
						setDateRange={setDateRange}
						searchParams={searchParams}
						setSearchParams={setSearchParams}
					/>
				}
				templateInsights={templateInsights}
				userLatency={userLatency}
				userActivity={userActivity}
				interval={interval}
			/>
		</RequirePermission>
	);
}

type TemplateInsightsControlsProps = {
	interval: "day" | "week";
	dateRange: DateRangeValue;
	setDateRange: (value: DateRangeValue) => void;
	searchParams: URLSearchParams;
	setSearchParams: SetURLSearchParams;
	now?: Date;
};

export const TemplateInsightsControls: React.FC<
	TemplateInsightsControlsProps
> = ({
	interval,
	dateRange,
	setDateRange,
	searchParams,
	setSearchParams,
	now,
}) => {
	return (
		<>
			<IntervalMenu
				value={interval}
				onChange={(interval) => {
					// When going from daily to week we need to set a safe week range
					if (interval === "week") {
						setDateRange(lastWeeks(DEFAULT_NUMBER_OF_WEEKS));
					}
					searchParams.set("interval", interval);
					setSearchParams(searchParams);
				}}
			/>
			{interval === "day" ? (
				<DailyPicker
					value={dateRange}
					onChange={setDateRange}
					now={now}
					size="lg"
				/>
			) : (
				<WeekPicker value={dateRange} onChange={setDateRange} />
			)}
		</>
	);
};

const getDefaultInterval = (template: Template) => {
	const now = new Date();
	const templateCreateDate = new Date(template.created_at);
	const hasFiveWeeksOrMore = addTime(templateCreateDate, 5, "week") < now;
	return hasFiveWeeksOrMore ? "week" : "day";
};

const getDateRange = (
	searchParams: URLSearchParams,
	interval: InsightsInterval,
) => {
	const startDate = searchParams.get("startDate");
	const endDate = searchParams.get("endDate");

	if (startDate && endDate) {
		return {
			startDate: new Date(startDate),
			endDate: new Date(endDate),
		};
	}

	if (interval === "day") {
		// Only instantiate new Date once so that we don't get the wrong interval if
		// start is 23:59:59.999 and the clock shifts to 00:00:00 before the second
		// instantiation.
		const today = new Date();
		return {
			startDate: startOfDay(subtractTime(today, 6, "day")),
			// Add one hour to endDate to include real-time data for today.
			endDate: addTime(startOfHour(today), 1, "hour"),
		};
	}

	return lastWeeks(DEFAULT_NUMBER_OF_WEEKS);
};

type TemplateInsightsPageViewProps = {
	templateInsights: {
		data: TemplateInsightsResponse | undefined;
		error: unknown;
	};
	userLatency: {
		data: UserLatencyInsightsResponse | undefined;
		error: unknown;
	};
	userActivity: {
		data: UserActivityInsightsResponse | undefined;
		error: unknown;
	};
	controls: React.ReactNode;
	interval: InsightsInterval;
};

export const TemplateInsightsPageView: React.FC<
	TemplateInsightsPageViewProps
> = ({ templateInsights, userLatency, userActivity, controls, interval }) => {
	return (
		<>
			<div className="flex items-center gap-2 mb-8">{controls}</div>
			<div className="grid gap-6 grid-cols-3 grid-rows-[440px_440px_auto]">
				<ActiveUsersPanel
					className="col-span-2"
					interval={interval}
					data={templateInsights.data?.interval_reports}
					error={templateInsights.error}
				/>
				<UsersLatencyPanel data={userLatency.data} error={userLatency.error} />
				<TemplateUsagePanel
					className="col-span-2"
					data={templateInsights.data?.report?.apps_usage}
					activeSeconds={templateInsights.data?.report?.usage_total_seconds}
					error={templateInsights.error}
				/>
				<UsersActivityPanel
					data={userActivity.data}
					error={userActivity.error}
				/>
				<TemplateParametersUsagePanel
					className="col-span-3"
					data={templateInsights.data?.report?.parameters_usage}
					error={templateInsights.error}
				/>
			</div>
		</>
	);
};

type ActiveUsersPanelProps = {
	data: TemplateInsightsResponse["interval_reports"] | undefined;
	error: unknown;
	interval: InsightsInterval;
} & PanelProps;

const ActiveUsersPanel: React.FC<ActiveUsersPanelProps> = ({
	data,
	error,
	interval,
	...panelProps
}) => {
	return (
		<Panel {...panelProps}>
			<PanelHeader>
				<PanelTitle className="flex items-center gap-2">
					{interval === "day" ? "Daily" : "Weekly"} active users
					<InfoTooltip size="small">
						<TooltipTitle>How do we calculate active users?</TooltipTitle>
						<TooltipMessage>
							When a connection is initiated to a user's workspace they are
							considered an active user. e.g. apps, web terminal, SSH. This is
							for measuring user activity and has no connection to license
							consumption.
						</TooltipMessage>
					</InfoTooltip>
				</PanelTitle>
			</PanelHeader>
			<PanelContent error={error} data={data}>
				<ActiveUserChart
					data={(data || []).map((d) => ({
						amount: d.active_users,
						date: d.start_time,
					}))}
				/>
			</PanelContent>
		</Panel>
	);
};

type UsersLatencyPanelProps = {
	data: UserLatencyInsightsResponse | undefined;
	error: unknown;
} & PanelProps;

const UsersLatencyPanel: React.FC<UsersLatencyPanelProps> = ({
	data,
	error,
	className,
	...panelProps
}) => {
	return (
		<Panel {...panelProps} className={cn("overflow-y-auto", className)}>
			<PanelHeader>
				<PanelTitle className="flex items-center gap-2">
					Latency by user
					<InfoTooltip size="small">
						<TooltipTitle>How is latency calculated?</TooltipTitle>
						<TooltipMessage>
							The median round trip time of user connections to workspaces.
						</TooltipMessage>
					</InfoTooltip>
				</PanelTitle>
			</PanelHeader>
			<PanelContent error={error} data={data?.report.users}>
				{data?.report.users &&
					[...data.report.users]
						.sort((a, b) => b.latency_ms.p50 - a.latency_ms.p50)
						.map((row) => (
							<div
								key={row.user_id}
								className="flex justify-between items-center text-sm py-2"
							>
								<div className="flex items-center gap-3">
									<Avatar fallback={row.username} src={row.avatar_url} />
									<div className="font-medium">{row.username}</div>
								</div>
								<div
									className={cn(
										"text-right font-medium text-sm",
										getLatencyColor(row.latency_ms.p50),
									)}
								>
									{row.latency_ms.p50.toFixed(0)}ms
								</div>
							</div>
						))}
			</PanelContent>
		</Panel>
	);
};

type UsersActivityPanelProps = {
	data: UserActivityInsightsResponse | undefined;
	error: unknown;
} & PanelProps;

const UsersActivityPanel: React.FC<UsersActivityPanelProps> = ({
	data,
	error,
	className,
	...panelProps
}) => {
	return (
		<Panel {...panelProps} className={cn("overflow-y-auto", className)}>
			<PanelHeader>
				<PanelTitle className="flex items-center gap-2">
					Activity by user
					<InfoTooltip size="small">
						<TooltipTitle>How is activity calculated?</TooltipTitle>
						<TooltipMessage>
							When a connection is initiated to a user's workspace they are
							considered an active user. e.g. apps, web terminal, SSH
						</TooltipMessage>
					</InfoTooltip>
				</PanelTitle>
			</PanelHeader>
			<PanelContent error={error} data={data?.report.users}>
				{data?.report.users &&
					[...data.report.users]
						.sort((a, b) => b.seconds - a.seconds)
						.map((row) => (
							<div
								key={row.user_id}
								className="flex justify-between items-center text-sm py-2"
							>
								<div className="flex items-center gap-3">
									<Avatar fallback={row.username} src={row.avatar_url} />
									<div className="font-medium">{row.username}</div>
								</div>
								<div className="text-right text-sm text-content-secondary">
									{formatTime(row.seconds)}
								</div>
							</div>
						))}
			</PanelContent>
		</Panel>
	);
};

type TemplateUsagePanelProps = {
	data: readonly TemplateAppUsage[] | undefined;
	activeSeconds: number | undefined;
	error: unknown;
} & PanelProps;

const TemplateUsagePanel: React.FC<TemplateUsagePanelProps> = ({
	data,
	activeSeconds = 0,
	error,
	className,
	...panelProps
}) => {
	const validUsage = data
		?.filter((u) => u.seconds > 0)
		.sort((a, b) => b.seconds - a.seconds);
	const usageCount = validUsage?.length ?? 0;

	return (
		<Panel {...panelProps} className={cn("overflow-y-auto", className)}>
			<PanelHeader>
				<PanelTitle className="flex items-center gap-2">
					App & IDE usage
					<InfoTooltip size="small">
						<TooltipTitle>How is app usage calculated?</TooltipTitle>
						<TooltipMessage>
							Each bar is the app's share of the time users were active in
							workspaces. Apps used at the same time each count, so the shares
							can add up to more than 100%.
						</TooltipMessage>
					</InfoTooltip>
				</PanelTitle>
			</PanelHeader>
			<PanelContent error={error} data={validUsage}>
				<div className="flex flex-col gap-6">
					{(validUsage || []).map((usage, i) => {
						const percentage = activeTimePercentage(
							usage.seconds,
							activeSeconds,
						);
						const percentageLabel = upperBoundLabel(
							usage,
							`${Math.floor(percentage)}%`,
						);
						const timeLabel = upperBoundLabel(usage, formatTime(usage.seconds));
						const accountingDescription = accountingRowDescription(usage);
						const colorStop =
							usageCount <= 1 ? 0 : (i / (usageCount - 1)) * 100;
						return (
							<div key={appUsageKey(usage)} className="flex items-center gap-6">
								<div className="flex items-center gap-2">
									<div className="flex justify-center items-center size-5">
										{usage.icon ? (
											<ExternalImage
												src={usage.icon}
												alt=""
												className="size-full object-contain"
											/>
										) : (
											<BlocksIcon className="size-icon-sm text-content-secondary" />
										)}
									</div>
									<div className="flex items-center gap-2 text-sm w-50">
										{usage.display_name}
										{accountingDescription && (
											<InfoTooltip size="small">
												<TooltipTitle>Usage accounting</TooltipTitle>
												<TooltipMessage>{accountingDescription}</TooltipMessage>
											</InfoTooltip>
										)}
									</div>
								</div>
								<Tooltip>
									<TooltipTrigger asChild>
										<div className="relative w-full h-2 rounded-full bg-surface-quaternary">
											<div
												className="absolute inset-y-0 left-0 rounded-full"
												style={{
													width: `${percentage}%`,
													backgroundColor: `color-mix(in lch, var(--color-content-success), var(--color-content-warning) ${colorStop}%)`,
												}}
											/>
										</div>
									</TooltipTrigger>
									{/* A scroll container would clip the arrow and flash a scrollbar while it animates. */}
									<TooltipContent className="overflow-visible">
										{percentageLabel} of active time
										<TooltipArrow className="fill-border" />
									</TooltipContent>
								</Tooltip>
								<div className="flex flex-col text-sm font-normal shrink-0 leading-normal text-content-secondary w-30">
									{timeLabel}
									{usage.times_used > 0 && (
										<span className="text-[12px] text-content-disabled">
											Opened {usage.times_used.toLocaleString("en-US")}{" "}
											{usage.times_used === 1 ? "time" : "times"}
										</span>
									)}
								</div>
							</div>
						);
					})}
				</div>
			</PanelContent>
		</Panel>
	);
};

type TemplateParametersUsagePanelProps = {
	data: readonly TemplateParameterUsage[] | undefined;
	error: unknown;
} & PanelProps;

const TemplateParametersUsagePanel: React.FC<
	TemplateParametersUsagePanelProps
> = ({ data, error, ...panelProps }) => {
	return (
		<Panel {...panelProps}>
			<PanelHeader>
				<PanelTitle>Parameters usage</PanelTitle>
			</PanelHeader>
			<PanelContent error={error} data={data}>
				{data?.map((parameter, parameterIndex) => {
					const label =
						parameter.display_name !== ""
							? parameter.display_name
							: parameter.name;
					return (
						<div
							key={parameter.name}
							className="flex items-start gap-6 border-t border-surface-quaternary p-6 -mx-6 first:border-t-0"
						>
							<div className="flex-1">
								<div className="font-medium">{label}</div>
								<p className="text-sm m-0 text-content-secondary max-w-100">
									{parameter.description}
								</p>
							</div>
							<div className="flex-1 text-sm grid grid-cols-[1fr_auto] gap-x-4 items-baseline">
								<div className="text-sm text-content-secondary py-1">Value</div>
								<Tooltip>
									<TooltipTrigger asChild>
										<div className="text-sm text-content-secondary text-right py-1 cursor-default">
											Count
										</div>
									</TooltipTrigger>
									<TooltipContent>
										The number of workspaces using this value
									</TooltipContent>
								</Tooltip>
								{[...parameter.values]
									.sort((a, b) => b.count - a.count)
									.filter((usage) => filterOrphanValues(usage, parameter))
									.map((usage, usageIndex) => (
										<Fragment key={`${parameterIndex}-${usageIndex}`}>
											<div className="min-w-0 py-1">
												<ParameterUsageLabel
													usage={usage}
													parameter={parameter}
												/>
											</div>
											<div className="text-right py-1">
												{usage.count.toLocaleString()}
											</div>
										</Fragment>
									))}
							</div>
						</div>
					);
				})}
			</PanelContent>
		</Panel>
	);
};

const filterOrphanValues = (
	usage: TemplateParameterValue,
	parameter: TemplateParameterUsage,
) => {
	if (parameter.options) {
		return parameter.options.some((o) => o.value === usage.value);
	}
	return true;
};

type ParameterUsageLabelProps = {
	usage: TemplateParameterValue;
	parameter: TemplateParameterUsage;
};

const ParameterUsageLabel: React.FC<ParameterUsageLabelProps> = ({
	usage,
	parameter,
}) => {
	const ariaId = useId();

	if (parameter.options) {
		const option = parameter.options.find((o) => o.value === usage.value)!;
		const icon = option.icon;
		const label = option.name;

		return (
			<div className="flex items-center gap-4">
				{icon && (
					<div className="leading-none size-4">
						<ExternalImage
							alt=""
							src={icon}
							className="size-full object-contain"
							aria-labelledby={ariaId}
						/>
					</div>
				)}
				<span id={ariaId}>{label}</span>
			</div>
		);
	}

	if (usage.value.startsWith("http")) {
		return (
			<span className="break-all">
				<span className="mr-0.5 text-content-secondary">&quot;</span>
				<Link
					href={usage.value}
					target="_blank"
					rel="noreferrer"
					showExternalIcon={false}
					// We're using a manual underline because `inline`
					// removes it from the first line of the text when it wraps.
					className="inline hover:underline hover:after:content-none"
				>
					{usage.value}
				</Link>
				{/* Manual icon because we want to support multi-line. */}
				<SquareArrowOutUpRightIcon className="inline-flex align-text-bottom size-icon-sm p-0.5 text-content-link" />
				<span className="ml-0.5 text-content-secondary">&quot;</span>
			</span>
		);
	}

	if (parameter.type === "list(string)") {
		const values = JSON.parse(usage.value) as string[];
		return (
			<div className="flex gap-2 flex-wrap">
				{values.map((v, i) => (
					<div
						key={i}
						className="rounded-full whitespace-nowrap bg-surface-quaternary py-0.5 px-3"
					>
						{v}
					</div>
				))}
			</div>
		);
	}

	if (parameter.type === "bool") {
		return (
			<div className="flex items-center gap-2">
				{usage.value === "false" ? (
					<>
						<CircleXIcon className="size-icon-xs text-content-destructive" />
						False
					</>
				) : (
					<>
						<CircleCheckIcon className="size-icon-xs text-content-success" />
						True
					</>
				)}
			</div>
		);
	}

	return <TextValue>{usage.value}</TextValue>;
};

type PanelProps = React.ComponentProps<"div">;

const Panel: React.FC<PanelProps> = ({ children, className, ...attrs }) => {
	return (
		<div
			{...attrs}
			className={cn(
				"flex flex-col rounded-lg bg-surface-secondary border border-surface-quaternary",
				className,
			)}
		>
			{children}
		</div>
	);
};

const PanelHeader: React.FC<React.ComponentProps<"div">> = ({
	children,
	className,
	...attrs
}) => {
	return (
		<div {...attrs} className={cn("p-6 pt-5", className)}>
			{children}
		</div>
	);
};

const PanelTitle: React.FC<React.ComponentProps<"div">> = ({
	children,
	className,
	...attrs
}) => {
	return (
		<div {...attrs} className={cn("text-sm font-medium", className)}>
			{children}
		</div>
	);
};

type PanelContentProps = React.ComponentProps<"div"> & {
	error: unknown | undefined;
	data: readonly unknown[] | undefined;
};

const PanelContent: React.FC<PanelContentProps> = ({
	error,
	data,
	children,
}) => {
	return (
		<div className="flex-1 px-6 pb-6">
			{!error && !data ? (
				<Loader className="h-full min-h-50" />
			) : error || !data || data.length === 0 ? (
				<NoDataAvailable error={error} />
			) : (
				children
			)}
		</div>
	);
};

type NoDataAvailableProps = React.ComponentProps<"div"> & {
	error: unknown;
};

const NoDataAvailable: React.FC<NoDataAvailableProps> = ({
	error,
	...props
}) => {
	return (
		<div
			{...props}
			className="flex justify-center items-center text-sm font-normal py-2 text-content-secondary text-center h-full min-h-50"
		>
			{error
				? getErrorDetail(error) ||
					getErrorMessage(error, "Unable to fetch insights")
				: "No data available"}
		</div>
	);
};

const TextValue: React.FC<React.PropsWithChildren> = ({ children }) => {
	return (
		<span className="break-all">
			<span className="mr-0.5 text-content-secondary">&quot;</span>
			{children}
			<span className="ml-0.5 text-content-secondary">&quot;</span>
		</span>
	);
};

function formatTime(seconds: number): string {
	let value: {
		amount: number;
		unit: "seconds" | "minutes" | "hours";
	} = {
		amount: seconds,
		unit: "seconds",
	};

	if (seconds >= 60 && seconds < 3600) {
		value = {
			amount: Math.floor(seconds / 60),
			unit: "minutes",
		};
	} else {
		value = {
			amount: seconds / 3600,
			unit: "hours",
		};
	}

	if (value.amount === 1) {
		const singularUnit = value.unit.slice(0, -1);
		return `${value.amount} ${singularUnit}`;
	}

	return `${value.amount.toLocaleString(undefined, {
		maximumFractionDigits: 1,
		minimumFractionDigits: 0,
	})} ${value.unit}`;
}

function toISOLocal(d: Date, offset: number) {
	return formatDateTime(d, `YYYY-MM-DD[T]HH:mm:ss${formatOffset(offset)}`);
}

function formatOffset(offset: number): string {
	// A negative offset means that this is a positive timezone, e.g. GMT+2 = -120.
	const isPositiveTimezone = offset <= 0;
	const absoluteOffset = Math.abs(offset);
	const hours = Math.floor(absoluteOffset / 60);
	const minutes = Math.abs(offset) % 60;
	const formattedHours = `${isPositiveTimezone ? "+" : "-"}${String(
		hours,
	).padStart(2, "0")}`;
	const formattedMinutes = String(minutes).padStart(2, "0");
	return `${formattedHours}:${formattedMinutes}`;
}
