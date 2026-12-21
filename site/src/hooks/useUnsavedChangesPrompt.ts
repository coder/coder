import { useBlocker } from "react-router";
import { useWarnBeforeUnload } from "./useWarnBeforeUnload";

type UnsavedChangesPromptState = {
	isOpen: boolean;
	onCancel: () => void;
	onConfirm: () => void;
};

/**
 * Warns the user before leaving while there are unsaved changes. Pairs a
 * `beforeunload` listener for hard navigations (tab close, refresh, address
 * bar) with `useBlocker` for in-app navigations. The browser owns the dialog
 * for hard navigations; the caller renders one for in-app navigations using
 * the returned state.
 */
export const useUnsavedChangesPrompt = (
	enabled: boolean,
): UnsavedChangesPromptState => {
	useWarnBeforeUnload(enabled);

	const blocker = useBlocker(
		({ currentLocation, nextLocation }) =>
			enabled && currentLocation.pathname !== nextLocation.pathname,
	);

	return {
		isOpen: blocker.state === "blocked",
		onCancel: () => blocker.reset?.(),
		onConfirm: () => blocker.proceed?.(),
	};
};
