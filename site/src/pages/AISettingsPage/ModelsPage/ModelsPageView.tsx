import { useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router";
import type { ChatModel, Organization } from "#/api/typesGenerated";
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
import { useSearchParamsKey } from "#/hooks/useSearchParamsKey";
import {
	MODELS_PAGE_PARAM,
	ModelsFilter,
} from "#/modules/aiModels/ModelsFilter";
import { ProviderIcon } from "#/modules/aiModels/ProviderIcon";
import {
	canManageProviderModels,
	type ProviderState,
} from "#/modules/aiModels/providerStates";
import { SelectProviderDropdown } from "#/pages/AISettingsPage/components/SelectProviderDropdown";
import { docs } from "#/utils/docs";
import { paginateItems } from "#/utils/paginateItems";
import { ModelRow } from "./components/ModelRow";
import { filterModels, parseModelsFilter } from "./modelsList";
import {
	organizationAddModelPath,
	organizationModelPath,
	useOrganizationModels,
} from "./organizationModels";

const MODELS_PAGE_SIZE = 10;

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

type ModelsTableContentProps = {
	isLoading: boolean;
	/** The list failed to load. The error is shown above the table. */
	failed: boolean;
	/** No models are configured in the listed organizations. */
	isEmpty: boolean;
	/** Models are configured, but none match the filter. */
	noMatches: boolean;
	showOrganizations: boolean;
	/** Action offered when no models are configured. */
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
				message="No models configured"
				description="Configured models will appear here."
				cta={emptyCta}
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
	providerStates,
	providerTypeByID,
	providerNameByID,
	organizationFilterMatchesNone,
	addModelOrganization,
}) => {
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const { organization, accessibleOrganizations } = useOrganizationModels();

	const filters = parseModelsFilter(filter.query);
	const page = useSearchParamsKey({ key: MODELS_PAGE_PARAM });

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
		filters,
		providerNameByID,
		providerLabelByModelId,
	);

	const { pagedItems, clampedPage } = paginateItems(
		filteredModels,
		MODELS_PAGE_SIZE,
		Number.parseInt(page.value, 10) || 1,
	);

	const hasModels = models.length > 0;
	const hasFilters =
		filters.search.length > 0 || filters.provider !== undefined;

	const handlePageChange = (newPage: number) => {
		if (newPage <= 1) {
			page.deleteValue();
		} else {
			page.setValue(String(newPage));
		}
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
					<ModelsTableContent
						isLoading={isLoading}
						failed={Boolean(loadError) || modelsFailed}
						isEmpty={!hasModels && !organizationFilterMatchesNone}
						noMatches={filteredModels.length === 0}
						showOrganizations={showOrganizations}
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
						{pagedItems.map((model) => {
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
						})}
					</ModelsTableContent>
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
