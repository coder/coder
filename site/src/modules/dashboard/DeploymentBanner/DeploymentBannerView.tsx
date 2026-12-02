import { cn } from "cn";
import dayjs from "dayjs";
import {
	AppWindowIcon,
	BlocksIcon,
	CircleAlertIcon,
	CloudDownloadIcon,
	CloudUploadIcon,
	GaugeIcon,
	GitCompareArrowsIcon,
	RocketIcon,
	RotateCwIcon,
	SquareTerminalIcon,
	WrenchIcon,
} from "lucide-react";
import prettyBytes from "pretty-bytes";
import { Fragment, memo, useEffect, useId, useMemo, useState } from "react";
import { Link as RouterLink } from "react-router";
import { appFamilyDisplayNames } from "#/api/appFamiliesGenerated";
import {
	type AppFamilyName,
	AppFamilyNames,
	type DeploymentStats,
	type HealthcheckReport,
	type SessionCountApp,
	type SessionCountDeploymentStats,
	type WorkspaceStatus,
} from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { ExternalImage } from "#/components/ExternalImage/ExternalImage";
import { HelpPopoverTitle } from "#/components/HelpPopover/HelpPopover";
import { Link } from "#/components/Link/Link";
import {
	Tooltip,
	TooltipContent,
	TooltipTrigger,
} from "#/components/Tooltip/Tooltip";
import { getDisplayWorkspaceStatus } from "#/utils/workspace";

/** Unstyled native button so text-only tooltip triggers are keyboard focusable. */
const tooltipTriggerClassName =
	"m-0 bg-transparent p-0 font-mono text-xs text-inherit cursor-default rounded-sm focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-content-link";

type DeploymentBannerViewProps = {
	health?: HealthcheckReport;
	stats?: DeploymentStats;
	fetchStats?: () => void;
};

