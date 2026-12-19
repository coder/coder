import { useRef } from "react";
import { useSearchParams } from "react-router";
import type {
	ChatModel,
	Organization,
	UserChatCompactionThreshold,
} from "#/api/typesGenerated";
import { Button } from "#/components/Button/Button";
import { EmptyState } from "#/components/EmptyState/EmptyState";
import { useFilter } from "#/components/Filter/Filter";
import { stringifyFilter } from "#/components/Filter/filterQuery";
import { getOrganizationLabel } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { PaginationWidgetBase } from "#/components/PaginationWidget/PaginationWidgetBase";
import { useUpdateSearchParams } from "#/hooks/useUpdateSearchParams";
import {
	ModelsFilter,
	ORGANIZATION_FILTER_KEY,
	parseModelFilters,
} from "#/modules/aiModels/ModelsFilter";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import { getDefaultOrganizationName } from "#/modules/dashboard/useDashboard";
import { formatProviderLabel } from "#/utils/aiProviders";
import { paginateItems } from "#/utils/paginateItems";
import type { useCompactionThresholdEdits } from "../hooks/useCompactionThresholdEdits";
import type {
	CompactionTriggerLoadError,
	OrganizationCompactionTrigger,
} from "../utils/compactionTriggers";
import { getModelLabel, type ProviderInfo } from "../utils/modelOptions";
import { CompactionThresholdRow } from "./CompactionThresholdRow";

const pageSize = 10;

type CompactionThresholdListProps = {
	models: readonly ChatModel[];
	organizations: readonly Organization[];
	providerInfoByID: ReadonlyMap<string, ProviderInfo>;
	compactionTriggersByOrganizationID: ReadonlyMap<
		string,
		OrganizationCompactionTrigger
	>;
	compactionTriggerLoadErrors: readonly CompactionTriggerLoadError[];
	thresholds: readonly UserChatCompactionThreshold[];
	changes: ReturnType<typeof useCompactionThresholdEdits>;
};

const compare = (a: string, b: string) => {
	if (a === b) {
		return 0;
	}
	return a < b ? -1 : 1;
};

const modelProviders = (
	models: readonly ChatModel[],
	providerInfoByID: ReadonlyMap<string, ProviderInfo>,
) => {
	const ids = new Set(models.map((model) => model.ai_provider_id));
	const labels = new Set<string>();
	const duplicates = new Set<string>();
	const providers = [...providerInfoByID]
		.filter(([id]) => ids.has(id))
		.map(([id, provider]) => {
			const label =
				provider.displayName || formatProviderLabel(provider.provider);
			if (labels.has(label)) {
				duplicates.add(label);
			}
			labels.add(label);
			return { id, provider, label };
		});
	return new Map(
		providers.map(({ id, provider, label }) => [
			id,
			{
				provider,
				providerLabel: duplicates.has(label)
					? `${label} (${id.slice(0, 8)})`
					: label,
			},
		]),
	);
};

/** Filters enabled models before paging, with both choices reflected in the URL. */
export const CompactionThresholdList: React.FC<
	CompactionThresholdListProps
