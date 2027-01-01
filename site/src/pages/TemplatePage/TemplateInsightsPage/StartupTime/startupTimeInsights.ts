import type { MockStartupDataset } from "./startupTimeMock";
import type { WorkspaceStartTiming } from "./startupTimeModel";
import {
	cellOf,
	type FailureCause,
	failureCauses,
	formatAgo,
	formatDuration,
	formatShare,
	formatSlot,
	type PrebuildSummary,
	type QueueHotspot,
	requestedAt,
	type StartupSummary,
	type VersionImpact,
} from "./startupTimeStats";

/**
 * PoC: turns the computed stats into "needs your attention" items and
 * suggested fixes. Fixed rules stand in for Coder's ambient AI, so every
 * number in a suggestion comes from the same start records as the charts.
 */

export type IssueId = "version" | "failures" | "prebuilds" | "queue";

export type Slot = { day: number; hour: number };

export type EvidenceLink =
	| { kind: "filter"; label: string; token: string }
	| { kind: "slot"; label: string; slot: Slot }
	| { kind: "section"; label: string; section: "breakdown" | "starts" };

type DiffLine = { kind: "context" | "remove" | "add"; text: string };

type SuggestionOption = {
	title: string;
	detail: string;
	recommended?: boolean;
};

export type Suggestion = {
	headline: string;
	impact: string;
	options: SuggestionOption[];
	facts: { label: string; value: string }[];
	change: { file: string; lines: DiffLine[] };
	basedOn: EvidenceLink[];
	guardrail: string;
};

export type AttentionItem = {
	id: IssueId;
	tone: "warning" | "error";
	title: string;
	detail: string;
	when: string;
	chips: string[];
	link: EvidenceLink;
	suggestion?: Suggestion;
};

type InsightInput = {
	dataset: MockStartupDataset;
	starts: readonly WorkspaceStartTiming[];
	summary: StartupSummary;
	prebuilds: PrebuildSummary;
	/** Compared over the last 30 days, so a new version has enough starts. */
	versionImpact: VersionImpact | undefined;
	queueHotspot: QueueHotspot | undefined;
	includeFailed: boolean;
};

const slug = (value: string) =>
	value
		.toLowerCase()
		.replace(/[^a-z0-9]+/g, "_")
		.replace(/^_|_$/g, "");

const scriptDiff = (script: string): Suggestion["change"] => ({
	file: "main.tf",
	lines: [
		{ kind: "context", text: `resource "coder_script" "${slug(script)}" {` },
		{ kind: "context", text: `  display_name       = "${script}"` },
		{ kind: "context", text: "  run_on_start       = true" },
		{ kind: "remove", text: "  start_blocks_login = true" },
		{ kind: "add", text: "  start_blocks_login = false" },
		{ kind: "context", text: "}" },
	],
});

const lastAt = (starts: readonly WorkspaceStartTiming[]) =>
	starts.reduce((latest, start) => Math.max(latest, requestedAt(start)), 0);

const versionItem = (
	{ dataset, versionImpact, summary, includeFailed }: InsightInput,
	causes: readonly FailureCause[],
): AttentionItem | undefined => {
	if (!versionImpact) {
		return undefined;
	}
	const deltaMs = versionImpact.typicalMs - versionImpact.previousTypicalMs;
	if (deltaMs < 5_000) {
		return undefined;
	}
	const { version, previous, biggestChange } = versionImpact;
	const script =
		biggestChange?.stage === "startup_script" && biggestChange.deltaMs > 1_000
			? biggestChange.name
			: null;
	const scriptFailures = script
		? (causes.find(
				(cause) => cause.stage === "startup_script" && cause.name === script,
			)?.count ?? 0)
		: 0;

	return {
		id: "version",
		tone: "warning",
		title: `${version.name} made a typical start ${formatDuration(deltaMs)} slower`,
		detail: version.change,
		when: formatAgo(version.pushedAt, dataset.generatedAt),
		chips: [
			`${formatDuration(versionImpact.previousTypicalMs)} on ${previous}`,
			`${formatDuration(versionImpact.typicalMs)} on ${version.name}`,
		],
		link: {
			kind: "filter",
			label: `Show ${version.name} starts`,
			token: `version:${version.name}`,
		},
		suggestion:
			script && biggestChange
				? {
						headline: `Run ${script} in the background`,
						impact: `Saves about ${formatDuration(biggestChange.deltaMs)} on an average start`,
						options: [
							{
								title: "Run it in the background",
								detail:
									"People can log in while the cache warms up. Their first build may be a little slower.",
								recommended: true,
							},
							{
								title: `Roll back to ${previous}`,
								detail: "Fastest fix, but everyone loses the warm build cache.",
							},
						],
						facts: [
							{
								label: "What changes",
								value: "The script stops blocking login",
							},
							{
								label: "Who does it",
								value: "A template admin, in a new version",
							},
							...(scriptFailures > 0
								? [
										{
											label: "Also fixes",
											value: `${scriptFailures} of ${summary.failed} failed starts`,
										},
									]
								: []),
							{ label: "Easy to undo", value: `Push ${version.name} again` },
						],
						change: scriptDiff(script),
						basedOn: [
							{
								kind: "filter",
								label: `${versionImpact.startCount} ${includeFailed ? "starts" : "ready starts"} on ${version.name} in the last 30 days`,
								token: `version:${version.name}`,
							},
							{
								kind: "filter",
								label: `${versionImpact.previousStartCount} on ${previous}`,
								token: `version:${previous}`,
							},
							{
								kind: "section",
								label: "Where the time goes",
								section: "breakdown",
							},
						],
						guardrail:
							"Warn me when a new version adds 20s or more to a typical start",
					}
				: undefined,
	};
};