export const DeploymentBannerView: React.FC<DeploymentBannerViewProps> = ({
	health,
	stats,
	fetchStats,
}) => {
	const aggregatedMinutes = useMemo(() => {
		if (!stats) {
			return;
		}
		return dayjs(stats.collected_at).diff(stats.aggregated_from, "minutes");
	}, [stats]);

	const timeUntilRefresh = useRefreshCountdown(stats, fetchStats);

	const lastAggregated = formatLastAggregated(stats, Boolean(fetchStats));

	const healthErrors = health ? getHealthErrors(health) : [];
	const displayLatency = stats?.workspaces.connection_latency_ms.P50 || -1;
	const workspacesLabelId = useId();
	const workspaceStatusCounts = [
		{ status: "pending", count: stats?.workspaces.pending },
		{ status: "starting", count: stats?.workspaces.building },
		{ status: "running", count: stats?.workspaces.running },
		{ status: "stopped", count: stats?.workspaces.stopped },
		{ status: "failed", count: stats?.workspaces.failed },
	] satisfies WorkspaceBuildValueProps[];

	return (
		<section
			aria-label="Deployment stats"
			className={cn(
				"sticky bottom-0 z-1 flex h-9 w-full items-center gap-8",
				"overflow-x-auto overflow-y-hidden whitespace-nowrap border-t",
				"bg-surface-primary pr-4 font-mono text-xs leading-none",
			)}
		>
			<Tooltip>
				<TooltipTrigger asChild>
					{healthErrors.length > 0 ? (
						<Link
							asChild
							className="flex p-3 my-0 bg-content-destructive"
							showExternalIcon={false}
						>
							<RouterLink
								to="/health"
								aria-label="Deployment health issues"
								data-testid="deployment-health-trigger"
							>
								<CircleAlertIcon className="text-content-primary" />
							</RouterLink>
						</Link>
					) : (
						<button
							type="button"
							aria-label="Deployment status"
							className={cn(
								tooltipTriggerClassName,
								"ml-3 flex items-center justify-center",
							)}
							data-testid="deployment-health-trigger"
						>
							<RocketIcon className="size-icon-sm" />
						</button>
					)}
				</TooltipTrigger>
				<TooltipContent className="ml-3 mb-1 p-4 text-sm text-content-primary">
					{healthErrors.length > 0 ? (
						<>
							<HelpPopoverTitle>
								We have detected problems with your Coder deployment.
							</HelpPopoverTitle>
							<div className="flex flex-col gap-1">
								{healthErrors.map((error) => (
									<HealthIssue key={error}>{error}</HealthIssue>
								))}
							</div>
						</>
					) : (
						"Status of your Coder deployment. Only visible for admins!"
					)}
				</TooltipContent>
			</Tooltip>

			<nav aria-labelledby={workspacesLabelId} className="flex items-center">
				<div id={workspacesLabelId} className="mr-4 text-content-primary">
					Workspaces
				</div>
				<ul className="flex gap-2 text-content-secondary">
					{workspaceStatusCounts.map(({ status, count }, index) => (
						<li key={status} className="flex gap-2">
							{index > 0 && <ValueSeparator />}
							<WorkspaceBuildValue status={status} count={count} />
						</li>
					))}
				</ul>
			</nav>

			<div className="flex items-center">
				<Tooltip>
					<TooltipTrigger asChild>
						<button
							type="button"
							className={cn(
								tooltipTriggerClassName,
								"mr-4 text-content-primary",
							)}
						>
							Transmission
						</button>
					</TooltipTrigger>
					<TooltipContent>
						{`Activity in the last ~${aggregatedMinutes} minutes`}
					</TooltipContent>
				</Tooltip>

				<div className="flex gap-2 text-content-secondary">
					<Tooltip>
						<TooltipTrigger asChild>
							<button
								type="button"
								className={cn(
									tooltipTriggerClassName,
									"flex items-center gap-1",
								)}
							>
								<CloudDownloadIcon className="size-icon-xs" />
								{stats ? prettyBytes(stats.workspaces.rx_bytes) : "-"}
							</button>
						</TooltipTrigger>
						<TooltipContent>Data sent to workspaces</TooltipContent>
					</Tooltip>

					<ValueSeparator />

					<Tooltip>
						<TooltipTrigger asChild>
							<button
								type="button"
								className={cn(
									tooltipTriggerClassName,
									"flex items-center gap-1",
								)}
							>
								<CloudUploadIcon className="size-icon-xs" />
								{stats ? prettyBytes(stats.workspaces.tx_bytes) : "-"}
							</button>
						</TooltipTrigger>
						<TooltipContent>Data sent from workspaces</TooltipContent>
					</Tooltip>

					<ValueSeparator />

					<Tooltip>
						<TooltipTrigger asChild>
							<button
								type="button"
								className={cn(
									tooltipTriggerClassName,
									"flex items-center gap-1",
								)}
							>
								<GaugeIcon className="size-icon-xs" />
								{displayLatency > 0 ? `${displayLatency?.toFixed(2)} ms` : "-"}
							</button>
						</TooltipTrigger>
						<TooltipContent>
							{displayLatency < 0
								? "No recent workspace connections have been made"
								: "The average latency of user connections to workspaces"}
						</TooltipContent>
					</Tooltip>
				</div>
			</div>

			<ActiveConnections sessionCount={stats?.session_count} />

			<div className="ml-auto flex mr-3 items-center gap-8 pl-8 text-content-primary">
				<Tooltip>
					<TooltipTrigger asChild>
						<button
							type="button"
							className={cn(tooltipTriggerClassName, "flex items-center gap-1")}
						>
							<GitCompareArrowsIcon className="size-icon-xs" />
							{lastAggregated}
						</button>
					</TooltipTrigger>
					<TooltipContent className="max-w-xs" collisionPadding={{ right: 20 }}>
						The last time stats were aggregated. Workspaces report statistics
						periodically, so it may take a bit for these to update!
					</TooltipContent>
				</Tooltip>

				<Tooltip>
					<TooltipTrigger asChild>
						<Button
							className="font-mono [&_svg]:mr-1"
							onClick={() => {
								if (fetchStats) {
									fetchStats();
								}
							}}
							variant="subtle"
							size="icon"
						>
							<RotateCwIcon />
							{timeUntilRefresh}s
						</Button>
					</TooltipTrigger>
					<TooltipContent className="max-w-xs" collisionPadding={{ right: 20 }}>
						A countdown until stats are fetched again. Click to refresh!
					</TooltipContent>
				</Tooltip>
			</div>
		</section>
	);
};

