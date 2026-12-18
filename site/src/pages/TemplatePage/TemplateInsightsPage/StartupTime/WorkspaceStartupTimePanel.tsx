import { cn } from "cn";
import {
	CircleDotIcon,
	GitCommitHorizontalIcon,
	MapPinIcon,
	PlayIcon,
	UserIcon,
	ZapIcon,
} from "lucide-react";
import { useId, useMemo, useState } from "react";
import { useQuery } from "react-query";
import { useSearchParams } from "react-router";
import type { Template } from "#/api/typesGenerated";
import { Avatar } from "#/components/Avatar/Avatar";
import { Badge } from "#/components/Badge/Badge";
import { Button } from "#/components/Button/Button";
import { FilterCombobox } from "#/components/Filter/FilterCombobox/FilterCombobox";
import {
	composeFilterQuery,
	extractFreeText,
	filterOptionsByText,
	queryToChips,
} from "#/components/Filter/FilterCombobox/filterQuery";
import type {
	FilterCategory,
	FilterOption,
} from "#/components/Filter/FilterCombobox/types";
import { Loader } from "#/components/Loader/Loader";
import { Switch } from "#/components/Switch/Switch";
import { StageBreakdownTable } from "./StageBreakdownTable";
import { StartTimelineDialog } from "./StartTimelineDialog";
import { StartupAttention } from "./StartupAttention";
import { StartupHeatmap } from "./StartupHeatmap";
import { StartupSuggestion } from "./StartupSuggestion";
import {
	OwnerSplit,
	StartTypeList,
	StartupSummaryCards,
} from "./StartupSummary";
import { Eyebrow } from "./StartupTimeParts";
import { StartupTrendChart } from "./StartupTrendChart";
import {
	attentionItems,
	type EvidenceLink,
	type IssueId,
	type Slot,
} from "./startupTimeInsights";
import {
	generateMockStartupDataset,
	type MockStartupDataset,
} from "./startupTimeMock";
import {
	START_TYPE_LABELS,
	type StartType,
	type WorkspaceStartTiming,
} from "./startupTimeModel";
import {
	breakdown,
	cellOf,
	FILTER_KEYS,
	filterStarts,
	formatDuration,
	formatSlot,
	type HeatmapMetric,
	parseStartFilters,
	prebuildSummary,
	presetRows,
	previousWindow,
	queueHotspot,
	startTypeRows,
	summarize,
	TIME_RANGES,
	type TimeRange,
	tileSeries,
	timedStarts,
	timeWindowFor,
	trend,
	versionImpact,
	versionRows,
	weeklyHeatmap,
} from "./startupTimeStats";
import { TemplateVersionMenu } from "./TemplateVersionMenu";
import { WorkspaceStartsTable } from "./WorkspaceStartsTable";

const RANGE_PARAM = "startup_range";
const FILTER_PARAM = "startup_filter";
const AUTOSTARTS_PARAM = "startup_autostarts";
const FAILED_PARAM = "startup_failed";
const NOTES_PARAM = "startup_notes";
const METRIC_PARAM = "startup_metric";

const RANGE_ORDER: readonly TimeRange[] = ["24h", "7d", "30d"];
const START_TYPES: readonly StartType[] = ["restart", "new", "prebuild_claim"];
const METRICS: readonly HeatmapMetric[] = [
	"typical",
	"slow",
	"starts",
	"failed",
];

const SECTION_IDS = {
	explore: "startup-time-explore",
	heatmap: "startup-time-heatmap",
	breakdown: "startup-time-breakdown",
	starts: "startup-time-starts",
} as const;

/** PoC: stands in for a future workspace start timings endpoint. */
const workspaceStartupTimesQuery = (seed: string, hour: Date) => ({
	queryKey: ["insights", "workspaceStartupTimes", seed, hour.getTime()],
	queryFn: async () => generateMockStartupDataset(seed, hour),
	staleTime: Number.POSITIVE_INFINITY,
});

const parseRange = (value: string | null): TimeRange =>
	RANGE_ORDER.find((range) => range === value) ?? "7d";

const parseMetric = (value: string | null): HeatmapMetric =>
	METRICS.find((metric) => metric === value) ?? "typical";

const scrollToSection = (id: string) => {
	window.requestAnimationFrame(() => {
		document
			.getElementById(id)
			?.scrollIntoView({ behavior: "smooth", block: "start" });
	});
};

