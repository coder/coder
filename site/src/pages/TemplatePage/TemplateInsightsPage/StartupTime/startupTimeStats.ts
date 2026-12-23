import {
	extractFreeText,
	queryToChips,
} from "#/components/Filter/FilterCombobox/filterQuery";
import type { MockTemplateVersion } from "./startupTimeMock";
import {
	OWNER_ORDER,
	STAGE_GROUPS,
	STAGES,
	type StageGroup,
	type StageGroupId,
	type StageId,
	type StageOwner,
	type StageTiming,
	type StartType,
	type WorkspaceStartTiming,
} from "./startupTimeModel";

const HOUR = 60 * 60 * 1000;
const DAY = 24 * HOUR;

export type TimeRange = "24h" | "7d" | "30d";

type TimeRangeDefinition = {
	label: string;
	previousLabel: string;
	bucketMs: number;
};

export const TIME_RANGES: Record<TimeRange, TimeRangeDefinition> = {
	"24h": {
		label: "Last 24 hours",
		previousLabel: "the 24 hours before",
		bucketMs: HOUR,
	},
	"7d": {
		label: "Last 7 days",
		previousLabel: "the 7 days before",
		bucketMs: 6 * HOUR,
	},
	"30d": {
		label: "Last 30 days",
		previousLabel: "the 30 days before",
		bucketMs: DAY,
	},
};

type TimeWindow = { from: number; to: number };

export const timeWindowFor = (range: TimeRange, to: number): TimeWindow => {
	if (range === "24h") {
		return { from: to - DAY, to };
	}
	const start = new Date(to);
	start.setHours(0, 0, 0, 0);
	start.setDate(start.getDate() - (range === "7d" ? 6 : 29));
	return { from: start.getTime(), to };
};

export const previousWindow = (window: TimeWindow): TimeWindow => ({
	from: window.from - (window.to - window.from),
	to: window.from,
});

export const FILTER_KEYS = [
	"user",
	"type",
	"version",
	"preset",
	"status",
	"prebuild",
] as const;

type StartFilters = {
	users: readonly string[];
	types: readonly string[];
	versions: readonly string[];
	presets: readonly string[];
	statuses: readonly string[];
	prebuild: readonly string[];
	text: string;
	includeAutostarts: boolean;
};

export const parseStartFilters = (
	query: string,
	includeAutostarts: boolean,
): StartFilters => {
	const chips = queryToChips(query, FILTER_KEYS, FILTER_KEYS);
	const values = (key: string) =>
		chips
			.filter((chip) => chip.startsWith(`${key}:`))
			.map((chip) => chip.slice(key.length + 1));
	return {
		users: values("user"),
		types: values("type"),
		versions: values("version"),
		presets: values("preset"),
		statuses: values("status"),
		prebuild: values("prebuild"),
		text: extractFreeText(query, FILTER_KEYS).toLowerCase(),
		includeAutostarts,
	};
};

const requestedAtCache = new WeakMap<WorkspaceStartTiming, number>();

export const requestedAt = (start: WorkspaceStartTiming): number => {
	const cached = requestedAtCache.get(start);
	if (cached !== undefined) {
		return cached;
	}
	const parsed = Date.parse(start.requested_at);
	requestedAtCache.set(start, parsed);
	return parsed;
};

const matches = (values: readonly string[], value: string | null) =>
	values.length === 0 || (value !== null && values.includes(value));

export const filterStarts = (
	starts: readonly WorkspaceStartTiming[],
	filters: StartFilters,
	window: TimeWindow,
): WorkspaceStartTiming[] =>
	starts.filter((start) => {
		const at = requestedAt(start);
		if (at < window.from || at >= window.to) {
			return false;
		}
		if (!filters.includeAutostarts && start.initiator === "autostart") {
			return false;
		}
		if (
			!matches(filters.users, start.owner.username) ||
			!matches(filters.types, start.start_type) ||
			!matches(filters.versions, start.template_version_name) ||
			!matches(filters.presets, start.preset_name) ||
			!matches(filters.statuses, start.status) ||
			!matches(filters.prebuild, start.prebuild_outcome)
		) {
			return false;
		}
		if (filters.text) {
			const haystack =
				`${start.workspace_name} ${start.owner.username} ${start.owner.name}`.toLowerCase();
			return haystack.includes(filters.text);
		}
		return true;
	});

