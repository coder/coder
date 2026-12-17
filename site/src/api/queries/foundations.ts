import {
	infiniteQueryOptions,
	mutationOptions,
	type QueryClient,
	queryOptions,
} from "react-query";
import { API } from "#/api/api";
import { getErrorStatus } from "#/api/errors";
import type {
	CreateFoundationPlanRequest,
	CreateFoundationRequest,
	CreateFoundationVersionRequest,
	DeleteFoundationOptions,
	Foundation,
	FoundationBuild,
	Template,
	UpdateFoundationRequest,
} from "#/api/typesGenerated";
import { isActiveFoundationBuild } from "#/modules/foundations/foundationBuildStatus";
import type { FileTree } from "#/utils/filetree";
import type { TarReader } from "#/utils/tar";
import { generateVersionFiles } from "#/utils/templateVersion";
import {
	invalidateTemplateListQueries,
	templateByNameKey,
	templateKey,
} from "./templates";

const buildPollInterval = 5_000;
const overviewBuildsPollInterval = 30_000;
const buildsPageSize = 25;
const versionsPageSize = 25;

/** Whether a read failed because the resource is gone or out of reach. */
const isRefusedRead = (error: unknown) => {
	const status = getErrorStatus(error);
	return status === 403 || status === 404;
};

const foundationsKey = ["foundations"] as const;

/** The key of the foundations of an organization. */
export const foundationsByOrganizationKey = (organization: string) =>
	[...foundationsKey, "organization", organization] as const;

/** Reads the foundations of an organization. */
export const foundations = (organization: string) =>
	queryOptions({
		queryKey: foundationsByOrganizationKey(organization),
		queryFn: () => API.experimental.getFoundations(organization),
	});

/** Creates a foundation and reads its organization's foundations again. */
export const createFoundation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({
			organization,
			request,
		}: {
			organization: string;
			request: CreateFoundationRequest;
		}) => API.experimental.createFoundation(organization, request),
		onSuccess: async (_, { organization }) => {
			await queryClient.invalidateQueries({
				queryKey: foundationsByOrganizationKey(organization),
			});
		},
	});

/** The key of one foundation; the keys of its builds and versions extend it. */
export const foundationKey = (organization: string, foundation: string) =>
	[...foundationsKey, "foundation", organization, foundation] as const;

/**
 * Reads a foundation. When its in-progress build changed since the last
 * read, its build lists are read again.
 *
 * @param foundation Can be the foundation's name or ID
 */
export const foundation = (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
) =>
	queryOptions({
		queryKey: foundationKey(organization, foundation),
		queryFn: async () => {
			const previous = queryClient.getQueryData<Foundation>(
				foundationKey(organization, foundation),
			);
			const next = await API.experimental.getFoundation(
				organization,
				foundation,
			);
			if (
				previous &&
				previous.in_progress_build_id !== next.in_progress_build_id
			) {
				void queryClient.invalidateQueries({
					queryKey: foundationBuildsKey(organization, foundation),
				});
			}
			return next;
		},
		refetchOnWindowFocus: true,
	});

/**
 * Updates a foundation. A rename reads it under its new name; the caller
 * drops the old name's queries once it has moved to the new URL.
 */
export const updateFoundation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({
			organization,
			foundation,
			request,
		}: {
			organization: string;
			foundation: string;
			request: UpdateFoundationRequest;
		}) => API.experimental.updateFoundation(organization, foundation, request),
		onSuccess: async (updated, { organization, foundation, request }) => {
			await Promise.all([
				queryClient.invalidateQueries({
					queryKey: foundationsByOrganizationKey(organization),
				}),
				queryClient.invalidateQueries({
					queryKey: foundationKey(
						organization,
						request.name === undefined ? foundation : updated.name,
					),
					exact: true,
				}),
			]);
		},
	});