type WorkspaceStartupTimePanelProps = {
	template: Template;
	now?: Date;
};

export const WorkspaceStartupTimePanel: React.FC<
	WorkspaceStartupTimePanelProps
> = ({ template, now = new Date() }) => {
	const hour = new Date(now);
	hour.setMinutes(0, 0, 0);
	const datasetQuery = useQuery(
		workspaceStartupTimesQuery(
			`${template.organization_name}/${template.name}`,
			hour,
		),
	);
	const headingId = useId();

	return (
		<section
			aria-labelledby={headingId}
			className="mb-10 flex flex-col gap-6 border-0 border-b border-solid border-border pb-10"
		>
			<header className="flex flex-col gap-3">
				<Eyebrow>Startup time</Eyebrow>
				<div className="flex flex-wrap items-center gap-3">
					<h2
						id={headingId}
						className="m-0 text-2xl font-normal tracking-tight text-content-primary"
					>
						Workspace startup time
					</h2>
					<Badge size="sm" variant="warning">
						Proof of concept with sample data
					</Badge>
				</div>
				<p className="m-0 max-w-3xl text-sm text-content-secondary">
					What needs you comes first, then the numbers to decide. Startup time
					is how long people wait from starting a workspace until it is ready:
					the Coder agent connected and every startup script that blocks login
					finished.
				</p>
			</header>
			{datasetQuery.data ? (
				<StartupTimeContent dataset={datasetQuery.data} template={template} />
			) : datasetQuery.error ? (
				<div className="text-sm text-content-destructive">
					Unable to load workspace start timings.
				</div>
			) : (
				<Loader className="min-h-80" />
			)}
		</section>
	);
};

type StartupTimeContentProps = {
	dataset: MockStartupDataset;
	template: Template;
};