const quantile = (sorted: readonly number[], q: number): number | undefined => {
	if (sorted.length === 0) {
		return undefined;
	}
	const position = (sorted.length - 1) * q;
	const lower = Math.floor(position);
	const upper = Math.ceil(position);
	return sorted[lower] + (sorted[upper] - sorted[lower]) * (position - lower);
};

/** Typical is the middle start; slow is the start 1 in 10 are slower than. */
type TypicalAndSlow = { typicalMs?: number; slowMs?: number };

const typicalAndSlow = (values: readonly number[]): TypicalAndSlow => {
	const sorted = [...values].sort((a, b) => a - b);
	return { typicalMs: quantile(sorted, 0.5), slowMs: quantile(sorted, 0.9) };
};

const rowKey = (stage: StageId, name: string | null) =>
	name ? `${stage}:${name}` : stage;

type AttributedRow = {
	key: string;
	stage: StageId;
	name: string | null;
	/** Time this row adds to time to ready, on the critical path. */
	attributedMs: number;
	durationMs: number;
	blocksReady: boolean;
};

const attributionCache = new WeakMap<
	WorkspaceStartTiming,
	Map<string, AttributedRow>
>();

/**
 * Splits a start's time across its stages. Scripts run at the same time, so
 * the time spent waiting on scripts goes to the blocking script that finished
 * last; background scripts add nothing.
 */
const attributeStart = (
	start: WorkspaceStartTiming,
): Map<string, AttributedRow> => {
	const cached = attributionCache.get(start);
	if (cached) {
		return cached;
	}
	let critical: StageTiming | undefined;
	let phaseStart = Number.POSITIVE_INFINITY;
	let phaseEnd = Number.NEGATIVE_INFINITY;
	for (const stage of start.stages) {
		if (stage.stage !== "startup_script" || !stage.blocks_ready) {
			continue;
		}
		phaseStart = Math.min(phaseStart, stage.start_offset_ms);
		const end = stage.start_offset_ms + stage.duration_ms;
		if (end > phaseEnd) {
			phaseEnd = end;
			critical = stage;
		}
	}
	// A start that failed in a script stopped when that script failed, even if
	// other scripts kept running.
	const failedScript = start.stages.find(
		(stage) => stage.stage === "startup_script" && stage.failed,
	);
	if (failedScript) {
		critical = failedScript;
		phaseEnd = failedScript.start_offset_ms + failedScript.duration_ms;
	}

	const rows = new Map<string, AttributedRow>();
	for (const stage of start.stages) {
		const key = rowKey(stage.stage, stage.name);
		const row = rows.get(key) ?? {
			key,
			stage: stage.stage,
			name: stage.name,
			attributedMs: 0,
			durationMs: 0,
			blocksReady: stage.blocks_ready,
		};
		row.durationMs += stage.duration_ms;
		if (stage.stage !== "startup_script") {
			row.attributedMs += stage.duration_ms;
		} else if (stage === critical) {
			row.attributedMs += phaseEnd - phaseStart;
		}
		rows.set(key, row);
	}
	attributionCache.set(start, rows);
	return rows;
};

export const ownerTotals = (
	start: WorkspaceStartTiming,
): Record<StageOwner, number> => {
	const totals: Record<StageOwner, number> = {
		coder: 0,
		customer: 0,
		unknown: 0,
	};
	for (const row of attributeStart(start).values()) {
		totals[STAGES[row.stage].owner] += row.attributedMs;
	}
	return totals;
};

/**
 * Starts whose time counts toward startup times. Failed starts are left out
 * by default, because a start that times out makes startup look slower.
 */
export const timedStarts = (
	starts: readonly WorkspaceStartTiming[],
	includeFailed: boolean,
): WorkspaceStartTiming[] =>
	starts.filter((start) => includeFailed || start.status === "ready");