const failuresItem = (
	{ dataset, starts, summary }: InsightInput,
	causes: readonly FailureCause[],
): AttentionItem | undefined => {
	if (summary.failed === 0) {
		return undefined;
	}
	const failed = starts.filter((start) => start.status === "failed");
	const top = causes[0];
	const topGroup = summary.failuresByGroup[0];
	const script = top?.stage === "startup_script" ? top.name : null;

	return {
		id: "failures",
		tone: "error",
		title: `${summary.failed} ${summary.failed === 1 ? "start" : "starts"} failed`,
		detail: top
			? `Most common: ${top.error}`
			: "Starts that never became ready.",
		when: formatAgo(lastAt(failed), dataset.generatedAt),
		chips: [
			`${formatShare(summary.failed / Math.max(1, summary.total))} of starts`,
			...(topGroup ? [`Most in ${topGroup.group.label.toLowerCase()}`] : []),
		],
		link: {
			kind: "filter",
			label: "Show failed starts",
			token: "status:failed",
		},
		suggestion:
			script && top
				? {
						headline: `Stop ${script} from blocking login when it fails`,
						impact: `${top.count} of ${summary.failed} failed starts would have let people in`,
						options: [
							{
								title: "Run it in the background",
								detail:
									"A failure then shows as a warning on the workspace, and people can still log in.",
								recommended: true,
							},
							{
								title: "Read the script logs first",
								detail:
									"Open the failed starts and check why the script exits before you change the template.",
							},
						],
						facts: [
							{ label: "Error", value: top.error },
							{
								label: "What changes",
								value: "The script stops blocking login",
							},
							{
								label: "Who does it",
								value: "A template admin, in a new version",
							},
							{
								label: "Easy to undo",
								value: "Push the previous version again",
							},
						],
						change: scriptDiff(script),
						basedOn: [
							{
								kind: "filter",
								label: `${summary.failed} failed starts`,
								token: "status:failed",
							},
							{
								kind: "section",
								label: "Individual starts",
								section: "starts",
							},
						],
						guardrail: "Warn me when more than 5% of starts fail",
					}
				: undefined,
	};
};

