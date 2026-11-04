import { useEffect } from "react";
import {
	type BlockerFunction,
	unstable_usePrompt as usePrompt,
} from "react-router";

type LeaveSiteWarningOptions = {
	/** Whether there are unsaved changes to warn about. */
	enabled: boolean;
	message: string;
	/**
	 * Whether an in-app navigation leaves the unsaved changes behind. Return
	 * false for navigations that keep them, such as opening another file.
	 */
	isLeaving: BlockerFunction;
};

/**
 * Asks the user to confirm before closing the tab or navigating away while
 * there are unsaved changes.
 */
export const useLeaveSiteWarning = ({
	enabled,
	message,
	isLeaving,
}: LeaveSiteWarningOptions) => {
	// This works for regular browser actions like close tab and back button
	useEffect(() => {
		const onBeforeUnload = (e: BeforeUnloadEvent) => {
			if (enabled) {
				e.preventDefault();
				return message;
			}
		};

		window.addEventListener("beforeunload", onBeforeUnload);

		return () => {
			window.removeEventListener("beforeunload", onBeforeUnload);
		};
	}, [enabled, message]);

	// This is used for react router navigation that is not triggered by the
	// browser
	usePrompt({
		message,
		when: (args) => enabled && isLeaving(args),
	});
};