export type StartupSummary = TypicalAndSlow & {
	total: number;
	ready: number;
	failed: number;
	averageMs?: number;
	ownerAverageMs: Record<StageOwner, number>;
	typeCounts: Record<StartType, number>;
	failuresByGroup: { group: StageGroup; count: number }[];
};

export const summarize = (
	starts: readonly WorkspaceStartTiming[],
	includeFailed: boolean,
): StartupSummary => {
	const timed = timedStarts(starts, includeFailed);
	const ready = starts.filter((start) => start.status === "ready").length;
	const typeCounts: Record<StartType, number> = {
		new: 0,
		restart: 0,
		prebuild_claim: 0,
	};
	const failureCounts = new Map<StageGroupId, number>();
	for (const start of starts) {
		typeCounts[start.start_type]++;
		if (start.failed_stage) {
			const group = STAGES[start.failed_stage].group;
			failureCounts.set(group, (failureCounts.get(group) ?? 0) + 1);
		}
	}

	const ownerSums: Record<StageOwner, number> = {
		coder: 0,
		customer: 0,
		unknown: 0,
	};
	for (const start of timed) {
		const totals = ownerTotals(start);
		for (const owner of OWNER_ORDER) {
			ownerSums[owner] += totals[owner];
		}
	}
	const divisor = Math.max(1, timed.length);
	return {
		...typicalAndSlow(timed.map((start) => start.duration_ms)),
		total: starts.length,
		ready,
		failed: starts.length - ready,
		averageMs:
			timed.length > 0
				? timed.reduce((sum, start) => sum + start.duration_ms, 0) /
					timed.length
				: undefined,
		ownerAverageMs: {
			coder: ownerSums.coder / divisor,
			customer: ownerSums.customer / divisor,
			unknown: ownerSums.unknown / divisor,
		},
		typeCounts,
		failuresByGroup: STAGE_GROUPS.flatMap((group) => {
			const count = failureCounts.get(group.id);
			return count ? [{ group, count }] : [];
		}).sort((a, b) => b.count - a.count),
	};
};

export type BreakdownRow = TypicalAndSlow & {
	key: string;
	stage: StageId;
	label: string;
	owner: StageOwner;
	blocksReady: boolean;
	/** Share of all time to ready across the filtered starts. */
	share: number;
	averageMs: number;
	/** Share of ready starts that ran this stage. */
	seenIn: number;
};

export type BreakdownGroup = TypicalAndSlow & {
	group: StageGroup;
	owners: StageOwner[];
	share: number;
	averageMs: number;
	rows: BreakdownRow[];
};

