import { useState } from "react";
import { getErrorMessage } from "#/api/errors";
import { toast } from "#/components/Toaster/toast";
import { useWebpushNotifications } from "#/contexts/useWebpushNotifications";
import { getChimeEnabled, setChimeEnabled } from "../utils/chime";

/** Provides chat sound and web-push preferences to Agents surfaces. */
export const useAgentChatPreferences = () => {
	const [chimeEnabled, setChimeEnabledState] = useState(getChimeEnabled);
	const webPush = useWebpushNotifications();

	const toggleChime = () => {
		const next = !chimeEnabled;
		setChimeEnabledState(next);
		setChimeEnabled(next);
	};

	const toggleNotifications = async () => {
		try {
			if (webPush.subscribed) {
				await webPush.unsubscribe();
			} else {
				await webPush.subscribe();
			}
		} catch (error) {
			const action = webPush.subscribed ? "disable" : "enable";
			toast.error(getErrorMessage(error, `Failed to ${action} notifications.`));
		}
	};

	return { chimeEnabled, toggleChime, webPush, toggleNotifications };
};
