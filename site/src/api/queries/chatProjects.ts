import { mutationOptions, type QueryClient, queryOptions } from "react-query";
import { API } from "#/api/api";
import type * as TypesGen from "#/api/typesGenerated";
import {
	chatEntitiesFamilyKey,
	invalidateChatListQueries,
	invalidateChatSearches,
} from "./chats";

export const chatProjectsKey = ["chat-projects"] as const;

/**
 * Lists chat projects the current user owns or that are shared with them,
 * across all organizations. Summaries name their projects by ID and refetch
 * on focus, so the list does too: a project created or shared since the
 * list loaded would otherwise have a summary without a project.
 * @public
 */
export const chatProjects = () =>
	queryOptions({
		queryKey: chatProjectsKey,
		queryFn: () => API.experimental.getChatProjects(),
		refetchOnWindowFocus: true,
	});

/**
 * Reads one project from the chatProjects() list, because the single-project
 * GET needs the organization ID. Data is undefined while the list loads and
 * null when the list has no project with projectId.
 */
export const chatProject = (projectId: string | undefined) =>
	queryOptions({
		...chatProjects(),
		select: (projects) =>
			projects.find((project) => project.id === projectId) ?? null,
	});

/** Nested under chatProjectsKey, so project list invalidations reach it. */
export const chatProjectSummariesKey = [
	...chatProjectsKey,
	"summaries",
] as const;

const unpinChatProjectMutationKey = [...chatProjectsKey, "unpin"] as const;

/**
 * The user's pin and counts over the user's own chats for each project in
 * chatProjects(), by project ID. Pins send no watch events, so other tabs
 * catch up on focus.
 */
export const chatProjectSummaries = () =>
	queryOptions({
		queryKey: chatProjectSummariesKey,
		queryFn: async ({ client }) => {
			const summaries = await API.experimental.getChatProjectSummaries();
			// A response can predate an unpin still in flight; keep that
			// project unpinned so the optimistic update holds until it settles.
			const unpinning = new Set(
				client
					.getMutationCache()
					.findAll({
						mutationKey: unpinChatProjectMutationKey,
						status: "pending",
					})
					.flatMap(({ state: { variables } }) =>
						typeof variables === "object" &&
						variables !== null &&
						"id" in variables &&
						typeof variables.id === "string"
							? [variables.id]
							: [],
					),
			);
			return summaries.map((summary) =>
				unpinning.has(summary.project_id)
					? { ...summary, pinned: false, pin_order: 0 }
					: summary,
			);
		},
		refetchOnWindowFocus: true,
	});

/** A summary joined to the project whose ID matches its `project_id`. */
export type ChatProjectWithSummary = TypesGen.ChatProjectSummary & {
	readonly project: TypesGen.ChatProject;
};

/**
 * Pairs each summary with its project, in the summaries' order. A summary
 * whose project the list lacks is left out until the list refetches.
 */
export const joinChatProjectSummaries = (
	projects: readonly TypesGen.ChatProject[],
	summaries: readonly TypesGen.ChatProjectSummary[],
): ChatProjectWithSummary[] => {
	const projectsById = new Map(
		projects.map((project) => [project.id, project]),
	);
	return summaries.flatMap((summary) => {
		const project = projectsById.get(summary.project_id);
		return project ? [{ ...summary, project }] : [];
	});
};

/** The pinned summaries, in pin order. */
export const getPinnedProjectSummaries = <
	T extends TypesGen.ChatProjectSummary,
>(
	summaries: readonly T[],
): T[] =>
	summaries
		.filter((summary) => summary.pinned)
		.sort((a, b) => a.pin_order - b.pin_order);

/** Unpins a project, which also takes its chats out of the sidebar. */
export const unpinChatProject = (queryClient: QueryClient) =>
	mutationOptions({
		mutationKey: unpinChatProjectMutationKey,
		mutationFn: (project: TypesGen.ChatProject) =>
			API.experimental.unpinChatProject(project.organization_id, project.id),
		// The folder and its chats leave the sidebar at once. chatProjectSummaries
		// keeps them out of any refetch that lands before the unpin settles.
		onMutate: async (project: TypesGen.ChatProject) => {
			await queryClient.cancelQueries({ queryKey: chatProjectSummariesKey });
			const previous = queryClient
				.getQueryData<TypesGen.ChatProjectSummary[]>(chatProjectSummariesKey)
				?.find((s) => s.project_id === project.id);
			queryClient.setQueryData<TypesGen.ChatProjectSummary[]>(
				chatProjectSummariesKey,
				(summaries) =>
					summaries?.map((s) =>
						s.project_id === project.id
							? { ...s, pinned: false, pin_order: 0 }
							: s,
					),
			);
			return { previous };
		},
		// Restores only this project's pin, so another project's unpin that
		// succeeded meanwhile stays.
		onError: async (_error, project, context) => {
			const previous = context?.previous;
			if (!previous) {
				return;
			}
			// A summaries fetch still in flight would see this unpin as pending
			// and hide the restored pin again.
			await queryClient.cancelQueries({ queryKey: chatProjectSummariesKey });
			queryClient.setQueryData<TypesGen.ChatProjectSummary[]>(
				chatProjectSummariesKey,
				(summaries) =>
					summaries?.map((s) =>
						s.project_id === project.id
							? { ...s, pinned: previous.pinned, pin_order: previous.pin_order }
							: s,
					),
			);
		},
		onSettled: (_data, error) =>
			queryClient.invalidateQueries({
				queryKey: chatProjectSummariesKey,
				// A failed unpin still counts as pending until onSettled returns,
				// so a refetch now would hide the pin onError just restored.
				refetchType: error ? "none" : "active",
			}),
	});

