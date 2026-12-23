import type * as TypesGen from "#/api/typesGenerated";
import { SettingsHeaderDocsLink } from "#/components/SettingsHeader/SettingsHeader";
import { Switch } from "#/components/Switch/Switch";
import { docs } from "#/utils/docs";

export type AdminChatDebugLoggingSettingsProps = {
	adminSettings: TypesGen.ChatDebugLoggingAdminSettings | undefined;
	isLoadingAdminSetting: boolean;
	onSaveAdminSetting: (
		req: TypesGen.UpdateChatDebugLoggingAllowUsersRequest,
	) => void;
	isSavingAdminSetting: boolean;
	isSaveAdminSettingError: boolean;
};

export const AdminChatDebugLoggingSettings: React.FC<
	AdminChatDebugLoggingSettingsProps
> = ({
	adminSettings,
	isLoadingAdminSetting,
	onSaveAdminSetting,
	isSavingAdminSetting,
	isSaveAdminSettingError,
}) => {
	const forcedByDeployment = adminSettings?.forced_by_deployment ?? false;

	return (
		<DebugSettingSwitch
			title="Let users record full chat debug logs"
			description={
				forcedByDeployment
					? "Full debug logging is already enabled deployment-wide, so this per-user setting has no effect right now."
					: "Lets users turn on full debug logging for their own chats from their general settings. When on, Coder saves each chat turn along with the raw API requests and responses sent to the model provider."
			}
			checked={adminSettings?.allow_users ?? false}
			onCheckedChange={(checked) =>
				onSaveAdminSetting({ allow_users: checked })
			}
			disabled={
				forcedByDeployment || isSavingAdminSetting || isLoadingAdminSetting
			}
			error={
				isSaveAdminSettingError
					? "Failed to save the admin debug logging setting."
					: undefined
			}
		/>
	);
};

export type AdminChatDebugErrorCaptureSettingsProps = {
	errorCaptureSettings: TypesGen.ChatDebugErrorCaptureSettings | undefined;
	isLoadErrorCaptureSettingError: boolean;
	debugLoggingSettings: TypesGen.ChatDebugLoggingAdminSettings | undefined;
	onSaveErrorCaptureSetting: (
		req: TypesGen.UpdateChatDebugErrorCaptureRequest,
	) => void;
	isSavingErrorCaptureSetting: boolean;
	isSaveErrorCaptureSettingError: boolean;
};

/**
 * Deployment-wide switch for recording unexpected model errors in chat turns
 * that run without full debug logging. The switch stays disabled until the
 * current value loads, so a failed load cannot save a guessed value.
 */
export const AdminChatDebugErrorCaptureSettings: React.FC<
	AdminChatDebugErrorCaptureSettingsProps
> = ({
	errorCaptureSettings,
	isLoadErrorCaptureSettingError,
	debugLoggingSettings,
	onSaveErrorCaptureSetting,
	isSavingErrorCaptureSetting,
	isSaveErrorCaptureSettingError,
}) => {
	const fullLoggingForcedByDeployment =
		debugLoggingSettings?.forced_by_deployment ?? false;
	let error: string | undefined;
	if (isLoadErrorCaptureSettingError) {
		error = "Failed to load the chat error recording setting.";
	} else if (isSaveErrorCaptureSettingError) {
		error = "Failed to save the chat error recording setting.";
	}

	return (
		<DebugSettingSwitch
			title="Record unexpected chat errors"
			description={
				fullLoggingForcedByDeployment
					? "Full debug logging is already enabled deployment-wide, so every chat turn is recorded and this setting has no effect right now."
					: "When full debug logging is off, Coder still records model errors without a known cause in chat turns, so the Debug tab has something to show for a failure. Only the errors are saved, not request or response bodies."
			}
			checked={errorCaptureSettings?.enabled ?? false}
			onCheckedChange={(checked) =>
				onSaveErrorCaptureSetting({ enabled: checked })
			}
			disabled={!errorCaptureSettings || isSavingErrorCaptureSetting}
			error={error}
		/>
	);
};

type DebugSettingSwitchProps = {
	title: string;
	description: string;
	checked: boolean;
	onCheckedChange: (checked: boolean) => void;
	disabled: boolean;
	error: string | undefined;
};

const DebugSettingSwitch: React.FC<DebugSettingSwitchProps> = ({
	title,
	description,
	checked,
	onCheckedChange,
	disabled,
	error,
}) => {
	return (
		<div className="flex items-start gap-3">
			<Switch
				checked={checked}
				onCheckedChange={onCheckedChange}
				aria-label={title}
				disabled={disabled}
				className="mt-0.5"
			/>
			<div className="flex max-w-245 flex-1 flex-col">
				<h3 className="m-0 text-sm font-normal leading-6 text-content-primary">
					{title}
				</h3>
				<p className="mt-1 mb-0 text-sm font-normal leading-6 text-content-secondary">
					{description}{" "}
					<SettingsHeaderDocsLink
						href={docs("/coder-agents/platform-controls/chat-debug-logging")}
						context="about chat debug logging"
					/>
				</p>
				{error && (
					<p className="m-0 mt-2 text-xs text-content-destructive">{error}</p>
				)}
			</div>
		</div>
	);
};