/**
 * Banner slot icons in bar order. A family added in Go fails typecheck until
 * it gets a slot here, or null to total under Other.
 */
const SESSION_FAMILIES = {
	vscode: <ExternalImage src="/icon/code.svg" className="size-icon-xs" />,
	jetbrains: (
		<ExternalImage src="/icon/jetbrains.svg" className="size-icon-xs" />
	),
	ssh: <SquareTerminalIcon className="size-icon-xs" />,
	reconnecting_pty: <AppWindowIcon className="size-icon-xs" />,
	unknown: <BlocksIcon className="size-icon-xs" />,
	sftp: null,
	port_forwarding: null,
} satisfies Record<AppFamilyName, React.ReactNode>;

const FAMILY_SLOTS = Object.entries(SESSION_FAMILIES).flatMap(
	([name, icon]) => {
		const key = AppFamilyNames.find((family) => family === name);
		if (!key || !icon) {
			return [];
		}
		// The unknown slot also totals the families without a slot, so it is
		// labeled as a catch-all rather than with the Unknown family name.
		const label = key === "unknown" ? "Other" : appFamilyDisplayNames[key];
		return [{ key, name: label, icon }];
	},
);

const APP_COLLATOR = new Intl.Collator("en-US", { numeric: true });

/** Groups active apps by banner slot, sorted by name so rows stay put. */
export const groupSessionApps = (
	apps: SessionCountDeploymentStats["apps"] = {},
) => {
	const groups = new Map<AppFamilyName, (SessionCountApp & { id: string })[]>();
	const sorted = Object.entries(apps)
		.filter(([, app]) => app.count > 0)
		.map(([id, app]) => ({ ...app, id }))
		.sort(
			(first, second) =>
				APP_COLLATOR.compare(first.display_name, second.display_name) ||
				APP_COLLATOR.compare(first.id, second.id),
		);
	for (const app of sorted) {
		const family = SESSION_FAMILIES[app.family] ? app.family : "unknown";
		groups.set(family, [...(groups.get(family) ?? []), app]);
	}
	return groups;
};

/**
 * Memoized because the banner rerenders every second for its countdown, while
 * these rows change once per poll.
 */
const ActiveConnections = memo(
	({ sessionCount }: { sessionCount?: SessionCountDeploymentStats }) => {
		const groups = groupSessionApps(sessionCount?.apps);

		return (
			<div className="flex items-center">
				<div className="mr-4 text-content-primary">Active connections</div>
				<div className="flex gap-2 text-content-secondary">
					{FAMILY_SLOTS.map(({ key, name, icon }, index) => {
						const apps = groups.get(key) ?? [];
						const count = apps.reduce((sum, app) => sum + app.count, 0);
						return (
							<Fragment key={key}>
								{index > 0 && <ValueSeparator />}
								{/* Interactive so keyboard users can Tab into the list and scroll
								    it. `rounded-md` keeps the Button's radius over the trigger's. */}
								<Tooltip interactive>
									<TooltipTrigger asChild className="rounded-md">
										<Button
											variant="subtle"
											size="xs"
											aria-label={
												sessionCount
													? `${name}: ${count} active connections`
													: `${name}: - loading active connections`
											}
											className="min-w-0 gap-1 p-0 font-mono text-xs [&>img]:p-0 [&>svg]:p-0"
										>
											{icon}
											{sessionCount ? count : "-"}
										</Button>
									</TooltipTrigger>
									<TooltipContent className="flex flex-col p-3 font-sans">
										<div className="mb-2 font-medium text-content-primary">
											{name}
										</div>
										{!sessionCount ? (
											<div>Loading active connections</div>
										) : apps.length === 0 ? (
											<div>No active connections</div>
										) : (
											<ul
												aria-label={`${name} connections`}
												// oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- keyboard users scroll the capped list from here.
												tabIndex={0}
												className={cn(
													"-m-1 grid max-h-66 gap-2 overflow-y-auto p-1",
													"rounded-sm focus-visible:outline-solid focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-content-link",
												)}
											>
												{apps.map((app) => (
													<li key={app.id} className="flex items-center gap-2">
														<AppLabel icon={app.icon} name={app.display_name} />
														<span className="font-mono">{app.count}</span>
													</li>
												))}
											</ul>
										)}
									</TooltipContent>
								</Tooltip>
							</Fragment>
						);
					})}
				</div>
			</div>
		);
	},
);