/** Deletes a foundation. A refused delete reads the foundation again. */
export const deleteFoundation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({
			organization,
			foundation,
			options,
		}: {
			organization: string;
			foundation: string;
			options: DeleteFoundationOptions;
		}) => API.experimental.deleteFoundation(organization, foundation, options),
		onSuccess: async (_, { organization }) => {
			await queryClient.invalidateQueries({
				queryKey: foundationsByOrganizationKey(organization),
			});
		},
		onError: async (_, { organization, foundation }) => {
			await queryClient.invalidateQueries({
				queryKey: foundationKey(organization, foundation),
				exact: true,
			});
		},
	});

const foundationBuildReadsKey = (organization: string, foundation: string) =>
	[...foundationKey(organization, foundation), "build"] as const;

/**
 * The key of one build, read by its ID or by its number; the two forms are
 * separate entries, and invalidating `foundationKey` covers both.
 */
export const foundationBuildKey = (
	organization: string,
	foundation: string,
	build: string,
) => [...foundationBuildReadsKey(organization, foundation), build] as const;

/**
 * Reads a build, again on an interval while its job is active or while it is
 * a Plan that waits for an apply or destroy to finish, until a read is
 * refused. When the foundation's in-progress build completes, the foundation
 * is read again.
 *
 * @param build Can be the build's ID or number
 */
export const foundationBuild = (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
	build: string,
) =>
	queryOptions({
		queryKey: foundationBuildKey(organization, foundation, build),
		queryFn: async () => {
			const result = await API.experimental.getFoundationBuild(
				organization,
				foundation,
				build,
			);
			const cached = queryClient.getQueryData<Foundation>(
				foundationKey(organization, foundation),
			);
			if (
				cached?.in_progress_build_id === result.id &&
				!isActiveFoundationBuild(result)
			) {
				// Awaited so that the finished build and the foundation that no
				// longer names it reach the page together.
				await queryClient.invalidateQueries({
					queryKey: foundationKey(organization, foundation),
					exact: true,
				});
			}
			return result;
		},
		refetchInterval: ({ state }) =>
			!isRefusedRead(state.error) &&
			state.data !== undefined &&
			(isActiveFoundationBuild(state.data) ||
				state.data.plan_review?.blocked_reason === "build_in_progress")
				? buildPollInterval
				: false,
	});

const foundationBuildsKey = (organization: string, foundation: string) =>
	[...foundationKey(organization, foundation), "builds"] as const;

/** The key of the first page of a foundation's builds. */
export const latestFoundationBuildsKey = (
	organization: string,
	foundation: string,
) => [...foundationBuildsKey(organization, foundation), "latest"] as const;

/** The key of the pages of a foundation's builds. */
export const infiniteFoundationBuildsKey = (
	organization: string,
	foundation: string,
) => [...foundationBuildsKey(organization, foundation), "infinite"] as const;

/**
 * Reads a foundation's builds a page at a time, newest first, again on an
 * interval while a listed build is active, until a read is refused.
 */
export const infiniteFoundationBuilds = (
	organization: string,
	foundation: string,
) =>
	infiniteQueryOptions({
		queryKey: infiniteFoundationBuildsKey(organization, foundation),
		initialPageParam: 0,
		getNextPageParam: (lastPage: FoundationBuild[], pages) =>
			lastPage.length < buildsPageSize
				? undefined
				: pages.length * buildsPageSize,
		queryFn: ({ pageParam }) =>
			API.experimental.getFoundationBuilds(organization, foundation, {
				limit: buildsPageSize,
				offset: pageParam,
			}),
		refetchInterval: ({ state }) =>
			!isRefusedRead(state.error) &&
			state.data?.pages.some((page) => page.some(isActiveFoundationBuild))
				? buildPollInterval
				: false,
	});

/** Reads the first page of a foundation's builds, newest first. */
export const latestFoundationBuilds = (
	organization: string,
	foundation: string,
) =>
	queryOptions({
		queryKey: latestFoundationBuildsKey(organization, foundation),
		queryFn: () =>
			API.experimental.getFoundationBuilds(organization, foundation, {
				limit: buildsPageSize,
				offset: 0,
			}),
	});

/** The key of the first page of builds as the Overview reads it. */
export const overviewFoundationBuildsKey = (
	organization: string,
	foundation: string,
) =>
	[...latestFoundationBuildsKey(organization, foundation), "overview"] as const;

