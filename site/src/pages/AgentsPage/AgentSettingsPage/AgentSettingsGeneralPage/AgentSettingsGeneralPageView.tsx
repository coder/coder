import { useId } from "react";
import type { UseMutateFunction } from "react-query";
import type * as TypesGen from "#/api/typesGenerated";
import { Switch } from "#/components/Switch/Switch";
import { ChatFullWidthSettings } from "../../components/ChatFullWidthSettings";
import { ChatSendShortcutSettings } from "../../components/ChatSendShortcutSettings";
import {
	CodeDiffDisplaySettings,
	ShellToolDisplaySettings,
	ThinkingDisplaySettings,
} from "../../components/DisplayModeSettings";
import { PersonalInstructionsSettings } from "../../components/PersonalInstructionsSettings";
import { SectionHeader } from "../../components/SectionHeader";
import { UserChatDebugLoggingSettings } from "../../components/UserChatDebugLoggingSettings";
import type { useAgentChatPreferences } from "../../hooks/useAgentChatPreferences";

export type AgentSettingsGeneralPageViewProps = {
	userPromptData: TypesGen.UserChatCustomPrompt | undefined;
	isLoadingUserPrompt: boolean;
	userPromptError: unknown;
	onSaveUserPrompt: UseMutateFunction<
		TypesGen.UserChatCustomPrompt,
		Error,
		TypesGen.UserChatCustomPrompt,
		unknown
	>;
	isSavingUserPrompt: boolean;
	isSaveUserPromptError: boolean;
	userDebugLoggingData: TypesGen.UserChatDebugLoggingSettings | undefined;
	onSaveUserDebugLogging: UseMutateFunction<
		void,
		Error,
		TypesGen.UpdateUserChatDebugLoggingRequest,
		unknown
	>;
	isSavingUserDebugLogging: boolean;
	isSaveUserDebugLoggingError: boolean;
	chimeEnabled: boolean;
	onToggleChime: () => void;
	webPush: ReturnType<typeof useAgentChatPreferences>["webPush"];
	onToggleNotifications: () => Promise<void>;
};

export const AgentSettingsGeneralPageView: React.FC<
	AgentSettingsGeneralPageViewProps
> = ({
	userPromptData,
	isLoadingUserPrompt,
	userPromptError,
	onSaveUserPrompt,
	isSavingUserPrompt,
	isSaveUserPromptError,
	userDebugLoggingData,
	onSaveUserDebugLogging,
	isSavingUserDebugLogging,
	isSaveUserDebugLoggingError,
	chimeEnabled,
	onToggleChime,
	webPush,
	onToggleNotifications,
}) => {
	const chimeLabelId = useId();
	const chimeDescriptionId = useId();
	const notificationLabelId = useId();
	const notificationDescriptionId = useId();

	return (
		<div className="flex flex-col gap-8">
			<SectionHeader
				label="General"
				description="Personal preferences for your chat experience."
			/>
			<section className="flex flex-col gap-4 md:hidden">
				<SectionHeader
					label="Notifications and sound"
					description="Choose how Coder Agents alerts you."
					level="section"
				/>
				<div className="flex items-center justify-between gap-4">
					<div className="min-w-0">
						<p
							id={chimeLabelId}
							className="m-0 text-sm font-medium text-content-primary"
						>
							Completion chime
						</p>
						<p
							id={chimeDescriptionId}
							className="m-0 mt-0.5 text-xs text-content-secondary"
						>
							Play a sound when a chat completes.
						</p>
					</div>
					<Switch
						checked={chimeEnabled}
						onCheckedChange={onToggleChime}
						aria-labelledby={chimeLabelId}
						aria-describedby={chimeDescriptionId}
					/>
				</div>
				{webPush.enabled && (
					<div className="flex items-center justify-between gap-4">
						<div className="min-w-0">
							<p
								id={notificationLabelId}
								className="m-0 text-sm font-medium text-content-primary"
							>
								Push notifications
							</p>
							<p
								id={notificationDescriptionId}
								className="m-0 mt-0.5 text-xs text-content-secondary"
							>
								Receive push notifications from Coder Agents.
							</p>
						</div>
						<Switch
							checked={webPush.subscribed}
							disabled={webPush.loading}
							onCheckedChange={() => {
								void onToggleNotifications();
							}}
							aria-labelledby={notificationLabelId}
							aria-describedby={notificationDescriptionId}
						/>
					</div>
				)}
			</section>
			<PersonalInstructionsSettings
				userPromptData={userPromptData}
				isLoadingUserPrompt={isLoadingUserPrompt}
				userPromptError={userPromptError}
				onSaveUserPrompt={onSaveUserPrompt}
				isSavingUserPrompt={isSavingUserPrompt}
				isSaveUserPromptError={isSaveUserPromptError}
				isAnyPromptSaving={isSavingUserPrompt}
			/>
			<ChatFullWidthSettings />
			<ChatSendShortcutSettings />
			<ThinkingDisplaySettings />
			<ShellToolDisplaySettings />
			<CodeDiffDisplaySettings />
			<UserChatDebugLoggingSettings
				userSettings={userDebugLoggingData}
				onSaveUserSetting={onSaveUserDebugLogging}
				isSavingUserSetting={isSavingUserDebugLogging}
				isSaveUserSettingError={isSaveUserDebugLoggingError}
			/>
		</div>
	);
};
