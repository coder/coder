import { type Location, useBlocker } from "react-router";
import { useWarnBeforeUnload } from "./useWarnBeforeUnload";

type UnsavedChangesPromptState = {
	isOpen: boolean;
	onCancel: () => void;
	onConfirm: () => void;
};

/** Says whether a navigation leaves the unsaved changes behind. */
type LeavesChanges = (navigation: {
	currentLocation: Location;
	nextLocation: Location;
}) => boolean;

const leavesPathname: LeavesChanges = ({ currentLocation, nextLocation }) =>
	currentLocation.pathname !== nextLocation.pathname;

/**
 * Warns the user before leaving while there are unsaved changes. Pairs a
 * `beforeunload` listener for hard navigations (tab close, refresh, address
 * bar) with `useBlocker` for in-app navigations. The browser owns the dialog
 * for hard navigations; the caller renders one for in-app navigations using
 * the returned state. By default, only a change of pathname counts as
 * leaving.
 */
export const useUnsavedChangesPrompt = (
	enabled: boolean,
	leavesChanges: LeavesChanges = leavesPathname,
): UnsavedChangesPromptState => {
	useWarnBeforeUnload(enabled);

	const blocker = useBlocker(
		(navigation) => enabled && leavesChanges(navigation),
	);

	return {
		isOpen: blocker.state === "blocked",
		onCancel: () => blocker.reset?.(),
		onConfirm: () => blocker.proceed?.(),
	};
};
