import { ChevronDownIcon, PlusIcon } from "lucide-react";
import { useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router";
import type { ChatModel, Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import type { UseFilterResult } from "#/components/Filter/Filter";
import { extractFreeText } from "#/components/Filter/FilterCombobox/filterQuery";
import { PaginationWidgetBase } from "#/components/PaginationWidget/PaginationWidgetBase";
import {
	SettingsHeader,
	SettingsHeaderDescription,
	SettingsHeaderDocsLink,
	SettingsHeaderTitle,
} from "#/components/SettingsHeader/SettingsHeader";
import {
	Table,
	TableBody,
	TableHead,
	TableHeader,
	TableRow,
} from "#/components/Table/Table";
import { TableEmpty } from "#/components/TableEmpty/TableEmpty";
import { TableLoader } from "#/components/TableLoader/TableLoader";
import { useUpdateSearchParams } from "#/hooks/useUpdateSearchParams";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import {
	canManageProviderModels,
	type ProviderState,
} from "#/modules/aiModels/providerStates";
import { docs } from "#/utils/docs";
import { paginateItems } from "#/utils/paginateItems";
import { ModelRow } from "./components/ModelRow";
import {
	ModelsFilter,
	ORGANIZATION_FILTER_KEY,
	PROVIDER_FILTER_KEY,
} from "./components/ModelsFilter";
import {
	organizationAddModelPath,
	organizationModelPath,
	useOrganizationModels,
} from "./organizationModels";

const MODELS_PAGE_SIZE = 10;
/** Search param holding the current page of the models table. */
export const MODELS_PAGE_PARAM = "page";

const getProviderIconByModelId = (
	providerStates: readonly ProviderState[],
): ReadonlyMap<string, string> =>
	new Map(
		providerStates.flatMap((providerState) =>
			providerState.models.map((model): [string, string] => [
				model.id,
				providerState.providerDescriptor.icon,
			]),
		),
	);

type AddModelDropdownProps = {
	organization: Organization;
	providerStates: readonly ProviderState[];
	align?: "start" | "end";
};

const AddModelDropdown: React.FC<AddModelDropdownProps> = ({
	organization,
	providerStates,
	align = "end",
}) => {
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const manageableProviderStates = providerStates.filter(
		canManageProviderModels,
	);

	return (
		<DropdownMenu>
			<DropdownMenuTrigger asChild>
				<Button variant="outline">
					<PlusIcon />
					<span>Add model</span>
					<ChevronDownIcon className="ml-1 size-icon-xs" />
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent align={align} className="min-w-56">
				<div className="px-2 py-1.5 text-xs text-content-secondary">
					Select a provider
				</div>
				{manageableProviderStates.length === 0 ? (
					<DropdownMenuItem disabled>No providers available</DropdownMenuItem>
				) : (
					manageableProviderStates.map((providerState) => (
						<DropdownMenuItem
							key={providerState.key}
							onSelect={() => {
								const next = new URLSearchParams(searchParams);
								next.set("provider", providerState.key);
								void navigate(organizationAddModelPath(organization, next));
							}}
						>
							<ProviderIcon
								provider={providerState.provider}
								icon={providerState.providerDescriptor.icon}
							/>
							<span>{providerState.label}</span>
						</DropdownMenuItem>
					))
				)}
			</DropdownMenuContent>
		</DropdownMenu>
	);
};

type ModelsPageViewProps = {
	filter: UseFilterResult;
	showOrganizations: boolean;
	isLoading: boolean;
	loadError: unknown;
	/** Shown above the models that did load. */
	partialError: unknown;
	models: readonly ChatModel[];
	providerStates: readonly ProviderState[];
	providerTypeByID: ReadonlyMap<string, string>;
	/** Names the provider filter matches against. */
	providerNameByID: ReadonlyMap<string, string>;
	/** Set when only the chosen organizations loaded, so an empty list is a filter miss. */
	hasOrganizationFilter: boolean;
	/** Organization the Add model action creates in. Hidden when undefined. */
	addModelOrganization: Organization | undefined;
};

const ModelsPageView: React.FC<ModelsPageViewProps> = ({
	filter,
	showOrganizations,
	isLoading,
	loadError,
	partialError,
	models,
	providerStates,
	providerTypeByID,
	providerNameByID,
	hasOrganizationFilter,
	addModelOrganization,
}) => {
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const { organization, accessibleOrganizations } = useOrganizationModels();

	const providerFilter = filter.values[PROVIDER_FILTER_KEY];
	const searchQuery = extractFreeText(filter.query, [
		ORGANIZATION_FILTER_KEY,
		PROVIDER_FILTER_KEY,
	])
		.trim()
		.toLowerCase();
	const rawPage = Number.parseInt(
		searchParams.get(MODELS_PAGE_PARAM) ?? "1",
		10,
	);
	const page = Number.isNaN(rawPage) || rawPage <= 0 ? 1 : rawPage;

	const updateSearchParams = useUpdateSearchParams();

	const organizationByID = new Map(
		accessibleOrganizations.map((org) => [org.id, org]),
	);

	const providerLabelByModelId = useMemo(() => {
		const map = new Map<string, string>();
		for (const providerState of providerStates) {
			for (const providerModel of providerState.models) {
				map.set(providerModel.id, providerState.label);
			}
		}
		return map;
	}, [providerStates]);

	const providerIconByModelId = getProviderIconByModelId(providerStates);

	const hasProviderByModelId = useMemo(() => {
		const map = new Map<string, boolean>();
		for (const providerState of providerStates) {
			for (const providerModel of providerState.models) {
				map.set(providerModel.id, true);
			}
		}
		return map;
	}, [providerStates]);

	const providerEnabledByModelId = useMemo(() => {
		const map = new Map<string, boolean>();
		for (const providerState of providerStates) {
			for (const providerModel of providerState.models) {
				map.set(providerModel.id, providerState.providerDescriptor.enabled);
			}
		}
		return map;
	}, [providerStates]);

	const filteredModels = useMemo(() => {
		return models.filter((model) => {
			if (
				providerFilter !== undefined &&
				providerNameByID.get(model.ai_provider_id) !== providerFilter
			) {
				return false;
			}
			if (searchQuery.length === 0) {
				return true;
			}
			const haystack = [
				model.display_name,
				model.model,
				providerLabelByModelId.get(model.id) ?? "",
			]
				.join(" ")
				.toLowerCase();
			return haystack.includes(searchQuery);
		});
	}, [
		models,
		providerFilter,
		providerNameByID,
		providerLabelByModelId,
		searchQuery,
	]);

	const { pagedItems, clampedPage, hasPreviousPage, hasNextPage } =
		paginateItems(filteredModels, MODELS_PAGE_SIZE, page);

	const hasModels = models.length > 0;
	const hasFilters = searchQuery.length > 0 || providerFilter !== undefined;

	const handlePageChange = (newPage: number) => {
		updateSearchParams((params) => {
			if (newPage <= 1) {
				params.delete(MODELS_PAGE_PARAM);
			} else {
				params.set(MODELS_PAGE_PARAM, String(newPage));
			}
		});
	};

	return (
		<div>
			<SettingsHeader
				actions={
					addModelOrganization ? (
						<AddModelDropdown
							organization={addModelOrganization}
							providerStates={providerStates}
						/>
					) : undefined
				}
			>
				<SettingsHeaderTitle>Models</SettingsHeaderTitle>
				<SettingsHeaderDescription>
					Choose which models from your configured providers are available for
					users to select. You can set a default and adjust context limits.{" "}
					<SettingsHeaderDocsLink href={docs("/coder-agents/models#models")} />
				</SettingsHeaderDescription>
			</SettingsHeader>
			{(loadError ?? partialError) != null && (
				<div className="mb-4">
					<ErrorAlert error={loadError ?? partialError} />
				</div>
			)}
			<ModelsFilter
				filter={filter}
				organizations={showOrganizations ? accessibleOrganizations : undefined}
			/>
			<Table className="table-fixed" aria-label="Models">
				<TableHeader>
					<TableRow>
						<TableHead>Name</TableHead>
						{showOrganizations && (
							<TableHead className="w-1/4">Organization</TableHead>
						)}
						<TableHead className="w-1/4">Provider</TableHead>
						<TableHead className="w-12">
							<span className="sr-only">Open model</span>
						</TableHead>
					</TableRow>
				</TableHeader>
				<TableBody size="lg">
					{isLoading ? (
						<TableLoader />
					) : loadError != null ? null : !hasModels &&
						!hasOrganizationFilter ? (
						<TableEmpty
							message="No models configured"
							description="Configured models will appear here."
							cta={
								addModelOrganization ? (
									<AddModelDropdown
										organization={addModelOrganization}
										providerStates={providerStates}
										align="start"
									/>
								) : undefined
							}
						/>
					) : filteredModels.length === 0 ? (
						<TableEmpty
							message="No models match your filters"
							description={
								showOrganizations
									? "Try a different search term, organization, or provider."
									: "Try a different search term or provider."
							}
						/>
					) : (
						pagedItems.map((model) => {
							const modelOrganization =
								organizationByID.get(model.organization_id) ?? organization;
							return (
								<ModelRow
									key={model.id}
									model={model}
									organization={
										showOrganizations ? modelOrganization : undefined
									}
									providerLabel={providerLabelByModelId.get(model.id) ?? ""}
									providerTypeByID={providerTypeByID}
									providerIcon={providerIconByModelId.get(model.id)}
									hasProvider={hasProviderByModelId.get(model.id) ?? false}
									providerEnabled={
										providerEnabledByModelId.get(model.id) ?? false
									}
									onClick={() =>
										void navigate(
											organizationModelPath(
												modelOrganization,
												model.id,
												searchParams,
											),
										)
									}
								/>
							);
						})
					)}
				</TableBody>
			</Table>
			{filteredModels.length > 0 && (
				<div className="flex items-center justify-between pt-4">
					<div className="flex-1">
						<PaginationWidgetBase
							currentPage={clampedPage}
							pageSize={MODELS_PAGE_SIZE}
							totalRecords={filteredModels.length}
							onPageChange={handlePageChange}
							hasPreviousPage={hasPreviousPage}
							hasNextPage={hasNextPage}
						/>
					</div>
					<span className="text-xs text-content-secondary">
						Showing <strong className="font-medium">{pagedItems.length}</strong>{" "}
						of <strong className="font-medium">{filteredModels.length}</strong>{" "}
						models
						{hasFilters && (
							<>
								{" "}
								(filtered from{" "}
								<strong className="font-medium">{models.length}</strong>)
							</>
						)}
					</span>
				</div>
			)}
		</div>
	);
};

export default ModelsPageView;
