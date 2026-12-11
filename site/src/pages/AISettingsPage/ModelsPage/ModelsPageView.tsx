import { ChevronDownIcon, PlusIcon } from "lucide-react";
import { useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router";
import type { AIModel, ChatModel, Organization } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import type { UseFilterResult } from "#/components/Filter/Filter";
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
import { AIModelRow } from "./components/AIModelRow";
import { ModelRow } from "./components/ModelRow";
import { ModelsFilter } from "./components/ModelsFilter";
import { filterAIModels, filterModels, parseModelsFilter } from "./modelsList";
import {
	organizationAddModelPath,
	organizationAIModelPath,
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
	/** Every selected organization failed to load. The layout reports why. */
	modelsFailed: boolean;
	/** An error that does not block the list, shown above the models. */
	partialError: unknown;
	models: readonly ChatModel[];
	/** Shows AI Governance models with the admin columns instead of Coder Agents models. */
	isAdminView: boolean;
	/** AI Governance models, listed when isAdminView is set. */
	aiModels: readonly AIModel[];
	providerStates: readonly ProviderState[];
	providerTypeByID: ReadonlyMap<string, string>;
	/** Names the provider filter matches against. */
	providerNameByID: ReadonlyMap<string, string>;
	/** The organization filter names no accessible organization, so nothing loaded. */
	organizationFilterMatchesNone: boolean;
	/** Organization the Add model action creates in. Hidden when undefined. */
	addModelOrganization: Organization | undefined;
};

const ModelsPageView: React.FC<ModelsPageViewProps> = ({
	filter,
	showOrganizations,
	isLoading,
	loadError,
	modelsFailed,
	partialError,
	models,
	isAdminView,
	aiModels,
	providerStates,
	providerTypeByID,
	providerNameByID,
	organizationFilterMatchesNone,
	addModelOrganization,
}) => {
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const { organization, accessibleOrganizations } = useOrganizationModels();

	const {
		provider: providerFilter,
		search: searchQuery,
		state,
	} = parseModelsFilter(filter.query);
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

	const filteredModels = filterModels(
		models,
		{ provider: providerFilter, search: searchQuery },
		providerNameByID,
		providerLabelByModelId,
	);

	const filteredAIModels = filterAIModels(aiModels, {
		provider: providerFilter,
		search: searchQuery,
	});

	const modelsPage = paginateItems(filteredModels, MODELS_PAGE_SIZE, page);
	const aiModelsPage = paginateItems(filteredAIModels, MODELS_PAGE_SIZE, page);
	const { clampedPage, hasPreviousPage, hasNextPage } = isAdminView
		? aiModelsPage
		: modelsPage;

	const filteredCount = isAdminView
		? filteredAIModels.length
		: filteredModels.length;
	const hasModels = (isAdminView ? aiModels.length : models.length) > 0;
	const pagedCount = (isAdminView ? aiModelsPage : modelsPage).pagedItems
		.length;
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
			{Boolean(loadError ?? partialError) && (
				<div className="mb-4">
					<ErrorAlert error={loadError ?? partialError} />
				</div>
			)}
			<ModelsFilter
				filter={filter}
				organizations={showOrganizations ? accessibleOrganizations : undefined}
				isAdminView={isAdminView}
			/>
			<Table className="table-fixed" aria-label="Models">
				<TableHeader>
					<TableRow>
						<TableHead>Name</TableHead>
						{showOrganizations && (
							<TableHead className="w-1/4">Organization</TableHead>
						)}
						<TableHead className="w-1/4">Provider</TableHead>
						{isAdminView && (
							<>
								<TableHead className="w-36">AI Gateway</TableHead>
								<TableHead className="w-32">Coder Agents</TableHead>
							</>
						)}
						<TableHead className="w-12">
							<span className="sr-only">Open model</span>
						</TableHead>
					</TableRow>
				</TableHeader>
				<TableBody size="lg">
					{isLoading ? (
						<TableLoader />
					) : Boolean(loadError) || modelsFailed ? null : !hasModels &&
						!organizationFilterMatchesNone ? (
						isAdminView && state === "retired" ? (
							<TableEmpty
								message="No retired models"
								description="Models you retire will appear here."
							/>
						) : (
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
						)
					) : filteredCount === 0 ? (
						<TableEmpty
							message="No models match your filters"
							description={
								showOrganizations
									? "Try a different search term, organization, or provider."
									: "Try a different search term or provider."
							}
						/>
					) : isAdminView ? (
						aiModelsPage.pagedItems.map((model) => {
							const modelOrganization =
								organizationByID.get(model.organization_id) ?? organization;
							return (
								<AIModelRow
									key={model.id}
									model={model}
									organization={
										showOrganizations ? modelOrganization : undefined
									}
									onClick={() =>
										void navigate(
											organizationAIModelPath(
												modelOrganization,
												model.id,
												searchParams,
											),
										)
									}
								/>
							);
						})
					) : (
						modelsPage.pagedItems.map((model) => {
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
			{filteredCount > 0 && (
				<div className="flex items-center justify-between pt-4">
					<div className="flex-1">
						<PaginationWidgetBase
							currentPage={clampedPage}
							pageSize={MODELS_PAGE_SIZE}
							totalRecords={filteredCount}
							onPageChange={handlePageChange}
							hasPreviousPage={hasPreviousPage}
							hasNextPage={hasNextPage}
						/>
					</div>
					<span className="text-xs text-content-secondary">
						Showing <strong className="font-medium">{pagedCount}</strong> of{" "}
						<strong className="font-medium">{filteredCount}</strong> models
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
