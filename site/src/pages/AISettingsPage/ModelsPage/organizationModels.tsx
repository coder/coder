import { isAxiosError } from "axios";
import { createContext, useContext } from "react";
import { useQueries, useQuery } from "react-query";
import { type Location, useSearchParams } from "react-router";
import { chatModels } from "#/api/queries/chats";
import { organizationsPermissions } from "#/api/queries/organizations";
import type { Organization } from "#/api/typesGenerated";
import { useUnsavedChangesPrompt } from "#/hooks/useUnsavedChangesPrompt";
import { useDashboard } from "#/modules/dashboard/useDashboard";
import {
	canAccessOrganizationChatModelConfig,
	type OrganizationPermissions,
} from "#/modules/permissions/organizations";

export const modelOrganizationSearchParam = "org";

/** The request was refused or found nothing, so the user can't see it. */
export const isForbiddenOrNotFoundError = (error: unknown): boolean =>
	isAxiosError(error) &&
	(error.response?.status === 403 || error.response?.status === 404);

export const useAccessibleModelOrganizations = (
	organizations: readonly Organization[],
	/**
	 * Also lists organizations where the user can only read AI Governance
	 * models. Pass it where the models pages are reached, not elsewhere.
	 */
	aiGovernanceEnabled = false,
) => {
	const queries = useQueries({
		queries: organizations.map((organization) => chatModels(organization.id)),
	});
	const permissionsQuery = useQuery(
		organizationsPermissions(
			organizations.map((organization) => organization.id),
		),
	);
	const accessibleOrganizations = organizations.filter(
		(organization, index) =>
			(queries[index]?.data?.models?.length ?? 0) > 0 ||
			canAccessOrganizationChatModelConfig(
				permissionsQuery.data?.[organization.id],
			) ||
			(aiGovernanceEnabled &&
				Boolean(permissionsQuery.data?.[organization.id]?.viewAIModelConfigs)),
	);
	const requestError =
		queries.find(
			(query) => query.error && !isForbiddenOrNotFoundError(query.error),
		)?.error ?? permissionsQuery.error;
	const hasData = accessibleOrganizations.length > 0;

	return {
		organizations: accessibleOrganizations,
		permissionsByOrganization: permissionsQuery.data,
		// Only the first fetch of each organization blocks the layout. A refetch
		// of a failed one would otherwise swap the page for a loader on every
		// mount, and the remounted page would refetch it again.
		isLoading:
			queries.some((query) => !query.isFetched) || permissionsQuery.isLoading,
		error: hasData ? null : (requestError ?? null),
		partialError: hasData ? (requestError ?? null) : null,
	};
};

/**
 * Lists the organizations that the AI settings models pages show. These pages
 * also show organizations where the user can only read AI Governance models.
 */
export const useModelsPageOrganizations = () => {
	const { entitlements, organizations } = useDashboard();
	return useAccessibleModelOrganizations(
		organizations,
		entitlements.features.aibridge.enabled,
	);
};

/**
 * Loads the permissions of the organization the models pages show. Until they
 * load, it returns the same checks from the organization list, so a switch to
 * an organization doesn't swap the page for a loader and lose a form's values.
 */
export const useActiveOrganizationPermissions = (
	organization: Organization | undefined,
	permissionsByOrganization:
		| Readonly<Record<string, OrganizationPermissions | undefined>>
		| undefined,
) => {
	const listed = organization && permissionsByOrganization?.[organization.id];
	return useQuery({
		...organizationsPermissions(organization ? [organization.id] : undefined),
		enabled: organization !== undefined,
		placeholderData:
			organization && listed ? { [organization.id]: listed } : undefined,
	});
};

/**
 * Says whether the user can read AI Governance models in any organization,
 * which opens the models pages to them. It shares the permissions query of
 * `useAccessibleModelOrganizations`, and skips it when `enabled` is false.
 */
export const useCanReadAnyOrganizationAIModels = (enabled: boolean) => {
	const { entitlements, organizations } = useDashboard();
	const aiGovernanceEnabled = entitlements.features.aibridge.enabled;
	const permissionsQuery = useQuery({
		...organizationsPermissions(
			organizations.map((organization) => organization.id),
		),
		enabled: enabled && aiGovernanceEnabled,
	});
	return (
		aiGovernanceEnabled &&
		Object.values(permissionsQuery.data ?? {}).some(
			(permissions) => permissions?.viewAIModelConfigs,
		)
	);
};

type ModelOrganizationSelection = {
	organization: Organization | undefined;
	requestedOrganizationDenied: boolean;
};

