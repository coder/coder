import {
	keepPreviousData,
	mutationOptions,
	type QueryClient,
	queryOptions,
} from "react-query";
import { API } from "#/api/api";
import { getErrorStatus } from "#/api/errors";
import type {
	AuthorizationRequest,
	ChatAutomation,
	ChatAutomationsFilter,
	CreateChatAutomationRequest,
	UpdateChatAutomationRequest,
} from "#/api/typesGenerated";
import { checkAuthorization, getAuthorizationKey } from "./authCheck";
import {
	invalidateChatEntity,
	invalidateChatListQueries,
	invalidateChatPrompts,
} from "./chats";

const chatAutomationScope = (organizationId: string) =>
	["chat-automations", organizationId] as const;

/** An empty filter also matches every filtered list during invalidation. */
export const chatAutomationsKey = (
	organizationId: string,
	filter: ChatAutomationsFilter = {},
) => [...chatAutomationScope(organizationId), "list", filter] as const;

/** Identifies a single automation independently of the list filters. */
export const chatAutomationKey = (organizationId: string, id: string) =>
	[...chatAutomationScope(organizationId), id] as const;

/** Matches both run and update mutations for one automation. */
export const chatAutomationMutationFilter = (automation: ChatAutomation) => ({
	mutationKey: chatAutomationKey(automation.organization_id, automation.id),
});

/** Identifies an action check shared by automations with the same owner and organization. */
export const chatAutomationPermissionKey = (
	automation: Pick<ChatAutomation, "owner_id" | "organization_id">,
	action: "run" | "update" | "delete",
) => `${automation.owner_id}:${automation.organization_id}:${action}`;

const chatAutomationAuthorizationRequest = (
	automations: readonly ChatAutomation[],
): AuthorizationRequest => {
	const checks: AuthorizationRequest["checks"] = {};
	for (const automation of automations) {
		for (const action of ["run", "update", "delete"] as const) {
			checks[chatAutomationPermissionKey(automation, action)] = {
				action,
				object: {
					resource_type: "chat_automation",
					owner_id: automation.owner_id,
					organization_id: automation.organization_id,
				},
			};
		}
	}
	return { checks };
};

/** Identifies the permissions for an automation list's owners and organizations. */
export const chatAutomationPermissionsKey = (
	automations: readonly ChatAutomation[],
) => getAuthorizationKey(chatAutomationAuthorizationRequest(automations));

/** Checks actions against each automation's owner and organization. */
export const chatAutomationPermissions = (
	automations: readonly ChatAutomation[],
) =>
	queryOptions({
		...checkAuthorization(chatAutomationAuthorizationRequest(automations)),
		placeholderData: keepPreviousData,
	});

/** Lists the automations the caller can read in an organization. */
export const chatAutomations = (
	organizationId: string,
	filter: ChatAutomationsFilter,
) =>
	queryOptions({
		queryKey: chatAutomationsKey(organizationId, filter),
		queryFn: ({ signal }) =>
			API.experimental.getChatAutomations(organizationId, filter, signal),
		refetchInterval: 30_000,
	});

/** Keeps per-chat results in the organization list family for mutation invalidation. */
export const chatAutomationsForChatKey = (
	organizationId: string,
	chatId: string,
) =>
	[
		...chatAutomationScope(organizationId),
		"list",
		{ chat_id: chatId },
	] as const;

/** The server includes authorized automations targeting or creating this chat. */
export const chatAutomationsForChat = (
	organizationId: string,
	chatId: string,
) =>
	queryOptions({
		queryKey: chatAutomationsForChatKey(organizationId, chatId),
		queryFn: ({ signal }) =>
			API.experimental.getChatAutomationsForChat(chatId, signal),
		refetchInterval: 30_000,
	});

