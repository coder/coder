import { useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router";
import type {
	AIModel,
	AIModelState,
	ChatModel,
	Organization,
} from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { DropdownMenuItem } from "#/components/DropdownMenu/DropdownMenu";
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
import { SelectProviderDropdown } from "#/pages/AISettingsPage/components/SelectProviderDropdown";
import { docs } from "#/utils/docs";
import { paginateItems } from "#/utils/paginateItems";
import { AIModelRow } from "./components/AIModelRow";
import { ModelRow } from "./components/ModelRow";
import { ModelsFilter } from "./components/ModelsFilter";
import { filterAIModels, filterModels, parseModelsFilter } from "./modelsList";
import {
	organizationAddModelPath,
	organizationModelPath,
	useOrganizationModels,
} from "./organizationModels";

const MODELS_PAGE_SIZE = 10;
/** Search param holding the current page of the models table. */
export const MODELS_PAGE_PARAM = "page";

/** Reads the page search param. A missing, invalid, or non-positive page is page 1. */
const parsePageParam = (value: string | null): number => {
	const page = Number.parseInt(value ?? "1", 10);
	return Number.isNaN(page) || page <= 0 ? 1 : page;
};

/** Pages the filtered models of the listed kind and renders the page's rows. */
function listModelRows<T>(
	filteredModels: readonly T[],
	totalCount: number,
	page: number,
	renderRow: (model: T) => React.ReactNode,
) {
	const { pagedItems, clampedPage, hasPreviousPage, hasNextPage } =
		paginateItems(filteredModels, MODELS_PAGE_SIZE, page);
	return {
		totalCount,
		filteredCount: filteredModels.length,
		rows: pagedItems.map(renderRow),
		clampedPage,
		hasPreviousPage,
		hasNextPage,
	};
}

/** The organization a model belongs to, or the fallback when it isn't accessible. */
const organizationOf = (
	organizationByID: ReadonlyMap<string, Organization>,
	fallback: Organization,
	organizationID: string,
): Organization => organizationByID.get(organizationID) ?? fallback;

type ModelsTableHeaderProps = {
	showOrganizations: boolean;
	/** Shows the AI Governance columns instead of the open-model column. */
	isAdminView: boolean;
};

const ModelsTableHeader: React.FC<ModelsTableHeaderProps> = ({
	showOrganizations,
	isAdminView,
}) => (
	<TableHeader>
		<TableRow>
			<TableHead>Name</TableHead>
			{showOrganizations && (
				<TableHead className="w-1/4">Organization</TableHead>
			)}
			<TableHead className="w-1/4">Provider</TableHead>
			{isAdminView ? (
				<>
					<TableHead className="w-36">AI Gateway</TableHead>
					<TableHead className="w-32">Coder Agents</TableHead>
				</>
			) : (
				<TableHead className="w-12">
					<span className="sr-only">Open model</span>
				</TableHead>
			)}
		</TableRow>
	</TableHeader>
);

/**
 * Lists the page of AI Governance model rows, with an organization when the
 * Organization column shows.
 */
const listAIModelRows = (
	aiModels: readonly AIModel[],
	filter: { provider: string | undefined; search: string },
	page: number,
	organizationFor: (organizationID: string) => Organization,
	showOrganizations: boolean,
) =>
	listModelRows(
		filterAIModels(aiModels, filter),
		aiModels.length,
		page,
		(model) => (
			<AIModelRow
				key={model.id}
				model={model}
				organization={
					showOrganizations ? organizationFor(model.organization_id) : undefined
				}
			/>
		),
	);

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
	/** Organization the model is created in. Nothing renders when undefined. */
	organization: Organization | undefined;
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
	if (!organization) {
		return null;
	}
	const manageableProviderStates = providerStates.filter(
		canManageProviderModels,
	);

	return (
		<SelectProviderDropdown label="Add model" align={align}>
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
		</SelectProviderDropdown>
	);
};

type EmptyState = {
	message: string;
	description: string;
	/** Whether the empty state offers the Add model action. */
	offersAddModel: boolean;
};

const EMPTY_STATES: Record<AIModelState, EmptyState> = {
	active: {
		message: "No models configured",
		description: "Configured models will appear here.",
		offersAddModel: true,
	},
	retired: {
		message: "No retired models",
		description: "Models you retire will appear here.",
		offersAddModel: false,
	},
};

/** The empty state for the listed state. Only the admin view lists retired models. */
const emptyStateFor = (isAdminView: boolean, state: AIModelState): EmptyState =>
	EMPTY_STATES[isAdminView ? state : "active"];

type ModelsTableContentProps = {
	isLoading: boolean;
	/** The list failed to load. The error is shown above the table. */
	failed: boolean;
	/** No models are configured in the listed organizations. */
	isEmpty: boolean;
	/** Models are configured, but none match the filter. */
	noMatches: boolean;
	showOrganizations: boolean;
	/** What the table shows when the listed state has no models. */
	emptyState: EmptyState;
	/** Action offered when no models are configured, if emptyState offers it. */
	emptyCta: React.ReactNode;
	/** The rows of the current page. */
	children: React.ReactNode;
};