const StartupTimeContent: React.FC<StartupTimeContentProps> = ({
	dataset,
	template,
}) => {
	const [searchParams, setSearchParams] = useSearchParams();
	const [selectedStart, setSelectedStart] = useState<WorkspaceStartTiming>();
	const [selectedIssue, setSelectedIssue] = useState<IssueId>();
	const [slot, setSlot] = useState<Slot>();
	const range = parseRange(searchParams.get(RANGE_PARAM));
	const query = searchParams.get(FILTER_PARAM) ?? "";
	const includeAutostarts = searchParams.get(AUTOSTARTS_PARAM) === "true";
	const includeFailed = searchParams.get(FAILED_PARAM) === "true";
	const showEngineeringNotes = searchParams.get(NOTES_PARAM) === "true";
	const metric = parseMetric(searchParams.get(METRIC_PARAM));
	const chips = queryToChips(query, FILTER_KEYS, FILTER_KEYS);

	const setParam = (key: string, value: string | null) => {
		const next = new URLSearchParams(searchParams);
		if (value) {
			next.set(key, value);
		} else {
			next.delete(key);
		}
		setSearchParams(next, { replace: true, preventScrollReset: true });
	};
	const setFilterChips = (nextChips: readonly string[]) => {
		setParam(
			FILTER_PARAM,
			composeFilterQuery(
				[...nextChips],
				FILTER_KEYS,
				extractFreeText(query, FILTER_KEYS),
				FILTER_KEYS,
			) || null,
		);
	};
	const addFilter = (token: string) => {
		if (!chips.includes(token)) {
			setFilterChips([...chips, token]);
		}
	};
	const toggleFilter = (token: string) => {
		setFilterChips(
			chips.includes(token)
				? chips.filter((chip) => chip !== token)
				: [...chips, token],
		);
	};
	const setVersionFilter = (version: string | undefined) => {
		const others = chips.filter((chip) => !chip.startsWith("version:"));
		setFilterChips(version ? [...others, `version:${version}`] : others);
	};

	const setMetric = (value: HeatmapMetric) =>
		setParam(METRIC_PARAM, value === "typical" ? null : value);

	const onEvidence = (link: EvidenceLink) => {
		switch (link.kind) {
			case "filter":
				addFilter(link.token);
				scrollToSection(SECTION_IDS.explore);
				return;
			case "slot":
				setSlot(link.slot);
				scrollToSection(SECTION_IDS.heatmap);
				return;
			case "section":
				scrollToSection(SECTION_IDS[link.section]);
				return;
		}
	};

	// Attention items follow the time range and the toggles, but not the
	// filter, so they stay put while someone digs into one of them.
	const items = useMemo(() => {
		const window = timeWindowFor(range, dataset.generatedAt);
		const baseFilters = parseStartFilters("", includeAutostarts);
		const starts = filterStarts(dataset.starts, baseFilters, window);
		return attentionItems({
			dataset,
			starts,
			summary: summarize(starts, includeFailed),
			prebuilds: prebuildSummary(starts, includeFailed),
			versionImpact: versionImpact(
				timedStarts(
					filterStarts(
						dataset.starts,
						baseFilters,
						timeWindowFor("30d", dataset.generatedAt),
					),
					includeFailed,
				),
				dataset.versions,
			),
			queueHotspot: queueHotspot(starts),
			includeFailed,
		});
	}, [dataset, range, includeAutostarts, includeFailed]);
	const activeIssue =
		items.find((item) => item.id === selectedIssue && item.suggestion) ??
		items.find((item) => item.suggestion);

	const view = useMemo(() => {
		const filters = parseStartFilters(query, includeAutostarts);
		const window = timeWindowFor(range, dataset.generatedAt);
		const starts = filterStarts(dataset.starts, filters, window);
		const previous = filterStarts(
			dataset.starts,
			filters,
			previousWindow(window),
		);
		const excludedAutostarts = includeAutostarts
			? 0
			: filterStarts(
					dataset.starts,
					{ ...filters, includeAutostarts: true },
					window,
				).length - starts.length;
		const timed = timedStarts(starts, includeFailed);
		return {
			starts,
			summary: summarize(starts, includeFailed),
			previousSummary: summarize(previous, includeFailed),
			groups: breakdown(timed),
			buckets: trend(
				timed,
				window,
				TIME_RANGES[range].bucketMs,
				dataset.versions,
			),
			heatmap: weeklyHeatmap(starts, includeFailed),
			series: tileSeries(
				starts,
				includeFailed,
				window,
				TIME_RANGES[range].bucketMs,
			),
			typeRows: startTypeRows(starts, includeFailed),
			presetRows: presetRows(starts, includeFailed),
			versionRows: versionRows(
				filterStarts(dataset.starts, { ...filters, versions: [] }, window),
				dataset.versions,
				includeFailed,
			),
			selectedVersions: filters.versions,
			excludedAutostarts,
		};
	}, [dataset, query, range, includeAutostarts, includeFailed]);

	const categories = useMemo(
		() => filterCategories(dataset, template.id),
		[dataset, template.id],
	);

	const tableStarts = slot
		? view.starts.filter((start) => {
				const cell = cellOf(start);
				return cell.day === slot.day && cell.hour === slot.hour;
			})
		: view.starts;
	const headline: Record<HeatmapMetric, string> = {
		typical: formatDuration(view.summary.typicalMs),
		slow: formatDuration(view.summary.slowMs),
		starts: view.summary.total.toLocaleString("en-US"),
		failed: view.summary.failed.toLocaleString("en-US"),
	};

	return (
		<>
			<div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
				<fieldset
					aria-label="Time range"
					className="m-0 flex gap-0.5 rounded-md border border-solid border-border bg-surface-secondary p-0.5"
				>
					{RANGE_ORDER.map((value) => (
						<button
							key={value}
							type="button"
							aria-pressed={range === value}
							onClick={() => setParam(RANGE_PARAM, value)}
							className={cn(
								"cursor-pointer rounded-sm border-none px-3 py-1.5 text-xs font-medium",
								range === value
									? "bg-surface-invert-primary text-content-invert"
									: "bg-transparent text-content-secondary hover:text-content-primary",
							)}
						>
							{TIME_RANGES[value].label}
						</button>
					))}
				</fieldset>
				<div className="flex flex-wrap items-center gap-x-6 gap-y-3">
					<SwitchField
						label="Include autostarts"
						checked={includeAutostarts}
						onCheckedChange={(checked) =>
							setParam(AUTOSTARTS_PARAM, checked ? "true" : null)
						}
					/>
					<SwitchField
						label="Include failed starts"
						checked={includeFailed}
						onCheckedChange={(checked) =>
							setParam(FAILED_PARAM, checked ? "true" : null)
						}
					/>
					<SwitchField
						label="Show what Coder measures today"
						checked={showEngineeringNotes}
						onCheckedChange={(checked) =>
							setParam(NOTES_PARAM, checked ? "true" : null)
						}
					/>
				</div>
			</div>

			<div className="grid grid-cols-1 items-start gap-x-4 gap-y-6 lg:grid-cols-3">
				<div className="flex min-w-0 flex-col gap-6 lg:col-span-2">
					<StartupAttention
						items={items}
						selected={activeIssue?.id}
						onSelect={setSelectedIssue}
						onEvidence={onEvidence}
					/>

					<div
						id={SECTION_IDS.explore}
						className="flex scroll-mt-24 flex-col gap-3"
					>
						<div className="flex flex-col gap-2">
							<Eyebrow>At a glance</Eyebrow>
							<p className="m-0 text-xs text-content-secondary">
								How startup is running. Filter to dig in; everything from here
								down follows the filter.
							</p>
						</div>
						<div className="flex flex-wrap items-center gap-2">
							<TemplateVersionMenu
								rows={view.versionRows}
								selected={view.selectedVersions}
								rangeLabel={TIME_RANGES[range].label}
								now={dataset.generatedAt}
								onChange={setVersionFilter}
							/>
							<div className="min-w-64 flex-1">
								<FilterCombobox
									value={query}
									onChange={(value) => setParam(FILTER_PARAM, value)}
									categories={categories}
									placeholder="Filter by person, workspace, start type, version, or preset…"
									className="w-full min-w-0"
								/>
							</div>
						</div>
						{view.starts.length === 0 ? (
							<div className="flex flex-col items-center gap-3 py-12 text-sm text-content-secondary">
								No workspace starts match these filters.
								<Button
									size="sm"
									variant="outline"
									onClick={() => setParam(FILTER_PARAM, null)}
								>
									Clear filters
								</Button>
							</div>
						) : (
							<>
								<StartupSummaryCards
									summary={view.summary}
									previous={view.previousSummary}
									previousLabel={TIME_RANGES[range].previousLabel}
									includeFailed={includeFailed}
									series={view.series}
									metric={metric}
									onMetricChange={setMetric}
								/>
								<NotCounted
									excludedAutostarts={view.excludedAutostarts}
									failed={view.summary.failed}
									includeAutostarts={includeAutostarts}
									includeFailed={includeFailed}
									onIncludeAutostarts={() => setParam(AUTOSTARTS_PARAM, "true")}
									onIncludeFailed={() => setParam(FAILED_PARAM, "true")}
								/>
							</>
						)}
					</div>
				</div>
				{/* Clears the dashboard's sticky navbar. */}
				<div className="lg:sticky lg:top-[88px] lg:pt-7">
					<StartupSuggestion item={activeIssue} onEvidence={onEvidence} />
				</div>
			</div>

			{view.starts.length > 0 && (
				<>
					<div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
						<div className="min-w-0 lg:col-span-2">
							<StartupHeatmap
								id={SECTION_IDS.heatmap}
								cells={view.heatmap}
								metric={metric}
								onMetricChange={setMetric}
								headline={headline[metric]}
								pinned={slot}
								onPin={setSlot}
								onShowStarts={(value) => {
									setSlot(value);
									scrollToSection(SECTION_IDS.starts);
								}}
							/>
						</div>
						<StartTypeList
							rows={view.typeRows}
							presets={view.presetRows}
							failed={view.summary.failed}
							excludedAutostarts={view.excludedAutostarts}
							includeAutostarts={includeAutostarts}
							activeFilters={chips}
							onFilter={toggleFilter}
							onIncludeAutostarts={() => setParam(AUTOSTARTS_PARAM, "true")}
						/>
					</div>
					<div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
						<div className="min-w-0 lg:col-span-2">
							<StartupTrendChart
								buckets={view.buckets}
								range={range}
								includeFailed={includeFailed}
								onSelectVersion={(version) => addFilter(`version:${version}`)}
							/>
						</div>
						<OwnerSplit summary={view.summary} />
					</div>
					<StageBreakdownTable
						id={SECTION_IDS.breakdown}
						groups={view.groups}
						showEngineeringNotes={showEngineeringNotes}
					/>
					<WorkspaceStartsTable
						id={SECTION_IDS.starts}
						starts={tableStarts}
						onSelect={setSelectedStart}
						scopeLabel={slot ? formatSlot(slot.day, slot.hour) : undefined}
						onClearScope={() => setSlot(undefined)}
					/>
				</>
			)}

			<StartTimelineDialog
				start={selectedStart}
				onClose={() => setSelectedStart(undefined)}
				onFilterUser={(username) => addFilter(`user:${username}`)}
			/>
		</>
	);
};