export const selectModelOrganization = (
	organizations: readonly Organization[],
	requestedName: string | null,
): ModelOrganizationSelection => {
	const requestedOrganization =
		requestedName === null
			? undefined
			: organizations.find(
					(organization) => organization.name === requestedName,
				);

	return {
		organization:
			requestedOrganization ??
			organizations.find((organization) => organization.is_default) ??
			organizations[0],
		requestedOrganizationDenied:
			requestedName !== null && requestedOrganization === undefined,
	};
};

type ModelQueryState = {
	data: unknown;
	error: unknown;
};

export const splitModelQueryErrors = (
	...queries: readonly ModelQueryState[]
): { loadError: unknown; refetchError: unknown } => {
	const loadError =
		queries.find((query) => query.data === undefined && query.error)?.error ??
		null;
	return {
		loadError,
		refetchError: loadError
			? null
			: (queries.find((query) => query.error)?.error ?? null),
	};
};

type OrganizationModelsContextValue = {
	organization: Organization;
	accessibleOrganizations: readonly Organization[];
	permissions: OrganizationPermissions | undefined;
	permissionsByOrganization?: Readonly<
		Record<string, OrganizationPermissions | undefined>
	>;
	requestedOrganizationDenied: boolean;
	/** The deployment has the aibridge feature, which AI Governance models need. */
	aiGovernanceEnabled?: boolean;
};

export const OrganizationModelsContext =
	createContext<OrganizationModelsContextValue | null>(null);

export const useOrganizationModels = (): OrganizationModelsContextValue => {
	const context = useContext(OrganizationModelsContext);
	if (!context) {
		throw new Error(
			"useOrganizationModels must be used within OrganizationModelsLayout",
		);
	}
	return context;
};

export const selectModelOrganizationPath = (
	pathname: string,
	organization: Organization,
	searchParams?: URLSearchParams,
): string => {
	const next = new URLSearchParams(searchParams);
	next.set(modelOrganizationSearchParam, organization.name);
	return `${pathname}?${next.toString()}`;
};

/**
 * Says whether the user can create AI Governance models. The create endpoint
 * needs the aibridge feature, and reads the model back after saving it.
 */
export const canCreateAIModels = (
	permissions: OrganizationPermissions | undefined,
	aiGovernanceEnabled: boolean,
): boolean =>
	aiGovernanceEnabled &&
	Boolean(permissions?.createAIModelConfigs && permissions.viewAIModelConfigs);

/**
 * Says whether the user can add a model: as an AI Governance model, or as a
 * Coder Agents configuration.
 */
const canAddModel = (
	permissions: OrganizationPermissions | undefined,
	aiGovernanceEnabled: boolean,
): boolean =>
	Boolean(permissions?.createChatModelConfigs) ||
	canCreateAIModels(permissions, aiGovernanceEnabled);

/**
 * The add model page's two forms: one creates an AI Governance model with its
 * configurations, and the other creates a Coder Agents configuration.
 */
export type AddModelFormKind = "ai-governance" | "coder-agents";

/**
 * Says which form the add model page shows in an organization. A duplicate
 * stays a Coder Agents configuration when the user can create one.
 */
const addModelFormFor = (
	permissions: OrganizationPermissions | undefined,
	aiGovernanceEnabled: boolean,
	duplicating: boolean,
): AddModelFormKind =>
	canCreateAIModels(permissions, aiGovernanceEnabled) &&
	!(duplicating && permissions?.createChatModelConfigs)
		? "ai-governance"
		: "coder-agents";

/**
 * Lists the organizations where the add model page shows the `kind` form and
 * the user can save it, so a switch between them keeps the form's values. A
 * duplicate's source model belongs to one organization, so a duplicate lists
 * only the current organization.
 */
export const useAddModelFormOrganizations = (
	kind: AddModelFormKind,
): readonly Organization[] => {
	const {
		organization: current,
		accessibleOrganizations,
		permissionsByOrganization,
		aiGovernanceEnabled = false,
	} = useOrganizationModels();
	const [searchParams] = useSearchParams();
	const duplicating = searchParams.has("duplicate");
	return accessibleOrganizations.filter((organization) => {
		const permissions = permissionsByOrganization?.[organization.id];
		return (
			!(duplicating && organization.id !== current.id) &&
			canAddModel(permissions, aiGovernanceEnabled) &&
			addModelFormFor(permissions, aiGovernanceEnabled, duplicating) === kind
		);
	});
};

const organizationNameIn = (location: Location): string | null =>
	new URLSearchParams(location.search).get(modelOrganizationSearchParam);