/**
 * Whether the newest Apply or Destroy of the first page of builds is another
 * build than before, or one that finished since.
 */
const newestApplyOrDestroyChanged = (
	previous: readonly FoundationBuild[],
	next: readonly FoundationBuild[],
) => {
	const before = previous.find((build) => build.action !== "plan");
	const after = next.find((build) => build.action !== "plan");
	if (before === undefined || after === undefined) {
		return before !== after;
	}
	return (
		before.id !== after.id ||
		isActiveFoundationBuild(before) !== isActiveFoundationBuild(after)
	);
};

/**
 * Reads the first page of a foundation's builds, newest first, every 30
 * seconds until a read is refused. When its newest Apply or Destroy changes,
 * the foundation is read again.
 */
export const overviewFoundationBuilds = (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
) =>
	queryOptions({
		queryKey: overviewFoundationBuildsKey(organization, foundation),
		queryFn: async () => {
			const previous = queryClient.getQueryData<FoundationBuild[]>(
				overviewFoundationBuildsKey(organization, foundation),
			);
			const next = await API.experimental.getFoundationBuilds(
				organization,
				foundation,
				{ limit: buildsPageSize, offset: 0 },
			);
			if (previous && newestApplyOrDestroyChanged(previous, next)) {
				void queryClient.invalidateQueries({
					queryKey: foundationKey(organization, foundation),
					exact: true,
				});
			}
			return next;
		},
		refetchInterval: ({ state }) =>
			isRefusedRead(state.error) ? false : overviewBuildsPollInterval,
		refetchOnWindowFocus: true,
	});

/** The key of the pages of a foundation's versions. */
export const foundationVersionsKey = (
	organization: string,
	foundation: string,
) => [...foundationKey(organization, foundation), "versions"] as const;

/** Reads a foundation's versions, newest first, a page at a time. */
export const foundationVersions = (organization: string, foundation: string) =>
	infiniteQueryOptions({
		queryKey: foundationVersionsKey(organization, foundation),
		queryFn: ({ pageParam }) =>
			API.experimental.getFoundationVersions(organization, foundation, {
				limit: versionsPageSize,
				offset: pageParam,
			}),
		initialPageParam: 0,
		getNextPageParam: (lastPage, pages) =>
			lastPage.length < versionsPageSize
				? undefined
				: pages.length * versionsPageSize,
	});

/** The name and message of a version push; the archive gives the file. */
export type FoundationVersionPushRequest = Omit<
	CreateFoundationVersionRequest,
	"file_id"
>;

/**
 * Uploads the files as an archive and pushes it as a new version, then reads
 * the foundation and its versions again.
 */
export const pushFoundationVersion = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: async ({
			organization,
			foundation,
			files,
			base,
			movedFrom,
			request,
		}: {
			organization: string;
			foundation: string;
			files: FileTree;
			base: TarReader | undefined;
			/** The path in `base` of each moved file, by its path in `files`. */
			movedFrom: ReadonlyMap<string, string>;
			request: FoundationVersionPushRequest;
		}) => {
			const archive = await generateVersionFiles(base, files, movedFrom);
			const { hash } = await API.uploadFile(archive);
			return API.experimental.createFoundationVersion(
				organization,
				foundation,
				{
					...request,
					file_id: hash,
				},
			);
		},
		onSuccess: async (_, { organization, foundation }) => {
			await Promise.all([
				queryClient.invalidateQueries({
					queryKey: foundationKey(organization, foundation),
					exact: true,
				}),
				queryClient.invalidateQueries({
					queryKey: foundationVersionsKey(organization, foundation),
				}),
			]);
		},
	});

/** Invalidates the foundation and every read of its builds. */
const invalidateFoundationBuilds = async (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
) => {
	await Promise.all([
		queryClient.invalidateQueries({
			queryKey: foundationKey(organization, foundation),
			exact: true,
		}),
		queryClient.invalidateQueries({
			queryKey: foundationBuildReadsKey(organization, foundation),
		}),
		queryClient.invalidateQueries({
			queryKey: foundationBuildsKey(organization, foundation),
		}),
	]);
};