> = ({
	models,
	organizations,
	providerInfoByID,
	thresholds,
	compactionTriggersByOrganizationID,
	compactionTriggerLoadErrors,
	changes,
}) => {
	const [searchParams, setSearchParams] = useSearchParams();
	const updateSearchParams = useUpdateSearchParams();
	const listRef = useRef<HTMLDivElement>(null);
	const orgIDs = new Set(models.map((model) => model.organization_id));
	const orgs = organizations
		.filter((org) => orgIDs.has(org.id))
		.map((org) => {
			const label = getOrganizationLabel(org, organizations);
			// Keep the unique name visible when a duplicate label is truncated.
			const displayName =
				org.display_name && label !== org.display_name
					? `${org.name} (${org.display_name})`
					: label;
			return { ...org, display_name: displayName };
		});
	const multiOrg = orgs.length > 1;
	const defaultOrgName = getDefaultOrganizationName(orgs);
	const filter = useFilter({
		searchParams,
		fallbackFilter: multiOrg
			? stringifyFilter({ [ORGANIZATION_FILTER_KEY]: defaultOrgName })
			: "",
		onSearchParamsChange: (next) => {
			next.delete("page");
			setSearchParams(next, { replace: true });
		},
	});
	const {
		organizations: selectedOrgs,
		providers: selectedProviders,
		search,
	} = parseModelFilters(filter.query);
	const words = search.split(" ");
	const orgByID = new Map(orgs.map((org) => [org.id, org]));
	const providers = modelProviders(models, providerInfoByID);
	const rows = models.map((model) => {
		const organization = orgByID.get(model.organization_id);
		const organizationName =
			organization?.display_name ?? model.organization_id;
		const info = providers.get(model.ai_provider_id);
		const provider = info?.provider;
		const providerLabel = info?.providerLabel ?? "Unknown";
		return { model, organization, organizationName, provider, providerLabel };
	});
	const matches = rows
		.filter(
			({ model, organization, organizationName, provider, providerLabel }) => {
				if (
					selectedOrgs.length &&
					!selectedOrgs.includes(organization?.name.toLowerCase() ?? "")
				) {
					return false;
				}
				if (
					selectedProviders.length &&
					!selectedProviders.includes(model.ai_provider_id.toLowerCase())
				) {
					return false;
				}
				const text = [
					getModelLabel(model),
					model.model,
					organizationName,
					organization?.name,
					providerLabel,
					provider?.provider,
				]
					.join(" ")
					.toLowerCase();
				return words.every((word) => text.includes(word));
			},
		)
		.sort((a, b) => {
			const providerOrder = compare(
				a.provider?.provider ?? "",
				b.provider?.provider ?? "",
			);
			if (providerOrder) {
				return providerOrder;
			}
			const modelOrder = compare(a.model.model, b.model.model);
			if (modelOrder) {
				return modelOrder;
			}
			const defaultOrder =
				Number(b.organization?.name === defaultOrgName) -
				Number(a.organization?.name === defaultOrgName);
			return (
				defaultOrder || a.organizationName.localeCompare(b.organizationName)
			);
		});
	const page = Number(searchParams.get("page"));
	const { pagedItems, clampedPage } = paginateItems(
		matches,
		pageSize,
		Number.isSafeInteger(page) ? page : 1,
	);
	const overrides = new Map(
		thresholds.map((threshold) => [
			threshold.model_config_id,
			threshold.threshold_percent,
		]),
	);

	return (
		<div
			className="@container"
			role="region"
			aria-label="Model settings"
			tabIndex={-1}
			ref={listRef}
		>
			<div className="sticky top-0 z-10 -mt-2 bg-surface-primary pt-2">
				{(multiOrg || models.length > pageSize || filter.query) && (
					<ModelsFilter
						filter={filter}
						className="w-full min-w-0 self-start @lg:w-auto @lg:min-w-lg @lg:max-w-full"
						organizations={multiOrg ? orgs : undefined}
						providerOptions={[...providers].map(
							([id, { provider, providerLabel }]) => ({
								value: id,
								label: providerLabel,
								appliedLabel: `provider:${providerLabel}`,
								startIcon: (
									<ProviderIcon
										provider={provider.provider}
										icon={provider.icon}
									/>
								),
							}),
						)}
					/>
				)}
				<div
					aria-hidden
					className="flex px-px text-xs font-semibold text-content-secondary"
				>
					<span className="w-46 p-3">Model</span>
					{multiOrg && (
						<span className="hidden p-3 @xl:block">Organization</span>
					)}
				</div>
			</div>
			{matches.length === 0 ? (
				<EmptyState
					isCompact
					className="rounded-md border border-border"
					message="No models match your filters"
					description="Try a different search, or remove a filter."
					cta={
						<Button
							variant="outline"
							size="sm"
							onClick={() => {
								filter.update("");
								listRef.current?.focus();
							}}
						>
							Clear filters
						</Button>
					}
				/>
			) : (
				<ul
					aria-label="Compaction thresholds"
					className="m-0 list-none divide-y divide-border rounded-md border border-border p-0"
				>
					{pagedItems.map((row) => {
						const { model, organizationName, providerLabel } = row;
						const edit = changes.edits.get(model.id);
						const override = overrides.get(model.id);
						const label = getModelLabel(model);
						const duplicates = rows.filter(
							({ model: other }) =>
								other.id !== model.id &&
								other.organization_id === model.organization_id &&
								getModelLabel(other) === label,
						);
						let detail = providerLabel;
						if (
							duplicates.some((other) => other.providerLabel === providerLabel)
						) {
							detail += ` · ${model.model}`;
							if (
								duplicates.some(
									(other) =>
										other.providerLabel === providerLabel &&
										other.model.model === model.model,
								)
							) {
								detail += ` (${model.id.slice(0, 8)})`;
							}
						}
						const name = `${label} (${detail})`;
						return (
							<CompactionThresholdRow
								key={model.id}
								model={model}
								organization={row.organization}
								organizationName={organizationName}
								provider={row.provider}
								showOrganization={multiOrg}
								detail={detail}
								showDetail={duplicates.length > 0}
								organizationTrigger={compactionTriggersByOrganizationID.get(
									model.organization_id,
								)}
								organizationOverrideNotLoaded={compactionTriggerLoadErrors.some(
									({ organizationID }) =>
										organizationID === model.organization_id,
								)}
								threshold={
									(edit ? edit.value : override) ?? model.compression_threshold
								}
								hasOverride={
									edit ? edit.value !== null : override !== undefined
								}
								saving={edit?.status === "saving"}
								pauseSave={
									edit?.status === "queued" ? changes.pause : undefined
								}
								onChange={(percent) => {
									if (percent === undefined) {
										changes.cancelInput(model.id);
										return;
									}
									const value =
										percent === model.compression_threshold ? null : percent;
									changes.queue(model.id, {
										name: multiOrg ? `${name} in ${organizationName}` : name,
										value,
										reverted: value === (override ?? null),
									});
								}}
							/>
						);
					})}
				</ul>
			)}
			{matches.length > pageSize && (
				<div className="mt-4">
					<PaginationWidgetBase
						currentPage={clampedPage}
						pageSize={pageSize}
						totalRecords={matches.length}
						onPageChange={(nextPage) => {
							updateSearchParams((next) => next.set("page", String(nextPage)));
							listRef.current?.focus({ preventScroll: true });
							listRef.current?.scrollIntoView({ block: "start" });
						}}
					/>
				</div>
			)}
		</div>
	);
};