/** The models table's rows, or its loading, empty, or no-match state. */
const ModelsTableContent: React.FC<ModelsTableContentProps> = ({
	isLoading,
	failed,
	isEmpty,
	noMatches,
	showOrganizations,
	emptyState,
	emptyCta,
	children,
}) => {
	if (isLoading) {
		return <TableLoader />;
	}
	if (failed) {
		return null;
	}
	if (isEmpty) {
		return (
			<TableEmpty
				message={emptyState.message}
				description={emptyState.description}
				cta={emptyState.offersAddModel ? emptyCta : undefined}
			/>
		);
	}
	if (noMatches) {
		return (
			<TableEmpty
				message="No models match your filters"
				description={
					showOrganizations
						? "Try a different search term, organization, or provider."
						: "Try a different search term or provider."
				}
			/>
		);
	}
	return children;
};

type ModelsPaginationProps = {
	listing: ReturnType<typeof listModelRows>;
	/** Adds the unfiltered total to the count. */
	hasFilters: boolean;
	onPageChange: (page: number) => void;
};

/** The page controls and model count under the table. Nothing renders without matches. */
const ModelsPagination: React.FC<ModelsPaginationProps> = ({
	listing,
	hasFilters,
	onPageChange,
}) => {
	if (listing.filteredCount === 0) {
		return null;
	}
	return (
		<div className="flex items-center justify-between pt-4">
			<div className="flex-1">
				<PaginationWidgetBase
					currentPage={listing.clampedPage}
					pageSize={MODELS_PAGE_SIZE}
					totalRecords={listing.filteredCount}
					onPageChange={onPageChange}
					hasPreviousPage={listing.hasPreviousPage}
					hasNextPage={listing.hasNextPage}
				/>
			</div>
			<span className="text-xs text-content-secondary">
				Showing <strong className="font-medium">{listing.rows.length}</strong>{" "}
				of <strong className="font-medium">{listing.filteredCount}</strong>{" "}
				models
				{hasFilters && (
					<>
						{" "}
						(filtered from{" "}
						<strong className="font-medium">{listing.totalCount}</strong>)
					</>
				)}
			</span>
		</div>
	);
};

type ModelsPageViewProps = {
	filter: UseFilterResult;
	showOrganizations: boolean;
	isLoading: boolean;
	loadError: unknown;
	/** Every selected organization failed to load. The layout or loadError reports why. */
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
	const page = parsePageParam(searchParams.get(MODELS_PAGE_PARAM));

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

	const renderModelRow = (model: ChatModel) => {
		const modelOrganization = organizationOf(
			organizationByID,
			organization,
			model.organization_id,
		);
		return (
			<ModelRow
				key={model.id}
				model={model}
				organization={showOrganizations ? modelOrganization : undefined}
				providerLabel={providerLabelByModelId.get(model.id) ?? ""}
				providerTypeByID={providerTypeByID}
				providerIcon={providerIconByModelId.get(model.id)}
				hasProvider={hasProviderByModelId.get(model.id) ?? false}
				providerEnabled={providerEnabledByModelId.get(model.id) ?? false}
				onClick={() =>
					void navigate(
						organizationModelPath(modelOrganization, model.id, searchParams),
					)
				}
			/>
		);
	};
	const listing = isAdminView
		? listAIModelRows(
				aiModels,
				{ provider: providerFilter, search: searchQuery },
				page,
				(id) => organizationOf(organizationByID, organization, id),
				showOrganizations,
			)
		: listModelRows(
				filterModels(
					models,
					{ provider: providerFilter, search: searchQuery },
					providerNameByID,
					providerLabelByModelId,
				),
				models.length,
				page,
				renderModelRow,
			);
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
					<AddModelDropdown
						organization={addModelOrganization}
						providerStates={providerStates}
					/>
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
				<ModelsTableHeader
					showOrganizations={showOrganizations}
					isAdminView={isAdminView}
				/>
				<TableBody size="lg">
					<ModelsTableContent
						isLoading={isLoading}
						failed={Boolean(loadError) || modelsFailed}
						isEmpty={listing.totalCount === 0 && !organizationFilterMatchesNone}
						noMatches={listing.filteredCount === 0}
						showOrganizations={showOrganizations}
						emptyState={emptyStateFor(isAdminView, state)}
						emptyCta={
							addModelOrganization ? (
								<AddModelDropdown
									organization={addModelOrganization}
									providerStates={providerStates}
									align="start"
								/>
							) : undefined
						}
					>
						{listing.rows}
					</ModelsTableContent>
				</TableBody>
			</Table>
			<ModelsPagination
				listing={listing}
				hasFilters={hasFilters}
				onPageChange={handlePageChange}
			/>
		</div>
	);
};

export default ModelsPageView;
