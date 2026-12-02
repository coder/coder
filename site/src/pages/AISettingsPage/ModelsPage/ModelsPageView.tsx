import { ChevronDownIcon, PlusIcon, SearchIcon } from "lucide-react";
import { useId, useMemo } from "react";
import { useNavigate, useSearchParams } from "react-router";
import type { ChatModel } from "#/api/typesGenerated";
import { ErrorAlert } from "#/components/Alert/ErrorAlert";
import { Button } from "#/components/Button/Button";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuTrigger,
} from "#/components/DropdownMenu/DropdownMenu";
import {
	InputGroup,
	InputGroupAddon,
	InputGroupInput,
} from "#/components/InputGroup/InputGroup";
import { OrganizationField } from "#/components/OrganizationAutocomplete/OrganizationAutocomplete";
import { PaginationWidgetBase } from "#/components/PaginationWidget/PaginationWidgetBase";
import {
	Select,
	SelectContent,
	SelectItem,
	SelectTrigger,
	SelectValue,
} from "#/components/Select/Select";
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
	organizationAddModelPath,
	organizationModelPath,
	selectModelOrganizationPath,
	useOrganizationModels,
} from "./organizationModels";

const MODELS_PAGE_SIZE = 10;
const ALL_PROVIDERS_VALUE = "all";
const PROVIDER_PARAM = "provider";
const SEARCH_PARAM = "search";
const PAGE_PARAM = "page";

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

const AddModelDropdown: React.FC<{
	providerStates: readonly ProviderState[];
	align?: "start" | "end";
}> = ({ providerStates, align = "end" }) => {
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const { organization } = useOrganizationModels();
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
	isLoading: boolean;
	loadError: unknown;
	refetchError: unknown;
	models: readonly ChatModel[];
	providerStates: readonly ProviderState[];
	providerTypeByID: ReadonlyMap<string, string>;
	canCreateModel: boolean;
};

