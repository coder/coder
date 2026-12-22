import sortBy from "lodash/sortBy";
import uniqBy from "lodash/uniqBy";
import { useState } from "react";
import type {
	AgentConnectionTiming,
	AgentScriptTiming,
	ProvisionerTiming,
} from "#/api/typesGenerated";
import { ChevronDownIcon } from "#/components/AnimatedIcons/ChevronDown";
import { Button } from "#/components/Button/Button";
import {
	Collapsible,
	CollapsibleContent,
	CollapsibleTrigger,
} from "#/components/Collapsible/Collapsible";
import { Skeleton } from "#/components/Skeleton/Skeleton";
import {
	calcDuration,
	formatTime,
	mergeTimeRanges,
	type TimeRange,
} from "./Chart/utils";
import {
	isCoderResource,
	isStageBoundary,
	ResourcesChart,
} from "./ResourcesChart";
import { ScriptsChart } from "./ScriptsChart";
import {
	agentStages,
	provisioningStages,
	type Stage,
	StagesChart,
} from "./StagesChart";

type TimingView =
	| { name: "default" }
	| {
			name: "detailed";
			stage: Stage;
			filter: string;
	  };

type WorkspaceTimingsProps = {
	defaultIsOpen?: boolean;
	provisionerTimings: readonly ProvisionerTiming[] | undefined;
	agentScriptTimings: readonly AgentScriptTiming[] | undefined;
	agentConnectionTimings: readonly AgentConnectionTiming[] | undefined;
};

export const WorkspaceTimings: React.FC<WorkspaceTimingsProps> = ({
	provisionerTimings = [],
	agentScriptTimings = [],
	agentConnectionTimings = [],
	defaultIsOpen = false,
}) => {
	const [view, setView] = useState<TimingView>({ name: "default" });
	const [isOpen, setIsOpen] = useState(defaultIsOpen);

	// If any of the timings are empty, we are still loading the data. They can be
	// filled in different moments.
	const isLoading = [
		provisionerTimings,
		agentConnectionTimings,
		// agentScriptTimings might be an empty array if there are no scripts to run.
		// Only provisionerTimings and agentConnectionTimings are guaranteed to have
		// at least one entry.
	].some((t) => t.length === 0);

	// Scripts also run at stop and on a cron schedule, which can be hours after
	// the build. Only the runs at start are part of the build.
	const startScriptTimings = agentScriptTimings.filter(
		(t) => t.stage === "start",
	);

	// This is a workaround to deal with the BE returning multiple timings for a
	// single agent script when it should return only one. Reference:
	// https://github.com/coder/coder/issues/15413#issuecomment-2493663571
	const uniqScriptTimings = sortBy(
		uniqBy(
			sortBy(startScriptTimings, (t) => t.started_at).reverse(),
			(t) => `${t.workspace_agent_id}:${t.display_name}`,
		),
		(t) => t.started_at,
	);

	// Combine agent timings for filtering by agent ID.
	const agentTimings = [...agentConnectionTimings, ...uniqScriptTimings];

	// Each agent connection timing is a stage in the timeline to make it easier
	// to users to see the timing for connection and the other scripts.
	const agents = uniqBy(agentConnectionTimings, (t) => t.workspace_agent_id);

	const stages = [
		...provisioningStages,
		...agents.flatMap((agent) =>
			agentStages(
				`agent (${agent.workspace_agent_name})`,
				agent.workspace_agent_id,
			),
		),
	];

	const displayProvisioningTime = () => {
		const allTimings = [...provisionerTimings, ...agentTimings];
		const totalRange = mergeTimeRanges(allTimings.map(toTimeRange));
		const totalDuration = calcDuration(totalRange);
		return formatTime(totalDuration);
	};

	return (
		<Collapsible
			open={isOpen}
			onOpenChange={setIsOpen}
			className="rounded-lg border bg-surface-primary"
		>
			<div className="flex items-center justify-between px-4 py-1.5 relative">
				<CollapsibleTrigger asChild>
					<Button
						disabled={isLoading}
						variant="subtle"
						className="after:content-[''] after:absolute after:inset-0"
					>
						<ChevronDownIcon open={isOpen} />
						<span>Build timeline</span>
					</Button>
				</CollapsibleTrigger>
				<span className="ml-auto text-sm text-content-secondary pr-2">
					{isLoading ? (
						<Skeleton variant="text" width={40} height={16} />
					) : (
						displayProvisioningTime()
					)}
				</span>
			</div>
			{!isLoading && (
				<CollapsibleContent>
					<div
						className="border-t flex flex-col"
						style={{
							height: "var(--collapse-body-height, 420px)",
						}}
					>
						{view.name === "default" && (
							<StagesChart
								timings={stages.map((s) => {
									const stageTimings = s.agentId
										? agentTimings.filter(
												(t) =>
													t.stage === s.name &&
													t.workspace_agent_id === s.agentId,
											)
										: provisionerTimings.filter((t) => t.stage === s.name);
									const stageRange =
										stageTimings.length === 0
											? undefined
											: mergeTimeRanges(stageTimings.map(toTimeRange));

									// Prevent users from inspecting internal coder resources in
									// provisioner timings because they were not useful to the
									// user and would add noise.
									const visibleResources = stageTimings.filter((t) => {
										const isProvisionerTiming = "resource" in t;

										// StageBoundaries are being drawn on the total timeline.
										// Do not show them as discrete resources inside the stage view.
										if (isProvisionerTiming && isStageBoundary(t.resource)) {
											return false;
										}

										return isProvisionerTiming
											? !isCoderResource(t.resource)
											: true;
									});

									return {
										stage: s,
										range: stageRange,
										visibleResources: visibleResources.length,
										error: stageTimings.some(
											(t) => "status" in t && t.status === "exit_failure",
										),
									};
								})}
								onSelectStage={(stage) => {
									setView({
										stage,
										name: "detailed",
										filter: "",
									});
								}}
							/>
						)}
						{view.name === "detailed" && (
							<>
								{view.stage.section === "provisioning" && (
									<ResourcesChart
										timings={provisionerTimings
											.filter((t) => t.stage === view.stage.name)
											.map((t) => ({
												range: toTimeRange(t),
												name: t.resource,
												source: t.source,
												action: t.action,
											}))}
										stage={view.stage}
										onBack={() => {
											setView({ name: "default" });
										}}
									/>
								)}

								{view.stage.name === "start" && (
									<ScriptsChart
										timings={uniqScriptTimings
											.filter(
												(t) => t.workspace_agent_id === view.stage.agentId,
											)
											.map((t) => {
												return {
													range: toTimeRange(t),
													name: t.display_name,
													status: t.status,
													exitCode: t.exit_code,
												};
											})}
										stage={view.stage}
										onBack={() => {
											setView({ name: "default" });
										}}
									/>
								)}
							</>
						)}
					</div>
				</CollapsibleContent>
			)}
		</Collapsible>
	);
};

const toTimeRange = (timing: {
	started_at: string;
	ended_at: string;
}): TimeRange => {
	return {
		startedAt: new Date(timing.started_at),
		endedAt: new Date(timing.ended_at),
	};
};
