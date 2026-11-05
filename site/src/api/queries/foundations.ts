import {
	mutationOptions,
	type QueryClient,
	queryOptions,
	skipToken,
} from "react-query";
import { API, type FoundationImpactAction } from "#/api/api";
import { getErrorStatus } from "#/api/errors";
import type * as TypesGen from "#/api/typesGenerated";
import {
	invalidateTemplateListQueries,
	invalidateTemplateQueries,
	templateKey,
} from "./templates";

const foundationsRootKey = ["foundations"] as const;
const foundationListsKey = [...foundationsRootKey, "list"] as const;
const foundationDetailsKey = [...foundationsRootKey, "detail"] as const;

export const foundationKey = (foundationId: string) =>
	[...foundationDetailsKey, foundationId] as const;

const foundationVersionsKey = (foundationId: string) =>
	[...foundationKey(foundationId), "versions"] as const;

const foundationBuildsKey = (foundationId: string) =>
	[...foundationKey(foundationId), "builds"] as const;

const foundationImpactsKey = (foundationId: string) =>
	[...foundationKey(foundationId), "impact"] as const;

const foundationOutputSnapshotsKey = (foundationId: string) =>
	[...foundationKey(foundationId), "snapshots"] as const;

// Switch impacts compare two foundations' outputs, so they live outside any
// single foundation's key.
const foundationSwitchImpactsKey = [
	...foundationsRootKey,
	"switch-impact",
] as const;

const templateFoundationSwitchImpactsKey = (templateId: string) =>
	[...foundationSwitchImpactsKey, templateId] as const;

/**
 * @param organization Can be the organization's ID or name
 */
export const foundationsKey = (organization: string) =>
	[...foundationListsKey, organization] as const;

/**
 * @param organization Can be the organization's ID or name
 */
export const foundations = (organization: string) =>
	queryOptions({
		queryKey: foundationsKey(organization),
		queryFn: () => API.experimental.getFoundations(organization),
	});

export const foundation = (foundationId: string) =>
	queryOptions({
		queryKey: foundationKey(foundationId),
		queryFn: () => API.experimental.getFoundation(foundationId),
	});

/**
 * Fetches the foundation that a template or workspace build names, while the
 * foundations experiment is enabled. Users who cannot read the foundation get
 * a 404, so callers render the foundation only when the query has data.
 */
export const linkedFoundation = (
	experiments: readonly TypesGen.Experiment[],
	foundationId: string | undefined,
) => ({
	...foundation(foundationId ?? ""),
	enabled: experiments.includes("foundations") && foundationId !== undefined,
});

export const foundationVersions = (foundationId: string) =>
	queryOptions({
		queryKey: foundationVersionsKey(foundationId),
		queryFn: () => API.experimental.getFoundationVersions(foundationId),
	});

export const foundationVersionKey = (foundationId: string, versionId: string) =>
	[...foundationVersionsKey(foundationId), versionId] as const;

export const foundationVersion = (foundationId: string, versionId: string) =>
	queryOptions({
		queryKey: foundationVersionKey(foundationId, versionId),
		queryFn: () =>
			API.experimental.getFoundationVersion(foundationId, versionId),
	});

export const foundationBuilds = (
	foundationId: string,
	pagination?: TypesGen.Pagination,
) =>
	queryOptions({
		queryKey: [...foundationBuildsKey(foundationId), pagination],
		queryFn: () =>
			API.experimental.getFoundationBuilds(foundationId, pagination),
	});

export const foundationBuild = (foundationId: string, buildId: string) =>
	queryOptions({
		queryKey: [...foundationBuildsKey(foundationId), buildId],
		queryFn: () => API.experimental.getFoundationBuild(foundationId, buildId),
	});

export const foundationImpactKey = (
	foundationId: string,
	action: FoundationImpactAction,
	versionId?: string,
) => [...foundationImpactsKey(foundationId), action, versionId] as const;

export const foundationImpact = (
	foundationId: string,
	action: FoundationImpactAction,
	versionId?: string,
) =>
	queryOptions({
		queryKey: foundationImpactKey(foundationId, action, versionId),
		queryFn: () =>
			API.experimental.getFoundationImpact(foundationId, action, versionId),
	});