/**
 * Asks before the user leaves an add model form with unsaved changes. Besides
 * leaving the page, a switch to an organization that shows the other form
 * counts, because the switch replaces the form. On the edit page, only
 * leaving the page counts.
 */
export const useAddModelFormPrompt = (
	enabled: boolean,
	kind: AddModelFormKind,
	editing = false,
) => {
	const { accessibleOrganizations } = useOrganizationModels();
	const sameFormOrganizations = useAddModelFormOrganizations(kind);
	return useUnsavedChangesPrompt(
		enabled,
		({ currentLocation, nextLocation }) => {
			if (currentLocation.pathname !== nextLocation.pathname) {
				return true;
			}
			const [current, next] = [currentLocation, nextLocation].map(
				(location) =>
					selectModelOrganization(
						accessibleOrganizations,
						organizationNameIn(location),
					).organization,
			);
			return (
				!editing &&
				current?.id !== next?.id &&
				!sameFormOrganizations.some(
					(organization) => organization.id === next?.id,
				)
			);
		},
	);
};

export const creatableModelOrganizations = (
	organizations: readonly Organization[],
	permissionsByOrganization: Readonly<
		Record<string, OrganizationPermissions | undefined>
	> = {},
	aiGovernanceEnabled = false,
): readonly Organization[] =>
	organizations.filter((organization) =>
		canAddModel(
			permissionsByOrganization[organization.id],
			aiGovernanceEnabled,
		),
	);

/**
 * The organization Add model creates in: the active one when it is listed and
 * allows it, otherwise the first listed one that does.
 */
export const addModelOrganizationFor = (
	activeOrganization: Organization,
	activePermissions: OrganizationPermissions | undefined,
	listedOrganizations: readonly Organization[],
	permissionsByOrganization?: Readonly<
		Record<string, OrganizationPermissions | undefined>
	>,
	aiGovernanceEnabled = false,
): Organization | undefined =>
	canAddModel(activePermissions, aiGovernanceEnabled) &&
	listedOrganizations.some((org) => org.id === activeOrganization.id)
		? activeOrganization
		: creatableModelOrganizations(
				listedOrganizations,
				permissionsByOrganization,
				aiGovernanceEnabled,
			)[0];

const organizationModelSettingsPath = (
	organization: Organization,
	suffix: string,
	searchParams?: URLSearchParams,
): string => {
	const next = new URLSearchParams(searchParams);
	next.set(modelOrganizationSearchParam, organization.name);
	return `/ai/settings/models${suffix}?${next.toString()}`;
};

export const organizationModelsPath = (
	organization: Organization,
	searchParams?: URLSearchParams,
): string => organizationModelSettingsPath(organization, "", searchParams);

export const organizationAddModelPath = (
	organization: Organization,
	searchParams?: URLSearchParams,
): string => organizationModelSettingsPath(organization, "/add", searchParams);

export const organizationModelPath = (
	organization: Organization,
	modelId: string,
	searchParams?: URLSearchParams,
): string =>
	organizationModelSettingsPath(
		organization,
		`/${encodeURIComponent(modelId)}`,
		searchParams,
	);

/**
 * The search param that names the Coder Agents configuration whose panel opens
 * on an AI Governance model's page.
 */
export const CONFIGURATION_SEARCH_PARAM = "configuration";

/**
 * Path to an AI Governance model's page. The fixed segment keeps it apart from
 * organizationModelPath, whose ID is a Coder Agents configuration.
 */
export const organizationAIModelPath = (
	organization: Organization,
	aiModelId: string,
	searchParams?: URLSearchParams,
): string =>
	organizationModelSettingsPath(
		organization,
		`/governance/${encodeURIComponent(aiModelId)}`,
		searchParams,
	);

export const useOrganizationModelsPath = (): string => {
	const { organization } = useOrganizationModels();
	const [searchParams] = useSearchParams();
	return organizationModelsPath(organization, searchParams);
};

/**
 * Whether the page lists AI Governance models instead of Coder Agents models.
 * It needs the AI Governance license, whose endpoints refuse requests without
 * it, and AI Governance read access in every listed organization, so one
 * table never mixes the two kinds of rows.
 */
export const canUseAdminView = (
	aiGovernanceLicensed: boolean,
	listedOrganizations: readonly Organization[],
	permissionsByOrganization?: Readonly<
		Record<string, OrganizationPermissions | undefined>
	>,
): boolean =>
	aiGovernanceLicensed &&
	listedOrganizations.length > 0 &&
	listedOrganizations.every(
		(org) => permissionsByOrganization?.[org.id]?.viewAIModelConfigs === true,
	);