const NotCounted: React.FC<{
	excludedAutostarts: number;
	failed: number;
	includeAutostarts: boolean;
	includeFailed: boolean;
	onIncludeAutostarts: () => void;
	onIncludeFailed: () => void;
}> = ({
	excludedAutostarts,
	failed,
	includeAutostarts,
	includeFailed,
	onIncludeAutostarts,
	onIncludeFailed,
}) => (
	<div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-content-secondary">
		<span className="font-mono text-2xs uppercase tracking-[0.12em] text-content-secondary">
			Not counted
		</span>
		{!includeAutostarts && excludedAutostarts > 0 && (
			<span>
				{excludedAutostarts} autostarts, nobody waits on them.{" "}
				<InlineAction onClick={onIncludeAutostarts}>Include</InlineAction>
			</span>
		)}
		{!includeFailed && failed > 0 && (
			<span>
				The time of {failed} failed starts.{" "}
				<InlineAction onClick={onIncludeFailed}>Include</InlineAction>
			</span>
		)}
		<span>Builds that refill the prebuild pool, which nobody waits on.</span>
	</div>
);

const InlineAction: React.FC<{
	onClick: () => void;
	children: React.ReactNode;
}> = ({ onClick, children }) => (
	<button
		type="button"
		onClick={onClick}
		className="cursor-pointer border-none bg-transparent p-0 text-xs text-content-primary underline decoration-content-disabled underline-offset-4 hover:decoration-content-primary"
	>
		{children}
	</button>
);