export const foundationOutputSnapshots = (foundationId: string) =>
	queryOptions({
		queryKey: foundationOutputSnapshotsKey(foundationId),
		queryFn: () => API.experimental.getFoundationOutputSnapshots(foundationId),
	});

/** Keys the impact of switching a template to the given foundation. */
export const templateFoundationSwitchImpactKey = (
	templateId: string,
	foundationId: string | undefined,
) => [...templateFoundationSwitchImpactsKey(templateId), foundationId] as const;

/**
 * @param foundationId The foundation to switch to. The query stays idle until
 * one is chosen.
 */
export const templateFoundationSwitchImpact = (
	templateId: string,
	foundationId: string | undefined,
) =>
	queryOptions({
		queryKey: templateFoundationSwitchImpactKey(templateId, foundationId),
		queryFn: foundationId
			? () =>
					API.experimental.getTemplateFoundationSwitchImpact(
						templateId,
						foundationId,
					)
			: skipToken,
	});

const invalidateFoundationLists = (queryClient: QueryClient) =>
	queryClient.invalidateQueries({ queryKey: foundationListsKey });

/**
 * Refreshes the queries built from a foundation's own fields, but not its
 * builds or versions. Impact depends on its state, latest version, and destroy
 * protection.
 */
const invalidateFoundation = (queryClient: QueryClient, foundationId: string) =>
	Promise.all([
		queryClient.invalidateQueries({
			queryKey: foundationKey(foundationId),
			exact: true,
		}),
		queryClient.invalidateQueries({
			queryKey: foundationImpactsKey(foundationId),
		}),
		invalidateFoundationLists(queryClient),
	]);

const invalidateFoundationAndBuilds = (
	queryClient: QueryClient,
	foundationId: string,
) =>
	Promise.all([
		invalidateFoundation(queryClient, foundationId),
		queryClient.invalidateQueries({
			queryKey: foundationBuildsKey(foundationId),
		}),
	]);

/**
 * Refreshes templates whose foundation the server cleared. Queries keyed by
 * template name are left to refetch on mount, because their keys need the
 * organization name, which foundations do not carry.
 */
const invalidateDetachedTemplates = (
	queryClient: QueryClient,
	templateIds: readonly string[],
) =>
	Promise.all([
		invalidateTemplateListQueries(queryClient),
		...templateIds.map((templateId) =>
			queryClient.invalidateQueries({ queryKey: templateKey(templateId) }),
		),
	]);

/**
 * Refreshes what a finished build changed: the foundation's status, outputs,
 * and active build, its builds, and after an Apply or Destroy, its snapshot
 * usage and every switch impact. Call it when the build's log stream closes.
 */
export const invalidateFinishedFoundationBuild = async (
	queryClient: QueryClient,
	build: TypesGen.FoundationBuild,
) => {
	await invalidateFoundationAndBuilds(queryClient, build.foundation_id);
	// Apply and Destroy replace the current snapshot and its outputs, which
	// any switch to or from this foundation compares. A Plan changes neither.
	if (build.action !== "plan") {
		await Promise.all([
			queryClient.invalidateQueries({
				queryKey: foundationOutputSnapshotsKey(build.foundation_id),
			}),
			queryClient.invalidateQueries({ queryKey: foundationSwitchImpactsKey }),
		]);
	}
	// A Destroy queued by deleting the foundation detaches its templates when
	// it succeeds.
	if (build.delete_on_success) {
		await invalidateDetachedTemplates(queryClient, build.template_ids);
	}
};

/**
 * @param organization Can be the organization's ID or name
 */
export const createFoundation = (
	queryClient: QueryClient,
	organization: string,
) =>
	mutationOptions({
		mutationFn: (req: TypesGen.CreateFoundationRequest) =>
			API.experimental.createFoundation(organization, req),
		onSuccess: () => invalidateFoundationLists(queryClient),
	});

export const updateFoundation = (
	queryClient: QueryClient,
	foundationId: string,
) =>
	mutationOptions({
		mutationFn: (req: TypesGen.UpdateFoundationRequest) =>
			API.experimental.updateFoundation(foundationId, req),
		onSuccess: () => invalidateFoundation(queryClient, foundationId),
	});