/** Expects only the starts whose time counts, see `timedStarts`. */
export const breakdown = (
	timed: readonly WorkspaceStartTiming[],
): BreakdownGroup[] => {
	const grandTotal = timed.reduce((sum, start) => sum + start.duration_ms, 0);
	if (timed.length === 0 || grandTotal === 0) {
		return [];
	}

	type RowAccumulator = {
		stage: StageId;
		name: string | null;
		blocksReady: boolean;
		attributedMs: number;
		durations: number[];
	};
	const rows = new Map<string, RowAccumulator>();
	const groupDurations = new Map<StageGroupId, number[]>();
	const groupSums = new Map<StageGroupId, number>();

	for (const start of timed) {
		const perGroup = new Map<StageGroupId, number>();
		for (const row of attributeStart(start).values()) {
			const accumulator = rows.get(row.key) ?? {
				stage: row.stage,
				name: row.name,
				blocksReady: row.blocksReady,
				attributedMs: 0,
				durations: [],
			};
			accumulator.attributedMs += row.attributedMs;
			accumulator.durations.push(row.durationMs);
			rows.set(row.key, accumulator);
			const group = STAGES[row.stage].group;
			perGroup.set(group, (perGroup.get(group) ?? 0) + row.attributedMs);
		}
		for (const [group, ms] of perGroup) {
			if (ms <= 0) {
				continue;
			}
			const durations = groupDurations.get(group) ?? [];
			durations.push(ms);
			groupDurations.set(group, durations);
			groupSums.set(group, (groupSums.get(group) ?? 0) + ms);
		}
	}

	return STAGE_GROUPS.flatMap((group) => {
		const groupRows: BreakdownRow[] = [];
		for (const [key, row] of rows) {
			const definition = STAGES[row.stage];
			if (definition.group !== group.id) {
				continue;
			}
			groupRows.push({
				key,
				stage: row.stage,
				label: row.name ?? definition.label,
				owner: definition.owner,
				blocksReady: row.blocksReady,
				share: row.attributedMs / grandTotal,
				averageMs: row.attributedMs / timed.length,
				seenIn: row.durations.length / timed.length,
				...typicalAndSlow(row.durations),
			});
		}
		if (groupRows.length === 0) {
			return [];
		}
		groupRows.sort(
			(a, b) =>
				Number(b.blocksReady) - Number(a.blocksReady) ||
				b.share - a.share ||
				(b.typicalMs ?? 0) - (a.typicalMs ?? 0),
		);
		const sum = groupSums.get(group.id) ?? 0;
		return [
			{
				group,
				owners: OWNER_ORDER.filter((owner) =>
					groupRows.some((row) => row.owner === owner),
				),
				share: sum / grandTotal,
				averageMs: sum / timed.length,
				rows: groupRows,
				...typicalAndSlow(groupDurations.get(group.id) ?? []),
			},
		];
	});
};

export type TrendBucket = TypicalAndSlow & {
	start: number;
	tick: string;
	title: string;
	count: number;
	coder: number;
	customer: number;
	unknown: number;
	versions: string[];
};

const formatBucket = (start: number, bucketMs: number) => {
	const date = new Date(start);
	if (bucketMs >= DAY) {
		const tick = date.toLocaleDateString("en-US", {
			month: "short",
			day: "numeric",
		});
		return {
			tick,
			title: date.toLocaleDateString("en-US", {
				weekday: "long",
				month: "short",
				day: "numeric",
			}),
		};
	}
	const hour = date.toLocaleTimeString("en-US", { hour: "numeric" });
	if (bucketMs === HOUR) {
		return {
			tick: hour,
			title: `${date.toLocaleDateString("en-US", { weekday: "short", month: "short", day: "numeric" })}, ${hour}`,
		};
	}
	const end = new Date(start + bucketMs).toLocaleTimeString("en-US", {
		hour: "numeric",
	});
	return {
		tick:
			date.getHours() === 0
				? date.toLocaleDateString("en-US", { month: "short", day: "numeric" })
				: "",
		title: `${date.toLocaleDateString("en-US", { weekday: "short", month: "short", day: "numeric" })}, ${hour} to ${end}`,
	};
};

/** Expects only the starts whose time counts, see `timedStarts`. */
export const trend = (
	starts: readonly WorkspaceStartTiming[],
	window: TimeWindow,
	bucketMs: number,
	versions: readonly MockTemplateVersion[],
): TrendBucket[] => {
	const buckets: (TrendBucket & { durations: number[] })[] = [];
	for (let start = window.from; start < window.to; start += bucketMs) {
		buckets.push({
			start,
			...formatBucket(start, bucketMs),
			count: 0,
			coder: 0,
			customer: 0,
			unknown: 0,
			durations: [],
			versions: versions
				.filter(
					(version) =>
						version.pushedAt >= start && version.pushedAt < start + bucketMs,
				)
				.map((version) => version.name),
		});
	}
	for (const start of starts) {
		const bucket =
			buckets[Math.floor((requestedAt(start) - window.from) / bucketMs)];
		if (!bucket) {
			continue;
		}
		const totals = ownerTotals(start);
		bucket.count++;
		bucket.coder += totals.coder;
		bucket.customer += totals.customer;
		bucket.unknown += totals.unknown;
		bucket.durations.push(start.duration_ms);
	}
	return buckets.map(({ durations, ...bucket }) => {
		const divisor = Math.max(1, bucket.count);
		return {
			...bucket,
			coder: bucket.coder / divisor / 1000,
			customer: bucket.customer / divisor / 1000,
			unknown: bucket.unknown / divisor / 1000,
			...typicalAndSlow(durations),
		};
	});
};

