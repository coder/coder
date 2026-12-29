import { useMutation, useQuery, useQueryClient } from "react-query";
import {
	chatUserCustomPrompt,
	updateUserChatCustomPrompt,
	updateUserChatDebugLogging,
	userChatDebugLogging,
} from "#/api/queries/chats";
import { useAgentChatPreferences } from "../../hooks/useAgentChatPreferences";
import { AgentSettingsGeneralPageView } from "./AgentSettingsGeneralPageView";

const AgentSettingsGeneralPage: React.FC = () => {
	const queryClient = useQueryClient();
	const userPromptQuery = useQuery(chatUserCustomPrompt());
	const userDebugLoggingQuery = useQuery(userChatDebugLogging());
	const saveUserPromptMutation = useMutation(
		updateUserChatCustomPrompt(queryClient),
	);
	const saveUserDebugLoggingMutation = useMutation(
		updateUserChatDebugLogging(queryClient),
	);
	const { chimeEnabled, toggleChime, webPush, toggleNotifications } =
		useAgentChatPreferences();

	return (
		<AgentSettingsGeneralPageView
			userPromptData={userPromptQuery.data}
			isLoadingUserPrompt={userPromptQuery.isLoading}
			userPromptError={userPromptQuery.error}
			onSaveUserPrompt={saveUserPromptMutation.mutate}
			isSavingUserPrompt={saveUserPromptMutation.isPending}
			isSaveUserPromptError={saveUserPromptMutation.isError}
			userDebugLoggingData={userDebugLoggingQuery.data}
			onSaveUserDebugLogging={saveUserDebugLoggingMutation.mutate}
			isSavingUserDebugLogging={saveUserDebugLoggingMutation.isPending}
			isSaveUserDebugLoggingError={saveUserDebugLoggingMutation.isError}
			chimeEnabled={chimeEnabled}
			onToggleChime={toggleChime}
			webPush={webPush}
			onToggleNotifications={toggleNotifications}
		/>
	);
};

export default AgentSettingsGeneralPage;
