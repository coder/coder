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
import { StartupContextCards } from "./StartupContextCards";
import { OwnerSplit, StartupSummaryCards } from "./StartupSummary";
import { StartupTrendChart } from "./StartupTrendChart";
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
	FILTER_KEYS,
	filterStarts,
	parseStartFilters,
	prebuildSummary,
	previousWindow,
	queueHotspot,
	summarize,
	TIME_RANGES,
	type TimeRange,
	timedStarts,
	timeWindowFor,
	trend,
	versionImpact,
	versionRows,
} from "./startupTimeStats";
import { TemplateVersionMenu } from "./TemplateVersionMenu";
import { WorkspaceStartsTable } from "./WorkspaceStartsTable";

const RANGE_PARAM = "startup_range";
const FILTER_PARAM = "startup_filter";
const AUTOSTARTS_PARAM = "startup_autostarts";
const FAILED_PARAM = "startup_failed";
const NOTES_PARAM = "startup_notes";

const RANGE_ORDER: readonly TimeRange[] = ["24h", "7d", "30d"];
const START_TYPES: readonly StartType[] = ["restart", "new", "prebuild_claim"];

/** PoC: stands in for a future workspace start timings endpoint. */
const workspaceStartupTimesQuery = (seed: string, hour: Date) => ({
	queryKey: ["insights", "workspaceStartupTimes", seed, hour.getTime()],
	queryFn: async () => generateMockStartupDataset(seed, hour),
	staleTime: Number.POSITIVE_INFINITY,
});

const parseRange = (value: string | null): TimeRange =>
	RANGE_ORDER.find((range) => range === value) ?? "7d";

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
			className="mb-8 rounded-lg border border-surface-quaternary bg-surface-secondary"
		>
			<div className="flex flex-col gap-1 p-6 pb-0">
				<div className="flex flex-wrap items-center gap-2">
					<h2
						id={headingId}
						className="m-0 text-lg font-semibold text-content-primary"
					>
						Workspace startup time
					</h2>
					<Badge size="sm" variant="warning">
						Proof of concept with sample data
					</Badge>
				</div>
				<p className="m-0 max-w-3xl text-sm text-content-secondary">
					How long people wait from starting a workspace until it is ready to
					use, and where that time goes. Ready means the Coder agent connected
					and every startup script that blocks login finished.
				</p>
			</div>
			{datasetQuery.data ? (
				<StartupTimeContent dataset={datasetQuery.data} template={template} />
			) : datasetQuery.error ? (
				<div className="p-6 text-sm text-content-destructive">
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
	const range = parseRange(searchParams.get(RANGE_PARAM));
	const query = searchParams.get(FILTER_PARAM) ?? "";
	const includeAutostarts = searchParams.get(AUTOSTARTS_PARAM) === "true";
	const includeFailed = searchParams.get(FAILED_PARAM) === "true";
	const showEngineeringNotes = searchParams.get(NOTES_PARAM) === "true";

	const setParam = (key: string, value: string | null) => {
		const next = new URLSearchParams(searchParams);
		if (value) {
			next.set(key, value);
		} else {
			next.delete(key);
		}
		setSearchParams(next, { replace: true, preventScrollReset: true });
	};
	const addFilter = (token: string) => {
		const chips = queryToChips(query, FILTER_KEYS, FILTER_KEYS);
		setParam(
			FILTER_PARAM,
			composeFilterQuery(
				[...chips, token],
				FILTER_KEYS,
				extractFreeText(query, FILTER_KEYS),
				FILTER_KEYS,
			),
		);
	};
	const setVersionFilter = (version: string | undefined) => {
		const others = queryToChips(query, FILTER_KEYS, FILTER_KEYS).filter(
			(chip) => !chip.startsWith("version:"),
		);
		setParam(
			FILTER_PARAM,
			composeFilterQuery(
				version ? [...others, `version:${version}`] : others,
				FILTER_KEYS,
				extractFreeText(query, FILTER_KEYS),
				FILTER_KEYS,
			) || null,
		);
	};

	const view = useMemo(() => {
		const filters = parseStartFilters(query, includeAutostarts);
		const window = timeWindowFor(range, dataset.generatedAt);
		const starts = filterStarts(dataset.starts, filters, window);
		const previous = filterStarts(
			dataset.starts,
			filters,
			previousWindow(window),
		);
		const versionWindow = timeWindowFor("30d", dataset.generatedAt);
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
			prebuilds: prebuildSummary(starts, includeFailed),
			versionImpact: versionImpact(
				timedStarts(
					filterStarts(dataset.starts, filters, versionWindow),
					includeFailed,
				),
				dataset.versions,
			),
			queueHotspot: queueHotspot(starts),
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

	return (
		<>
			<div className="flex flex-col gap-4 p-6">
				<div className="flex flex-wrap items-center gap-x-6 gap-y-3">
					<fieldset
						aria-label="Time range"
						className="m-0 flex gap-1 border-none p-0"
					>
						{RANGE_ORDER.map((value) => (
							<Button
								key={value}
								size="sm"
								variant={range === value ? "default" : "outline"}
								aria-pressed={range === value}
								onClick={() => setParam(RANGE_PARAM, value)}
							>
								{TIME_RANGES[value].label}
							</Button>
						))}
					</fieldset>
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
			</div>

			<div className="flex flex-col gap-10 border-0 border-t border-solid border-surface-quaternary p-6">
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
						/>
						<OwnerSplit summary={view.summary} />
						<StartupTrendChart
							buckets={view.buckets}
							range={range}
							includeFailed={includeFailed}
							onSelectVersion={(version) => addFilter(`version:${version}`)}
						/>
						<StageBreakdownTable
							groups={view.groups}
							showEngineeringNotes={showEngineeringNotes}
						/>
						<StartupContextCards
							dataset={dataset}
							prebuilds={view.prebuilds}
							versionImpact={view.versionImpact}
							queueHotspot={view.queueHotspot}
							excludedAutostarts={view.excludedAutostarts}
							includeAutostarts={includeAutostarts}
							failedStarts={view.summary.failed}
							includeFailed={includeFailed}
							onShowFilter={addFilter}
							onIncludeAutostarts={() => setParam(AUTOSTARTS_PARAM, "true")}
							onIncludeFailed={() => setParam(FAILED_PARAM, "true")}
						/>
						<WorkspaceStartsTable
							starts={view.starts}
							onSelect={setSelectedStart}
						/>
					</>
				)}
			</div>

			<StartTimelineDialog
				start={selectedStart}
				onClose={() => setSelectedStart(undefined)}
				onFilterUser={(username) => addFilter(`user:${username}`)}
			/>
		</>
	);
};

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
