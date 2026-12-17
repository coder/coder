import { mutationOptions, type QueryClient, queryOptions } from "react-query";
import { API } from "#/api/api";
import type {
	ChatAutomation,
	CreateChatAutomationRequest,
} from "#/api/typesGenerated";

/** Identifies an organization's automation list in the query cache. */
export const chatAutomationsKey = (organizationId: string) =>
	["chat-automations", organizationId] as const;

/** Lists the automations the caller can read in an organization. */
export const chatAutomations = (organizationId: string) =>
	queryOptions({
		queryKey: chatAutomationsKey(organizationId),
		queryFn: ({ signal }) =>
			API.experimental.getChatAutomations(organizationId, signal),
	});

/** Detail queries share the list prefix, so list-only invalidations must be exact. */
export const chatAutomationKey = (organizationId: string, id: string) =>
	[...chatAutomationsKey(organizationId), id] as const;

/** Fetches an automation with cancellation when the editor closes. */
export const chatAutomation = (organizationId: string, id: string) =>
	queryOptions({
		queryKey: chatAutomationKey(organizationId, id),
		queryFn: ({ signal }) =>
			API.experimental.getChatAutomation(organizationId, id, signal),
	});

/** A timed-out POST may have succeeded, so retrying could create duplicates. */
export const createChatAutomation = (queryClient: QueryClient) =>
	mutationOptions({
		gcTime: 0,
		retry: false,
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
				exact: true,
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
		onSettled: (_data, _error, automation) =>
			Promise.all([
				queryClient.invalidateQueries({
					queryKey: chatAutomationsKey(automation.organization_id),
					exact: true,
				}),
				queryClient.invalidateQueries({
					queryKey: chatAutomationKey(
						automation.organization_id,
						automation.id,
					),
				}),
			]),
	});

/** Use the PATCH response for the editor without waiting for another detail request. */
export const updateChatAutomation = (
	queryClient: QueryClient,
	organizationId: string,
	id: string,
) =>
	mutationOptions({
		mutationFn: (enabled: boolean) =>
			API.experimental.updateChatAutomation(organizationId, id, { enabled }),
		onSuccess: async (automation) => {
			await queryClient.cancelQueries({
				queryKey: chatAutomationKey(organizationId, id),
			});
			queryClient.setQueryData(
				chatAutomationKey(organizationId, id),
				automation,
			);
			return queryClient.invalidateQueries({
				queryKey: chatAutomationsKey(organizationId),
				exact: true,
			});
		},
	});