const ModelsPageView: React.FC<ModelsPageViewProps> = ({
	isLoading,
	loadError,
	refetchError,
	models,
	providerStates,
	providerTypeByID,
	canCreateModel,
}) => {
	const navigate = useNavigate();
	const [searchParams] = useSearchParams();
	const { organization, accessibleOrganizations } = useOrganizationModels();
	const providerFilterId = useId();

	// Keep filter state in the URL so it persists across navigation.
	const providerFilter =
		searchParams.get(PROVIDER_PARAM) ?? ALL_PROVIDERS_VALUE;
	const isProviderFiltered = providerFilter !== ALL_PROVIDERS_VALUE;
	const searchQuery = searchParams.get(SEARCH_PARAM) ?? "";
	const rawPage = Number.parseInt(searchParams.get(PAGE_PARAM) ?? "1", 10);
	const page = Number.isNaN(rawPage) || rawPage <= 0 ? 1 : rawPage;

	const updateSearchParams = useUpdateSearchParams();

	const providerKeyByModelId = useMemo(() => {
		const map = new Map<string, string>();
		for (const providerState of providerStates) {
			for (const providerModel of providerState.models) {
				map.set(providerModel.id, providerState.key);
			}
		}
		return map;
	}, [providerStates]);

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
		const normalizedQuery = searchQuery.trim().toLowerCase();
		return models.filter((model) => {
			if (
				providerFilter !== ALL_PROVIDERS_VALUE &&
				providerKeyByModelId.get(model.id) !== providerFilter
			) {
				return false;
			}
			if (normalizedQuery.length === 0) {
				return true;
			}
			const haystack = [
				model.display_name,
				model.model,
				providerLabelByModelId.get(model.id) ?? "",
			]
				.join(" ")
				.toLowerCase();
			return haystack.includes(normalizedQuery);
		});
	}, [
		models,
		providerFilter,
		providerKeyByModelId,
		providerLabelByModelId,
		searchQuery,
	]);

	const { pagedItems, clampedPage, hasPreviousPage, hasNextPage } =
		paginateItems(filteredModels, MODELS_PAGE_SIZE, page);

	const hasModels = models.length > 0;
	const hasFilters =
		searchQuery.trim().length > 0 || providerFilter !== ALL_PROVIDERS_VALUE;

	const handleSearchChange = (value: string) => {
		updateSearchParams((params) => {
			if (value) {
				params.set(SEARCH_PARAM, value);
			} else {
				params.delete(SEARCH_PARAM);
			}
			params.delete(PAGE_PARAM);
		});
	};

	const handleProviderChange = (value: string) => {
		updateSearchParams((params) => {
			if (value && value !== ALL_PROVIDERS_VALUE) {
				params.set(PROVIDER_PARAM, value);
			} else {
				params.delete(PROVIDER_PARAM);
			}
			params.delete(PAGE_PARAM);
		});
	};

	const handlePageChange = (newPage: number) => {
		updateSearchParams((params) => {
			if (newPage <= 1) {
				params.delete(PAGE_PARAM);
			} else {
				params.set(PAGE_PARAM, String(newPage));
			}
		});
	};

	return (
		<div>
			<SettingsHeader
				actions={
					canCreateModel ? (
						<AddModelDropdown providerStates={providerStates} />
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
			{(loadError ?? refetchError) != null && (
				<div className="mb-4">
					<ErrorAlert error={loadError ?? refetchError} />
				</div>
			)}
			<div className="mb-4 flex flex-col gap-2 sm:flex-row sm:items-center">
				<div className="flex-1">
					<InputGroup>
						<InputGroupAddon>
							<SearchIcon />
						</InputGroupAddon>
						<InputGroupInput
							type="search"
							placeholder="Search models..."
							aria-label="Search models"
							value={searchQuery}
							onChange={(e) => handleSearchChange(e.target.value)}
						/>
					</InputGroup>
				</div>
				{accessibleOrganizations.length > 1 && (
					<OrganizationField
						id="models-organization"
						organization={organization}
						organizations={accessibleOrganizations}
						labelPosition="inline"
						className="w-full sm:w-60"
						triggerClassName="w-full sm:w-60"
						optionsTabbable
						onChange={(nextOrganization) => {
							void navigate(
								selectModelOrganizationPath(
									"/ai/settings/models",
									nextOrganization,
									searchParams,
								),
							);
						}}
					/>
				)}
				<Select value={providerFilter} onValueChange={handleProviderChange}>
					<SelectTrigger
						// Radix's combobox trigger takes no name from its content. With
						// all providers shown, only the label shows, but the name keeps
						// the value.
						aria-label={isProviderFiltered ? undefined : "Provider: All"}
						aria-labelledby={
							isProviderFiltered
								? `${providerFilterId}-label ${providerFilterId}-value`
								: undefined
						}
						className="w-full shadow-none sm:w-60 justify-start gap-1"
					>
						{isProviderFiltered ? (
							<>
								<span id={`${providerFilterId}-label`}>Provider:</span>
								<span id={`${providerFilterId}-value`} className="mr-auto">
									<SelectValue />
								</span>
							</>
						) : (
							<span className="mr-auto">Provider</span>
						)}
					</SelectTrigger>
					<SelectContent>
						<SelectItem value={ALL_PROVIDERS_VALUE}>All</SelectItem>
						{providerStates.map((providerState) => (
							<SelectItem key={providerState.key} value={providerState.key}>
								<span className="flex items-center gap-2">
									<ProviderIcon
										provider={providerState.provider}
										icon={providerState.providerDescriptor.icon}
									/>
									{providerState.label}
								</span>
							</SelectItem>
						))}
					</SelectContent>
				</Select>
			</div>
			<Table className="table-fixed" aria-label="Models">
				<TableHeader>
					<TableRow>
						<TableHead className="w-1/3">Name</TableHead>
						<TableHead className="w-1/4">Provider</TableHead>
						<TableHead className="w-1/4">Context limit</TableHead>
						<TableHead className="w-12">
							<span className="sr-only">Open model</span>
						</TableHead>
					</TableRow>
				</TableHeader>
				<TableBody size="lg">
					{isLoading ? (
						<TableLoader />
					) : loadError != null ? null : !hasModels ? (
						<TableEmpty
							message="No models configured"
							description="Configured models will appear here."
							cta={
								canCreateModel ? (
									<AddModelDropdown
										providerStates={providerStates}
										align="start"
									/>
								) : undefined
							}
						/>
					) : filteredModels.length === 0 ? (
						<TableEmpty
							message="No models match your filters"
							description="Try a different search term or provider."
						/>
					) : (
						pagedItems.map((model) => (
							<ModelRow
								key={model.id}
								model={model}
								providerLabel={providerLabelByModelId.get(model.id) ?? ""}
								providerTypeByID={providerTypeByID}
								providerIcon={providerIconByModelId.get(model.id)}
								hasProvider={hasProviderByModelId.get(model.id) ?? false}
								providerEnabled={
									providerEnabledByModelId.get(model.id) ?? false
								}
								onClick={() =>
									void navigate(
										organizationModelPath(organization, model.id, searchParams),
									)
								}
							/>
						))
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