export const createChatProject = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({
			organizationId,
			request,
		}: {
			organizationId: string;
			request: TypesGen.CreateChatProjectRequest;
		}) => API.experimental.createChatProject(organizationId, request),
		onSettled: () =>
			queryClient.invalidateQueries({ queryKey: chatProjectsKey }),
	});

export const updateChatProject = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({
			project,
			request,
		}: {
			project: TypesGen.ChatProject;
			request: TypesGen.UpdateChatProjectRequest;
		}) =>
			API.experimental.updateChatProject(
				project.organization_id,
				project.id,
				request,
			),
		onSettled: () =>
			queryClient.invalidateQueries({ queryKey: chatProjectsKey }),
	});

export const deleteChatProject = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: (project: TypesGen.ChatProject) =>
			API.experimental.deleteChatProject(project.organization_id, project.id),
		onSettled: () =>
			// Deleting a project clears project_id on its chats.
			Promise.all([
				queryClient.invalidateQueries({ queryKey: chatProjectsKey }),
				invalidateChatListQueries(queryClient),
				invalidateChatSearches(queryClient),
				// Only the chats themselves carry project_id. Their nested
				// queries (messages, ACL, diffs, ...) would refetch every loaded
				// page for nothing.
				queryClient.invalidateQueries({
					queryKey: chatEntitiesFamilyKey,
					predicate: ({ queryKey }) =>
						queryKey.length === chatEntitiesFamilyKey.length + 1,
				}),
			]),
	});

export const chatProjectInstructionsKey = (projectId: string) =>
	[...chatProjectsKey, projectId, "instructions"] as const;

export const chatProjectInstructions = (project: TypesGen.ChatProject) =>
	queryOptions({
		queryKey: chatProjectInstructionsKey(project.id),
		queryFn: () =>
			API.experimental.getChatProjectInstructions(
				project.organization_id,
				project.id,
			),
		// Instructions are shared by every editor of the project, so refresh
		// them when the tab regains focus to avoid editing stale text.
		refetchOnWindowFocus: true,
	});

export const chatProjectACLKey = (projectId: string) =>
	[...chatProjectsKey, projectId, "acl"] as const;

/** Lists a project's owner and the users and groups it is shared with. */
export const chatProjectACL = (project: TypesGen.ChatProject) =>
	queryOptions({
		queryKey: chatProjectACLKey(project.id),
		queryFn: () =>
			API.experimental.getChatProjectACL(project.organization_id, project.id),
	});

type SetChatProjectRoleVariables = {
	project: TypesGen.ChatProject;
	principal: { readonly kind: "user" | "group"; readonly id: string };
	role: TypesGen.ChatProjectRole;
};

/** Sets a user's or group's project role; an empty role removes access. */
export const setChatProjectRole = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({ project, principal, role }: SetChatProjectRoleVariables) =>
			API.experimental.updateChatProjectACL(
				project.organization_id,
				project.id,
				{
					[principal.kind === "group" ? "group_roles" : "user_roles"]: {
						[principal.id]: role,
					},
				},
			),
		// Also refresh the project: a change or a 403 can revoke the viewer's admin.
		onSettled: (_data, _error, { project }) =>
			Promise.all([
				queryClient.invalidateQueries({
					queryKey: chatProjectsKey,
					exact: true,
				}),
				queryClient.invalidateQueries({
					queryKey: chatProjectACLKey(project.id),
					exact: true,
				}),
			]),
	});

export const updateChatProjectInstructions = (
	queryClient: QueryClient,
	project: TypesGen.ChatProject,
) =>
	mutationOptions({
		mutationFn: (request: TypesGen.UpdateChatProjectInstructionsRequest) =>
			API.experimental.updateChatProjectInstructions(
				project.organization_id,
				project.id,
				request,
			),
		onSuccess: async (instructions) => {
			// A refetch that started before the write would otherwise
			// overwrite the saved value with the old one when it lands.
			await queryClient.cancelQueries({
				queryKey: chatProjectInstructionsKey(project.id),
			});
			queryClient.setQueryData(
				chatProjectInstructionsKey(project.id),
				instructions,
			);
		},
	});

export const deleteChatProjectInstructions = (
	queryClient: QueryClient,
	project: TypesGen.ChatProject,
) =>
	mutationOptions({
		mutationFn: () =>
			API.experimental.deleteChatProjectInstructions(
				project.organization_id,
				project.id,
			),
		onSuccess: async () => {
			await queryClient.cancelQueries({
				queryKey: chatProjectInstructionsKey(project.id),
			});
			queryClient.setQueryData<TypesGen.ChatProjectInstructions>(
				chatProjectInstructionsKey(project.id),
				{
					project_id: project.id,
					instructions: "",
					updated_by: null,
					updated_at: null,
				},
			);
		},
	});