/** Renders an app's icon and name. Only bundled "/icon/" paths load. */
const AppLabel: React.FC<{ icon?: string; name: string }> = ({
	icon,
	name,
}) => (
	<>
		{icon?.startsWith("/icon/") ? (
			<ExternalImage src={icon} className="size-icon-xs shrink-0" />
		) : (
			<AppWindowIcon className="size-icon-xs shrink-0" />
		)}
		<span className="min-w-0 flex-1 wrap-break-word">{name}</span>
	</>
);

type WorkspaceBuildValueProps = {
	status: WorkspaceStatus;
	count?: number;
};

const WorkspaceBuildValue: React.FC<WorkspaceBuildValueProps> = ({
	status,
	count,
}) => {
	const displayStatus = getDisplayWorkspaceStatus(status);
	let statusText = displayStatus.text;
	let icon = displayStatus.icon;
	if (status === "starting") {
		icon = <WrenchIcon className="size-icon-xs" />;
		statusText = "Building";
	}

	return (
		<Tooltip>
			<TooltipTrigger asChild>
				<Link asChild showExternalIcon={false}>
					<RouterLink
						to={`/workspaces?filter=${encodeURIComponent(`status:${status}`)}`}
					>
						<div className="flex items-center gap-1 text-xs">
							{icon}
							{typeof count === "undefined" ? "-" : count}
						</div>
					</RouterLink>
				</Link>
			</TooltipTrigger>
			<TooltipContent>{`${statusText} Workspaces`}</TooltipContent>
		</Tooltip>
	);
};

const ValueSeparator: React.FC = () => {
	return (
		<div aria-hidden="true" className="text-content-disabled self-center">
			/
		</div>
	);
};

const HealthIssue: React.FC<React.PropsWithChildren> = ({ children }) => {
	return (
		<div className="flex items-center gap-1">
			<CircleAlertIcon className="size-icon-sm text-border-destructive" />
			{children}
		</div>
	);
};

const formatLastAggregated = (
	stats: DeploymentStats | undefined,
	isLive: boolean,
): string | undefined => {
	if (!stats) {
		return undefined;
	}
	if (!isLive) {
		return "just now";
	}
	return dayjs().to(dayjs(stats.collected_at));
};

const getHealthErrors = (health: HealthcheckReport) => {
	const warnings: string[] = [];
	const sections = [
		"access_url",
		"database",
		"derp",
		"websocket",
		"workspace_proxy",
	] as const;
	const messages: Record<(typeof sections)[number], string> = {
		access_url: "Your access URL may be configured incorrectly.",
		database: "Your database is unhealthy.",
		derp: "We're noticing DERP proxy issues.",
		websocket: "We're noticing websocket issues.",
		workspace_proxy: "We're noticing workspace proxy issues.",
	} as const;

	for (const section of sections) {
		if (health[section].severity === "error" && !health[section].dismissed) {
			warnings.push(messages[section]);
		}
	}

	return warnings;
};

const useRefreshCountdown = (
	stats: DeploymentStats | undefined,
	fetchStats: (() => void) | undefined,
): number => {
	const [countdown, setCountdown] = useState<{
		collectedAt: string;
		secondsLeft: number;
	}>();

	let initialSeconds = 0;
	if (stats && fetchStats) {
		initialSeconds = dayjs(stats.next_update_at).diff(
			stats.collected_at,
			"seconds",
		);
	}

	useEffect(() => {
		if (!stats || !fetchStats) {
			return;
		}

		const collectedAt = stats.collected_at;
		let remaining = initialSeconds;
		let timeoutId: number | undefined;

		const tick = () => {
			remaining -= 1;
			setCountdown({ collectedAt, secondsLeft: remaining });

			if (remaining > 0) {
				timeoutId = window.setTimeout(tick, 1000);
			} else {
				fetchStats();
			}
		};

		timeoutId = window.setTimeout(tick, 1000);
		return () => {
			window.clearTimeout(timeoutId);
		};
	}, [fetchStats, initialSeconds, stats]);

	if (stats && countdown?.collectedAt === stats.collected_at) {
		return countdown.secondsLeft;
	}

	return initialSeconds;
};