/** Updates automation settings and reconciles the list even after an ambiguous error. */
export const updateChatAutomation = (
	queryClient: QueryClient,
	organizationId: string,
	id: string,
) =>
	mutationOptions({
		mutationKey: [...chatAutomationKey(organizationId, id), "update"],
		mutationFn: (req: UpdateChatAutomationRequest) =>
			API.experimental.updateChatAutomation(organizationId, id, req),
		retry: false,
		onSuccess: async (automation) => {
			await queryClient.cancelQueries({
				queryKey: chatAutomationKey(organizationId, id),
			});
			queryClient.setQueryData(
				chatAutomationKey(organizationId, id),
				automation,
			);
			// A successful toggle can remove a row even if the following refetch fails.
			queryClient.setQueriesData<ChatAutomation[]>(
				{
					queryKey: chatAutomationsKey(organizationId, {
						enabled: !automation.enabled,
					}),
				},
				(current) => current?.filter((item) => item.id !== id),
			);
			queryClient.setQueriesData<ChatAutomation[]>(
				{ queryKey: chatAutomationsKey(organizationId) },
				(current) =>
					current?.map((item) => (item.id === id ? automation : item)),
			);
		},
		onSettled: (_data, error) =>
			Promise.all([
				queryClient.invalidateQueries({
					queryKey: chatAutomationsKey(organizationId),
				}),
				error &&
					queryClient.invalidateQueries({
						queryKey: chatAutomationKey(organizationId, id),
						exact: true,
					}),
			]),
	});

/** Runs a schedule once without retrying a potentially accepted prompt. */
export const runChatAutomation = (
	queryClient: QueryClient,
	automation: ChatAutomation,
) =>
	mutationOptions({
		mutationKey: [
			...chatAutomationKey(automation.organization_id, automation.id),
			"run",
		],
		mutationFn: () =>
			API.experimental.runChatAutomation(
				automation.organization_id,
				automation.id,
			),
		retry: false,
		onSettled: async (result) => {
			const chatId = result?.chat_id ?? automation.target_chat_id;
			await Promise.all([
				queryClient.invalidateQueries({
					queryKey: chatAutomationsKey(automation.organization_id),
				}),
				queryClient.invalidateQueries({
					queryKey: chatAutomationKey(
						automation.organization_id,
						automation.id,
					),
					exact: true,
				}),
				invalidateChatListQueries(queryClient),
				...(chatId
					? [
							invalidateChatEntity(queryClient, chatId),
							invalidateChatPrompts(queryClient, chatId),
						]
					: []),
			]);
		},
	});

/** Fetches an automation with cancellation when the editor closes. */
export const chatAutomation = (organizationId: string, id: string) =>
	queryOptions({
		queryKey: chatAutomationKey(organizationId, id),
		queryFn: ({ signal }) =>
			API.experimental.getChatAutomation(organizationId, id, signal),
	});

/** Creates a schedule without invalidating other open editors. */
export const createChatAutomation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: ({
			organizationId,
			req,
		}: {
			organizationId: string;
			req: CreateChatAutomationRequest;
		}) => API.experimental.createChatAutomation(organizationId, req),
		onSuccess: (_data, { organizationId }) =>
			queryClient.invalidateQueries({
				queryKey: chatAutomationsKey(organizationId),
			}),
	});

/** Invalidates the owning organization's list after either deletion outcome. */
export const deleteChatAutomation = (queryClient: QueryClient) =>
	mutationOptions({
		mutationFn: (automation: ChatAutomation) =>
			API.experimental.deleteChatAutomation(
				automation.organization_id,
				automation.id,
			),
		onSettled: (_data, error, { organization_id, id }) => {
			const detail = {
				queryKey: chatAutomationKey(organization_id, id),
				exact: true,
			};
			if (!error || getErrorStatus(error) === 404) {
				queryClient.removeQueries(detail);
			} else {
				void queryClient.invalidateQueries(detail);
			}
			return queryClient.invalidateQueries({
				queryKey: chatAutomationsKey(organization_id),
			});
		},
	});