export const createFoundationVersion = (
	queryClient: QueryClient,
	foundationId: string,
) =>
	mutationOptions({
		mutationFn: (req: TypesGen.CreateFoundationVersionRequest) =>
			API.experimental.createFoundationVersion(foundationId, req),
		onSuccess: () =>
			Promise.all([
				invalidateFoundation(queryClient, foundationId),
				queryClient.invalidateQueries({
					queryKey: foundationVersionsKey(foundationId),
					exact: true,
				}),
			]),
	});

export const createFoundationBuild = (
	queryClient: QueryClient,
	foundationId: string,
) =>
	mutationOptions({
		mutationFn: (req: TypesGen.CreateFoundationBuildRequest) =>
			API.experimental.createFoundationBuild(foundationId, req),
		onSuccess: () => invalidateFoundationAndBuilds(queryClient, foundationId),
		// A conflict means the foundation, its impact, or its builds changed
		// since they were fetched, for example another build took the fence.
		onError: (error) =>
			getErrorStatus(error) === 409
				? invalidateFoundationAndBuilds(queryClient, foundationId)
				: undefined,
	});

export const cancelFoundationBuild = (
	queryClient: QueryClient,
	foundationId: string,
) =>
	mutationOptions({
		mutationFn: (buildId: string) =>
			API.experimental.cancelFoundationBuild(foundationId, buildId),
		onSuccess: () => invalidateFoundationAndBuilds(queryClient, foundationId),
	});

export const downloadFoundationBuildState = (foundationId: string) =>
	mutationOptions({
		mutationFn: (buildId: string) =>
			API.experimental.downloadFoundationBuildState(foundationId, buildId),
	});

export const reconcileFoundation = (
	queryClient: QueryClient,
	foundationId: string,
) =>
	mutationOptions({
		mutationFn: (req: TypesGen.ReconcileFoundationRequest) =>
			API.experimental.reconcileFoundation(foundationId, req),
		onSuccess: () => invalidateFoundation(queryClient, foundationId),
	});

export const deleteFoundation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: (foundation: TypesGen.Foundation) =>
			API.experimental.deleteFoundation(foundation.id),
		onSuccess: async (destroyBuild, foundation) => {
			// A foundation that still has infrastructure is deleted once the
			// queued Destroy succeeds.
			if (destroyBuild) {
				await invalidateFoundationAndBuilds(queryClient, foundation.id);
				return;
			}
			queryClient.removeQueries({ queryKey: foundationKey(foundation.id) });
			const attachedTemplateIds = foundation.templates
				.filter((template) => template.associated)
				.map((template) => template.id);
			await Promise.all([
				invalidateFoundationLists(queryClient),
				invalidateDetachedTemplates(queryClient, attachedTemplateIds),
			]);
		},
	});

/**
 * Refreshes every foundation's list entries and details. Foundations list the
 * templates attached to them, so any change to a template's foundation changes
 * them. Switch impacts are left alone, since they belong to a template.
 */
export const invalidateFoundations = (queryClient: QueryClient) =>
	Promise.all([
		invalidateFoundationLists(queryClient),
		queryClient.invalidateQueries({ queryKey: foundationDetailsKey }),
	]);

const invalidateTemplateFoundation = (
	queryClient: QueryClient,
	template: TypesGen.Template,
) =>
	Promise.all([
		invalidateTemplateQueries(queryClient, template),
		// Both the previous and the new foundation list the template and count
		// its workspaces, and the previous one is not known here.
		invalidateFoundations(queryClient),
		// Not refetched now: an active query for the switch just made would get
		// a 400, since the template now uses that foundation.
		queryClient.invalidateQueries({
			queryKey: templateFoundationSwitchImpactsKey(template.id),
			refetchType: "none",
		}),
	]);

type AttachTemplateFoundationArgs = {
	templateId: string;
	foundationId: string;
};

/**
 * Attaches a template to a foundation, or switches it from its current one.
 */
export const attachTemplateFoundation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({ templateId, foundationId }: AttachTemplateFoundationArgs) =>
			API.experimental.attachTemplateFoundation(templateId, {
				foundation_id: foundationId,
			}),
		onSuccess: (template) =>
			invalidateTemplateFoundation(queryClient, template),
	});

export const detachTemplateFoundation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: (templateId: string) =>
			API.experimental.detachTemplateFoundation(templateId),
		onSuccess: (template) =>
			invalidateTemplateFoundation(queryClient, template),
	});
