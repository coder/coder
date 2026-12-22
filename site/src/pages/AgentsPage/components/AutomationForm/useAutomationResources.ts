import { useInfiniteQuery, useQuery } from "react-query";
import { chatProjects } from "#/api/queries/chatProjects";
import { chatModels, infiniteChats } from "#/api/queries/chats";
import { useAuthenticated } from "#/hooks/useAuthenticated";
import { resolveModelSelector } from "../../utils/modelOptions";
import type { AutomationFormValues } from "./automationValues";

/** Restricts choices to the organization and active root chats owned by the caller. */
export const useAutomationResources = (
	values: Pick<AutomationFormValues, "organization_id" | "target_mode">,
	enabled: boolean,
) => {
	const { user } = useAuthenticated();
	const selectingNewChat = values.target_mode === "new_chat";
	const modelsQuery = useQuery({
		...chatModels(values.organization_id),
		enabled: enabled && selectingNewChat,
	});
	const { options: modelOptions } = resolveModelSelector(
		values.organization_id,
		modelsQuery,
	);
	const projectsQuery = useQuery({
		...chatProjects(),
		enabled: enabled && selectingNewChat,
	});
	const projects = (projectsQuery.data ?? []).filter(
		(project) => project.organization_id === values.organization_id,
	);
	const chatsQuery = useInfiniteQuery({
		...infiniteChats({ sources: ["created_by_me"] }),
		enabled: enabled && !selectingNewChat,
	});
	const chats = (chatsQuery.data?.pages.flat() ?? []).filter(
		(chat) =>
			chat.organization_id === values.organization_id &&
			chat.owner_id === user.id &&
			!chat.parent_chat_id &&
			!chat.archived,
	);
	const resourceQueries = !enabled
		? []
		: selectingNewChat
			? [
					{ name: "models", query: modelsQuery },
					{ name: "projects", query: projectsQuery },
				]
			: [{ name: "chats", query: chatsQuery }];
	return {
		modelsQuery,
		projectsQuery,
		chatsQuery,
		modelOptions,
		projects,
		chats,
		resourceQueries,
	};
};