const filterCategories = (
	dataset: MockStartupDataset,
	templateId: string,
): FilterCategory[] => {
	const users = new Map<string, string>();
	for (const start of dataset.starts) {
		users.set(start.owner.username, start.owner.name);
	}
	const userOptions: FilterOption[] = [...users.entries()]
		.sort(([a], [b]) => a.localeCompare(b, "en-US"))
		.map(([username, name]) => ({
			label: username,
			value: username,
			subtitle: name,
			startIcon: <Avatar size="sm" fallback={username} />,
		}));
	const staticCategory = (
		key: (typeof FILTER_KEYS)[number],
		label: string,
		icon: React.ReactNode,
		options: FilterOption[],
	): FilterCategory => ({
		key,
		optionsKey: `startup-time-${templateId}-${key}`,
		label,
		icon,
		multiSelect: true,
		getOptions: async (text) => filterOptionsByText(options, text),
	});
	return [
		staticCategory("user", "Person", <UserIcon />, userOptions),
		staticCategory(
			"type",
			"Start type",
			<PlayIcon />,
			START_TYPES.map((type) => ({
				label: START_TYPE_LABELS[type],
				value: type,
			})),
		),
		staticCategory(
			"version",
			"Template version",
			<GitCommitHorizontalIcon />,
			[...dataset.versions].reverse().map((version) => ({
				label: version.name,
				value: version.name,
				subtitle: version.change,
			})),
		),
		staticCategory(
			"preset",
			"Preset",
			<MapPinIcon />,
			dataset.presets.map((preset) => ({
				label: preset.name,
				value: preset.name,
				subtitle: preset.prebuildInstances
					? `${preset.prebuildInstances} prebuilds`
					: "No prebuilds",
			})),
		),
		staticCategory("prebuild", "Prebuild", <ZapIcon />, [
			{ label: "Claimed a prebuild", value: "claimed" },
			{ label: "Missed, pool was empty", value: "missed" },
		]),
		staticCategory("status", "Result", <CircleDotIcon />, [
			{ label: "Ready", value: "ready" },
			{ label: "Failed", value: "failed" },
		]),
	];
};

const SwitchField: React.FC<{
	label: string;
	checked: boolean;
	onCheckedChange: (checked: boolean) => void;
}> = ({ label, checked, onCheckedChange }) => {
	const id = useId();
	return (
		<div className="flex items-center gap-2">
			<Switch id={id} checked={checked} onCheckedChange={onCheckedChange} />
			<label
				htmlFor={id}
				className="cursor-pointer text-sm text-content-secondary"
			>
				{label}
			</label>
		</div>
	);
};