export type PrebuildSummary = {
	creations: number;
	eligible: number;
	claimed: number;
	missed: number;
	claimTypicalMs?: number;
	missTypicalMs?: number;
};

export const prebuildSummary = (
	starts: readonly WorkspaceStartTiming[],
	includeFailed: boolean,
): PrebuildSummary => {
	const creations = starts.filter((start) => start.start_type !== "restart");
	const timedDurations = (outcome: "claimed" | "missed") =>
		timedStarts(
			creations.filter((start) => start.prebuild_outcome === outcome),
			includeFailed,
		).map((start) => start.duration_ms);
	return {
		creations: creations.length,
		eligible: creations.filter((start) => start.prebuild_outcome !== null)
			.length,
		claimed: creations.filter((start) => start.prebuild_outcome === "claimed")
			.length,
		missed: creations.filter((start) => start.prebuild_outcome === "missed")
			.length,
		claimTypicalMs: typicalAndSlow(timedDurations("claimed")).typicalMs,
		missTypicalMs: typicalAndSlow(timedDurations("missed")).typicalMs,
	};
};

export type VersionImpact = {
	version: MockTemplateVersion;
	previous: string;
	typicalMs: number;
	previousTypicalMs: number;
	biggestChange?: { label: string; deltaMs: number };
};

/**
 * Compares the newest version with enough starts against the one before it.
 * Expects only the starts whose time counts, see `timedStarts`.
 */
export const versionImpact = (
	timed: readonly WorkspaceStartTiming[],
	versions: readonly MockTemplateVersion[],
): VersionImpact | undefined => {
	const startsByVersion = new Map<string, WorkspaceStartTiming[]>();
	for (const start of timed) {
		const list = startsByVersion.get(start.template_version_name) ?? [];
		list.push(start);
		startsByVersion.set(start.template_version_name, list);
	}
	const candidates = versions.filter(
		(version) => (startsByVersion.get(version.name)?.length ?? 0) >= 10,
	);
	const latest = candidates.at(-1);
	const previous = candidates.at(-2);
	if (!latest || !previous) {
		return undefined;
	}
	const latestStarts = startsByVersion.get(latest.name) ?? [];
	const previousStarts = startsByVersion.get(previous.name) ?? [];
	const latestRows = averageByRow(latestStarts);
	const previousRows = averageByRow(previousStarts);
	let biggestChange: VersionImpact["biggestChange"];
	for (const [key, row] of latestRows) {
		const deltaMs = row.averageMs - (previousRows.get(key)?.averageMs ?? 0);
		if (!biggestChange || deltaMs > biggestChange.deltaMs) {
			biggestChange = { label: row.label, deltaMs };
		}
	}
	return {
		version: latest,
		previous: previous.name,
		typicalMs:
			typicalAndSlow(latestStarts.map((start) => start.duration_ms))
				.typicalMs ?? 0,
		previousTypicalMs:
			typicalAndSlow(previousStarts.map((start) => start.duration_ms))
				.typicalMs ?? 0,
		biggestChange,
	};
};

const averageByRow = (starts: readonly WorkspaceStartTiming[]) => {
	const sums = new Map<string, { label: string; averageMs: number }>();
	for (const start of starts) {
		for (const row of attributeStart(start).values()) {
			const entry = sums.get(row.key) ?? {
				label: `${STAGE_GROUPS.find((group) => group.id === STAGES[row.stage].group)?.label ?? "Other"}: ${row.name ?? STAGES[row.stage].label}`,
				averageMs: 0,
			};
			entry.averageMs += row.attributedMs / starts.length;
			sums.set(row.key, entry);
		}
	}
	return sums;
};

export type VersionRow = {
	version: MockTemplateVersion;
	latest: boolean;
	count: number;
	typicalMs?: number;
};