/** Cancels a build, or with `force` ends it at once. */
export const cancelFoundationBuild = (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
) =>
	mutationOptions({
		mutationFn: ({ buildId, force }: { buildId: string; force: boolean }) =>
			API.experimental.cancelFoundationBuild(
				organization,
				foundation,
				buildId,
				force ? { force } : undefined,
			),
		onSuccess: () =>
			invalidateFoundationBuilds(queryClient, organization, foundation),
	});

/** Starts a Plan and reads the foundation's build lists again. */
export const createFoundationPlan = (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
) =>
	mutationOptions({
		mutationFn: (request: CreateFoundationPlanRequest) =>
			API.experimental.createFoundationPlan(organization, foundation, request),
		onSuccess: () =>
			queryClient.invalidateQueries({
				queryKey: foundationBuildsKey(organization, foundation),
			}),
	});

/** Starts an Apply of a reviewed Plan. */
export const createFoundationApply = (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
) =>
	mutationOptions({
		mutationFn: (planBuildId: string) =>
			API.experimental.createFoundationApply(organization, foundation, {
				plan_build_id: planBuildId,
			}),
		onSuccess: () =>
			invalidateFoundationBuilds(queryClient, organization, foundation),
	});

/** Starts a Destroy of a reviewed destroy Plan. */
export const createFoundationDestroy = (
	queryClient: QueryClient,
	organization: string,
	foundation: string,
) =>
	mutationOptions({
		mutationFn: (planBuildId: string) =>
			API.experimental.createFoundationDestroy(organization, foundation, {
				plan_build_id: planBuildId,
			}),
		onSuccess: () =>
			invalidateFoundationBuilds(queryClient, organization, foundation),
	});

/**
 * The key of one version, read by its ID or by its name; the two forms are
 * separate entries, and invalidating `foundationKey` covers both.
 */
export const foundationVersionKey = (
	organization: string,
	foundation: string,
	version: string,
) => [...foundationKey(organization, foundation), "version", version] as const;

/**
 * Reads a version of a foundation.
 *
 * @param version Can be the version's ID or name
 */
export const foundationVersion = (
	organization: string,
	foundation: string,
	version: string,
) =>
	queryOptions({
		queryKey: foundationVersionKey(organization, foundation, version),
		queryFn: () =>
			API.experimental.getFoundationVersion(organization, foundation, version),
	});

/** A change of the foundation that a template is attached to. */
type UpdateTemplateFoundationVariables = {
	template: Template;
	/**
	 * The organization segment of the template's query key: the URL's, or
	 * "default".
	 */
	templateOrganization: string;
	/** The foundation to attach the template to; undefined detaches it. */
	foundationId: string | undefined;
	force?: boolean;
};

/**
 * Attaches a template to a foundation, switches it to another one, or
 * detaches it. Whether or not the change is made, the template and both
 * foundations are read again: every entry of a foundation read by its name
 * or its ID, but not its builds or versions.
 */
export const updateTemplateFoundation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({
			template,
			foundationId,
			force,
		}: UpdateTemplateFoundationVariables) =>
			foundationId === undefined
				? API.experimental.deleteTemplateFoundation(template.id, { force })
				: API.experimental.updateTemplateFoundation(template.id, {
						foundation_id: foundationId,
						force,
					}),
		onSettled: async (
			_data,
			_error,
			{ templateOrganization, template, foundationId },
		) => {
			const foundationIds = [template.foundation_id, foundationId].filter(
				(id) => id !== undefined,
			);
			await Promise.all([
				queryClient.invalidateQueries({
					queryKey: templateByNameKey(templateOrganization, template.name),
				}),
				queryClient.invalidateQueries({ queryKey: templateKey(template.id) }),
				invalidateTemplateListQueries(queryClient),
				queryClient.invalidateQueries({
					queryKey: [...foundationsKey, "foundation"],
					predicate: ({ queryKey }) => {
						const [, , , foundation, ...rest] = queryKey;
						const data = queryClient.getQueryData<Foundation>(queryKey);
						return (
							rest.length === 0 &&
							foundationIds.some((id) => id === foundation || id === data?.id)
						);
					},
				}),
			]);
		},
	});