const prebuildsItem = ({
	dataset,
	starts,
	prebuilds,
}: InsightInput): AttentionItem | undefined => {
	const preset = dataset.presets.find((item) => item.prebuildInstances > 0);
	if (!preset || prebuilds.missed === 0) {
		return undefined;
	}
	const missed = starts.filter((start) => start.prebuild_outcome === "missed");
	const hours = missed.map((start) => cellOf(start).hour);
	const fromHour = Math.max(0, Math.min(...hours) - 1);
	const toHour = Math.max(...hours);
	const instances = preset.prebuildInstances;
	const target = instances * 2;
	const savedMs = Math.max(
		0,
		(prebuilds.missTypicalMs ?? 0) - (prebuilds.claimTypicalMs ?? 0),
	);

	return {
		id: "prebuilds",
		tone: "warning",
		title: `${prebuilds.missed} ${prebuilds.missed === 1 ? "person" : "people"} found the prebuild pool empty`,
		detail: "They waited for a full build instead of a ready workspace.",
		when: formatAgo(lastAt(missed), dataset.generatedAt),
		chips: [
			`${preset.name} preset`,
			`${formatDuration(prebuilds.missTypicalMs)} instead of ${formatDuration(prebuilds.claimTypicalMs)}`,
		],
		link: {
			kind: "filter",
			label: "Show missed claims",
			token: "prebuild:missed",
		},
		suggestion: {
			headline: `Grow the ${preset.name} pool before busy hours`,
			impact: `${prebuilds.missed} ${prebuilds.missed === 1 ? "person" : "people"} would have saved about ${formatDuration(savedMs)} each`,
			options: [
				{
					title: "Add a prebuild schedule",
					detail: `Keep ${target} prebuilds on weekday mornings and ${instances} the rest of the time.`,
					recommended: true,
				},
				{
					title: `Keep ${target} prebuilds all the time`,
					detail: `Simplest, but ${target - instances} more workspaces sit idle around the clock.`,
				},
			],
			facts: [
				{
					label: "What changes",
					value: `A schedule on the ${preset.name} preset`,
				},
				{
					label: "Cost",
					value: `Up to ${target - instances} more idle workspaces in busy hours`,
				},
				{ label: "Who does it", value: "A template admin, in a new version" },
				{ label: "Easy to undo", value: "Remove the schedule and push again" },
			],
			change: {
				file: "main.tf",
				lines: [
					{
						kind: "context",
						text: `data "coder_workspace_preset" "${slug(preset.name)}" {`,
					},
					{ kind: "context", text: "  prebuilds {" },
					{ kind: "context", text: `    instances = ${instances}` },
					{ kind: "add", text: "    scheduling {" },
					{
						kind: "add",
						text: `      timezone = "${Intl.DateTimeFormat().resolvedOptions().timeZone}"`,
					},
					{ kind: "add", text: "      schedule {" },
					{
						kind: "add",
						text: `        cron      = "* ${fromHour}-${toHour} * * 1-5"`,
					},
					{ kind: "add", text: `        instances = ${target}` },
					{ kind: "add", text: "      }" },
					{ kind: "add", text: "    }" },
					{ kind: "context", text: "  }" },
					{ kind: "context", text: "}" },
				],
			},
			basedOn: [
				{
					kind: "filter",
					label: `${prebuilds.missed} missed claims`,
					token: "prebuild:missed",
				},
				{
					kind: "filter",
					label: `${prebuilds.claimed} claimed prebuilds`,
					token: "prebuild:claimed",
				},
			],
			guardrail: "Warn me when 3 or more people miss a prebuild in a day",
		},
	};
};

const queueItem = ({
	dataset,
	queueHotspot,
}: InsightInput): AttentionItem | undefined => {
	if (!queueHotspot) {
		return undefined;
	}
	const date = new Date(queueHotspot.start);
	const slot: Slot = { day: (date.getDay() + 6) % 7, hour: date.getHours() };
	const daemons = dataset.provisionerDaemons;

	return {
		id: "queue",
		tone: "warning",
		title: `People waited ${formatDuration(queueHotspot.averageMs)} for a free provisioner`,
		detail: `${queueHotspot.count} starts asked for a build in the same hour.`,
		when: formatSlot(slot.day, slot.hour),
		chips: [`${queueHotspot.count} starts`, `${daemons} provisioners`],
		link: { kind: "slot", label: "Show on the heatmap", slot },
		suggestion: {
			headline: "Add a provisioner for the morning rush",
			impact: `Saves up to ${formatDuration(queueHotspot.averageMs)} for ${queueHotspot.count} starts in the busiest hour`,
			options: [
				{
					title: `Run ${daemons + 1} provisioners instead of ${daemons}`,
					detail: "Builds stop waiting in line when many people start at once.",
					recommended: true,
				},
				{
					title: "Move autostarts earlier",
					detail:
						"Scheduled starts finish before people arrive, so they don't compete for provisioners.",
				},
			],
			facts: [
				{
					label: "What changes",
					value: `${daemons + 1} provisioner daemons instead of ${daemons}`,
				},
				{ label: "Cost", value: "A little more CPU and memory for Coder" },
				{ label: "Who does it", value: "The platform team" },
				{ label: "Easy to undo", value: "Set it back and restart Coder" },
			],
			change: {
				file: "values.yaml",
				lines: [
					{ kind: "context", text: "coder:" },
					{ kind: "context", text: "  env:" },
					{ kind: "context", text: "    - name: CODER_PROVISIONER_DAEMONS" },
					{ kind: "remove", text: `      value: "${daemons}"` },
					{ kind: "add", text: `      value: "${daemons + 1}"` },
				],
			},
			basedOn: [
				{
					kind: "slot",
					label: `${queueHotspot.count} starts at ${formatSlot(slot.day, slot.hour)}`,
					slot,
				},
			],
			guardrail: "Warn me when people wait more than 30s for a provisioner",
		},
	};
};

/** Things worth an admin's attention, most important first. */
export const attentionItems = (input: InsightInput): AttentionItem[] => {
	const causes = failureCauses(input.starts);
	return [
		versionItem(input, causes),
		failuresItem(input, causes),
		prebuildsItem(input),
		queueItem(input),
	].filter((item): item is AttentionItem => item !== undefined);
};