/**
 * One row per template version, newest first. Expects the starts that match
 * every filter except the version, so each row shows what picking it shows.
 */
export const versionRows = (
	starts: readonly WorkspaceStartTiming[],
	versions: readonly MockTemplateVersion[],
	includeFailed: boolean,
): VersionRow[] =>
	[...versions].reverse().map((version, index) => {
		const ofVersion = starts.filter(
			(start) => start.template_version_name === version.name,
		);
		return {
			version,
			latest: index === 0,
			count: ofVersion.length,
			typicalMs: typicalAndSlow(
				timedStarts(ofVersion, includeFailed).map((start) => start.duration_ms),
			).typicalMs,
		};
	});

export type QueueHotspot = {
	start: number;
	averageMs: number;
	count: number;
};

/** The calendar hour where people waited longest for a provisioner. */
export const queueHotspot = (
	starts: readonly WorkspaceStartTiming[],
): QueueHotspot | undefined => {
	const hours = new Map<number, { sum: number; count: number }>();
	for (const start of starts) {
		const queue = start.stages.find((stage) => stage.stage === "queue");
		if (!queue) {
			continue;
		}
		const hour = Math.floor(requestedAt(start) / HOUR) * HOUR;
		const entry = hours.get(hour) ?? { sum: 0, count: 0 };
		entry.sum += queue.duration_ms;
		entry.count++;
		hours.set(hour, entry);
	}
	let hotspot: QueueHotspot | undefined;
	for (const [start, entry] of hours) {
		if (entry.count < 4) {
			continue;
		}
		const averageMs = entry.sum / entry.count;
		if (!hotspot || averageMs > hotspot.averageMs) {
			hotspot = { start, averageMs, count: entry.count };
		}
	}
	return hotspot && hotspot.averageMs >= 10_000 ? hotspot : undefined;
};

/** Short relative time, for example "4h ago" or "6d ago". */
export const formatAgo = (at: number, now: number): string => {
	const ms = Math.max(0, now - at);
	if (ms < HOUR) {
		return `${Math.max(1, Math.round(ms / 60_000))}m ago`;
	}
	if (ms < DAY) {
		return `${Math.round(ms / HOUR)}h ago`;
	}
	return `${Math.round(ms / DAY)}d ago`;
};

/** Formats milliseconds for people: 0.4s, 12s, 1m 32s, 1h 05m. */
export const formatDuration = (ms: number | undefined): string => {
	if (ms === undefined || !Number.isFinite(ms)) {
		return "N/A";
	}
	const seconds = ms / 1000;
	if (seconds < 10) {
		return `${seconds.toFixed(1)}s`;
	}
	if (seconds < 60) {
		return `${Math.round(seconds)}s`;
	}
	const totalSeconds = Math.round(seconds);
	const hours = Math.floor(totalSeconds / 3600);
	const minutes = Math.floor((totalSeconds % 3600) / 60);
	const rest = totalSeconds % 60;
	if (hours > 0) {
		return `${hours}h ${String(minutes).padStart(2, "0")}m`;
	}
	return `${minutes}m ${String(rest).padStart(2, "0")}s`;
};

export const formatShare = (share: number): string => {
	if (!Number.isFinite(share) || share <= 0) {
		return "0%";
	}
	if (share < 0.01) {
		return "<1%";
	}
	return `${Math.round(share * 100)}%`;
};

/** Plain-language comparison, for example "18% slower than the 7 days before". */
export const describeChange = (
	currentMs: number | undefined,
	previousMs: number | undefined,
	previousLabel: string,
): { text: string; direction: "slower" | "faster" | "same" } | undefined => {
	if (currentMs === undefined || previousMs === undefined || previousMs <= 0) {
		return undefined;
	}
	const change = (currentMs - previousMs) / previousMs;
	if (Math.abs(change) < 0.03) {
		return { text: `About the same as ${previousLabel}`, direction: "same" };
	}
	const direction = change > 0 ? "slower" : "faster";
	return {
		text: `${Math.round(Math.abs(change) * 100)}% ${direction} than ${previousLabel}`,
		direction,
	};
};
