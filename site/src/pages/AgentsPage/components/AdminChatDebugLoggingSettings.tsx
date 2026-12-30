import { cn } from "cn";
import type * as TypesGen from "#/api/typesGenerated";
import { SettingsHeaderDocsLink } from "#/components/SettingsHeader/SettingsHeader";
import { Switch } from "#/components/Switch/Switch";
import { docs } from "#/utils/docs";

type AdminChatDebugLoggingSettingsProps = {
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
	const adminAllowsUsers = adminSettings?.allow_users ?? false;

	const description = forcedByDeployment
		? "Full debug logging is already enabled deployment-wide, so this per-user setting has no effect right now."
		: "Lets users turn on full debug logging for their own chats from their general settings. When on, Coder saves each chat turn along with the raw API requests and responses sent to the model provider.";

	return (
		<div className="flex items-start gap-3">
			<Switch
				checked={adminAllowsUsers}
				onCheckedChange={(checked) =>
					onSaveAdminSetting({ allow_users: checked })
				}
				aria-label="Let users record full chat debug logs"
				disabled={
					forcedByDeployment || isSavingAdminSetting || isLoadingAdminSetting
				}
				className={cn("mt-0.5")}
			/>
			<div className="flex max-w-245 flex-1 flex-col">
				<h3 className="m-0 text-sm font-normal leading-6 text-content-primary">
					Let users record full chat debug logs
				</h3>
				<p className="mt-1 mb-0 text-sm font-normal leading-6 text-content-secondary">
					{description}{" "}
					<SettingsHeaderDocsLink
						href={docs("/coder-agents/platform-controls/chat-debug-logging")}
						context="about chat debug logging"
					/>
				</p>
				{isSaveAdminSettingError && (
					<p className="m-0 mt-2 text-xs text-content-destructive">
						Failed to save the admin debug logging setting.
					</p>
				)}
			</div>
		</div>
	);
};

export type AdminChatDebugErrorCaptureSettingsProps = {
	errorCaptureSettings: TypesGen.ChatDebugErrorCaptureSettings | undefined;
	isErrorCaptureSettingLoadError: boolean;
	debugLoggingSettings: TypesGen.ChatDebugLoggingAdminSettings | undefined;
	onSaveErrorCaptureSetting: (
		req: TypesGen.UpdateChatDebugErrorCaptureRequest,
	) => void;
	isSavingErrorCaptureSetting: boolean;
	isSaveErrorCaptureSettingError: boolean;
};

/**
 * Deployment-wide switch for recording unexpected model errors in chat turns
 * without full debug logging. Disabled until the value loads, so a failed
 * load cannot save a guessed value.
 */
export const AdminChatDebugErrorCaptureSettings: React.FC<
	AdminChatDebugErrorCaptureSettingsProps
> = ({
	errorCaptureSettings,
	isErrorCaptureSettingLoadError,
	debugLoggingSettings,
	onSaveErrorCaptureSetting,
	isSavingErrorCaptureSetting,
	isSaveErrorCaptureSettingError,
}) => {
	const forcedByDeployment =
		debugLoggingSettings?.forced_by_deployment ?? false;

	const description = forcedByDeployment
		? "Full debug logging is already enabled deployment-wide, so every chat turn is recorded and this setting has no effect right now."
		: "When on, Coder records model errors without a known cause in chat turns that run without full debug logging, so the Debug tab has something to show for a failure. Only the errors are saved, not request or response bodies.";

	let error: string | undefined;
	if (isErrorCaptureSettingLoadError) {
		error = "Failed to load the chat error recording setting.";
	} else if (isSaveErrorCaptureSettingError) {
		error = "Failed to save the chat error recording setting.";
	}

	return (
		<div className="flex items-start gap-3">
			<Switch
				checked={errorCaptureSettings?.enabled ?? false}
				onCheckedChange={(checked) =>
					onSaveErrorCaptureSetting({ enabled: checked })
				}
				aria-label="Record unexpected chat errors"
				disabled={
					forcedByDeployment ||
					!errorCaptureSettings ||
					isSavingErrorCaptureSetting
				}
				className="mt-0.5"
			/>
			<div className="flex max-w-245 flex-1 flex-col">
				<h3 className="m-0 text-sm font-normal leading-6 text-content-primary">
					Record unexpected chat errors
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
