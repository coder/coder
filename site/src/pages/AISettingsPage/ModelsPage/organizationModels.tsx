import { isAxiosError } from "axios";
import { createContext, useContext } from "react";
import { useQueries, useQuery } from "react-query";
import { useSearchParams } from "react-router";
import { chatModels } from "#/api/queries/chats";
import { organizationsPermissions } from "#/api/queries/organizations";
import type { Organization } from "#/api/typesGenerated";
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
			),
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

export const creatableModelOrganizations = (
	organizations: readonly Organization[],
	permissionsByOrganization?: Readonly<
		Record<string, OrganizationPermissions | undefined>
	>,
): readonly Organization[] =>
	organizations.filter(
		(organization) =>
			permissionsByOrganization?.[organization.id]?.createChatModelConfigs,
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
): Organization | undefined =>
	activePermissions?.createChatModelConfigs &&
	listedOrganizations.some((org) => org.id === activeOrganization.id)
		? activeOrganization
		: creatableModelOrganizations(
				listedOrganizations,
				permissionsByOrganization,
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
